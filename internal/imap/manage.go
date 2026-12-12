package imap

import (
	"context"
	"fmt"
	"strings"

	goimap "github.com/emersion/go-imap/v2"
)

// MailboxInfo describes one mailbox on the server.
type MailboxInfo struct {
	Name  string
	Attrs []string // such as \Trash, \Sent, \Noselect
}

// specialUse maps the attributes of RFC 6154 (and \Important, RFC 8457) to
// role names. Servers name these mailboxes differently, "[Gmail]/Spam" or
// "Junk E-mail", but mark them with the same attribute.
var specialUse = map[string]string{
	`\all`: "all", `\archive`: "archive", `\drafts`: "drafts", `\flagged`: "flagged",
	`\important`: "important", `\junk`: "junk", `\sent`: "sent", `\trash`: "trash",
}

// Role names what the mailbox is for: inbox, sent, drafts, trash, junk, all,
// archive, flagged or important; "" for an ordinary one.
func (m MailboxInfo) Role() string {
	for _, a := range m.Attrs {
		if role, ok := specialUse[strings.ToLower(a)]; ok { // attributes are case-insensitive
			return role
		}
	}
	if strings.EqualFold(m.Name, "INBOX") {
		return "inbox"
	}
	return ""
}

// Selectable reports whether the mailbox can hold messages; a mere parent
// such as "[Gmail]" cannot.
func (m MailboxInfo) Selectable() bool {
	for _, a := range m.Attrs {
		if a := strings.ToLower(a); a == `\noselect` || a == `\nonexistent` {
			return false
		}
	}
	return true
}

// ListMailboxes returns every mailbox of the account.
func (c *Client) ListMailboxes(ctx context.Context) ([]MailboxInfo, error) {
	stop := c.watch(ctx)
	defer stop()

	list, err := c.c.List("", "*", nil).Collect()
	if err != nil {
		return nil, c.fail(ctx, "imap list mailboxes", err)
	}

	out := make([]MailboxInfo, 0, len(list))
	for _, l := range list {
		attrs := make([]string, len(l.Attrs))
		for i, a := range l.Attrs {
			attrs[i] = string(a)
		}
		out = append(out, MailboxInfo{Name: l.Mailbox, Attrs: attrs})
	}
	return out, nil
}

// Move moves one message to another mailbox. uidValidity is the value stored
// at the last sync; if the server's differs, nothing is moved and
// ErrUIDValidityChanged is returned. The message gets a new UID in the target.
func (c *Client) Move(ctx context.Context, mailbox string, uidValidity, uid uint32, dest string) error {
	stop := c.watch(ctx)
	defer stop()

	if err := c.selectWritable(ctx, mailbox, uidValidity); err != nil {
		return err
	}
	// Check first, so moving a message that is already gone is an error
	// instead of a silent success.
	if _, err := c.flagsOf(ctx, uid); err != nil {
		return err
	}

	if _, err := c.c.Move(goimap.UIDSetNum(goimap.UID(uid)), dest).Wait(); err != nil {
		return c.fail(ctx, fmt.Sprintf("imap move uid %d to %q", uid, dest), err)
	}
	return nil
}

// selectWritable opens mailbox read-write and checks that its UIDVALIDITY is
// the one stored at the last sync.
//
// On a connection that already has the mailbox selected read-write, it sends
// nothing: the server confirmed the UIDVALIDITY when it was selected, and it
// cannot change during a session (RFC 3501, 2.3.1.1).
func (c *Client) selectWritable(ctx context.Context, mailbox string, uidValidity uint32) error {
	if c.writable != "" && c.writable == mailbox {
		if c.writableUIDValidity != uidValidity {
			return fmt.Errorf("%w (stored %d, server %d)", ErrUIDValidityChanged, uidValidity, c.writableUIDValidity)
		}
		return nil
	}

	if err := c.selectForChanges(ctx, mailbox); err != nil {
		return err
	}
	if c.writableUIDValidity != uidValidity {
		return fmt.Errorf("%w (stored %d, server %d)", ErrUIDValidityChanged, uidValidity, c.writableUIDValidity)
	}
	return nil
}

// SelectForChanges selects mailbox read-write ahead of time, so that the
// first change in it does not wait for the SELECT, a round trip of a few
// hundred milliseconds with Gmail.
func (c *Client) SelectForChanges(ctx context.Context, mailbox string) error {
	stop := c.watch(ctx)
	defer stop()
	return c.selectForChanges(ctx, mailbox)
}

func (c *Client) selectForChanges(ctx context.Context, mailbox string) error {
	// nil options select the mailbox read-write; changing messages needs that.
	c.writable, c.watching = "", ""
	c.selected = ""
	sel, err := c.c.Select(mailbox, nil).Wait()
	if err != nil {
		return c.fail(ctx, "imap select "+mailbox, err)
	}
	c.writable, c.writableUIDValidity = mailbox, sel.UIDValidity
	c.selected, c.selectedCount = mailbox, sel.NumMessages
	return nil
}

// flagsOf returns the flags of one message in the selected mailbox, or
// ErrMessageGone if it does not exist.
func (c *Client) flagsOf(ctx context.Context, uid uint32) ([]string, error) {
	msgs, err := c.c.Fetch(goimap.UIDSetNum(goimap.UID(uid)), &goimap.FetchOptions{UID: true, Flags: true}).Collect()
	if err != nil {
		return nil, c.fail(ctx, "imap fetch flags", err)
	}
	for _, m := range msgs {
		if uint32(m.UID) == uid {
			return flagStrings(m.Flags), nil
		}
	}
	return nil, fmt.Errorf("uid %d: %w", uid, ErrMessageGone)
}

// DeleteForever deletes one message for good: it is marked \Deleted and
// expunged. Unlike a move to Trash, nothing can bring it back. uidValidity
// is the value stored at the last sync, as for Move. Only this message is
// expunged (UID EXPUNGE), not others that another program marked \Deleted.
func (c *Client) DeleteForever(ctx context.Context, mailbox string, uidValidity, uid uint32) error {
	stop := c.watch(ctx)
	defer stop()

	// Before marking anything: without UIDPLUS, EXPUNGE would take every
	// message marked \Deleted along, also those another program marked.
	if !c.c.Caps().Has(goimap.CapUIDPlus) {
		return fmt.Errorf("imap delete uid %d: the server cannot expunge one message (no UIDPLUS)", uid)
	}
	if err := c.selectWritable(ctx, mailbox, uidValidity); err != nil {
		return err
	}
	if _, err := c.flagsOf(ctx, uid); err != nil {
		return err // already gone: say so rather than succeed silently
	}
	set := goimap.UIDSetNum(goimap.UID(uid))
	deleted := &goimap.StoreFlags{Op: goimap.StoreFlagsAdd, Silent: true, Flags: []goimap.Flag{goimap.FlagDeleted}}
	if err := c.c.Store(set, deleted, nil).Close(); err != nil {
		return c.fail(ctx, fmt.Sprintf("imap mark uid %d deleted", uid), err)
	}
	if _, err := c.c.UIDExpunge(set).Collect(); err != nil {
		return c.fail(ctx, fmt.Sprintf("imap expunge uid %d", uid), err)
	}
	return nil
}

// Empty deletes every message of the mailbox for good, also those not
// stored here, and returns how many there were.
func (c *Client) Empty(ctx context.Context, mailbox string) (int, error) {
	stop := c.watch(ctx)
	defer stop()

	if err := c.selectForChanges(ctx, mailbox); err != nil {
		return 0, err
	}
	if c.selectedCount == 0 {
		return 0, nil
	}
	var all goimap.SeqSet
	all.AddRange(1, 0) // 1:*
	deleted := &goimap.StoreFlags{Op: goimap.StoreFlagsAdd, Silent: true, Flags: []goimap.Flag{goimap.FlagDeleted}}
	if err := c.c.Store(all, deleted, nil).Close(); err != nil {
		return 0, c.fail(ctx, "imap mark all deleted in "+mailbox, err)
	}
	gone, err := c.c.Expunge().Collect()
	if err != nil {
		return 0, c.fail(ctx, "imap expunge "+mailbox, err)
	}
	return len(gone), nil
}
