package imap

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	goimap "github.com/emersion/go-imap/v2"
)

// MailboxInfo describes one mailbox on the server.
type MailboxInfo struct {
	Name  string
	Attrs []string // such as \Trash, \Sent, \Noselect
	// Delim separates the levels of the hierarchy in names, "/" in
	// "Work/Old" with Gmail; 0 for a server without one.
	Delim rune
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
		out = append(out, MailboxInfo{Name: l.Mailbox, Attrs: attrs, Delim: l.Delim})
	}
	markArchive(out)
	markSent(out)
	return out, nil
}

// archiveName is what mail programs call the mailbox for archived mail on a
// server that marks none for it: Thunderbird, Apple Mail and most others.
const archiveName = "Archive"

// markArchive marks the mailbox named Archive \Archive, if the server
// marks no mailbox \Archive or \All: without SPECIAL-USE (RFC 6154) that
// is where archived mail goes, and it is no label of the user's.
func markArchive(boxes []MailboxInfo) {
	for _, b := range boxes {
		if r := b.Role(); r == "archive" || r == "all" {
			return
		}
	}
	name := ArchiveName(boxes)
	for i, b := range boxes {
		if b.Name == name && b.Selectable() {
			boxes[i].Attrs = append(slices.Clone(b.Attrs), `\Archive`)
			return
		}
	}
}

// ArchiveName is the name a mailbox for archived mail has, or gets, on a
// server that marks none: Archive, or INBOX.Archive on a server that keeps
// every mailbox under INBOX (Courier, some Dovecot setups).
func ArchiveName(boxes []MailboxInfo) string {
	return topName(boxes, archiveName)
}

// sentNames are what mail programs call the mailbox for sent mail, most
// used first: Thunderbird and most others, Outlook, Apple Mail.
var sentNames = []string{"Sent", "Sent Items", "Sent Messages", "Sent Mail"}

// markSent marks the mailbox for sent mail \Sent, on a server that marks
// none: the first of sentNames there is, at the top or under INBOX.
// Otherwise it would show as a label of the user's, and sent mail would be
// copied into a new mailbox beside it.
func markSent(boxes []MailboxInfo) {
	for _, b := range boxes {
		if b.Role() == "sent" {
			return
		}
	}
	for _, want := range sentNames {
		for i, b := range boxes {
			if b.Selectable() && b.Role() == "" && strings.EqualFold(underInbox(b), want) {
				boxes[i].Attrs = append(slices.Clone(b.Attrs), `\Sent`)
				return
			}
		}
	}
}

// underInbox is the mailbox's name without "INBOX." before it.
func underInbox(b MailboxInfo) string {
	if b.Delim != 0 {
		prefix := "INBOX" + string(b.Delim)
		if len(b.Name) > len(prefix) && strings.EqualFold(b.Name[:len(prefix)], prefix) {
			return b.Name[len(prefix):]
		}
	}
	return b.Name
}

// SentName is the name a new mailbox for sent mail gets, on a server that
// has none: Sent, or INBOX.Sent where every mailbox is under INBOX.
func SentName(boxes []MailboxInfo) string {
	return topName(boxes, sentNames[0])
}

// topName is name as a mailbox at the top: under INBOX on a server that
// keeps every mailbox there.
func topName(boxes []MailboxInfo, name string) string {
	prefix := ""
	for _, b := range boxes {
		if strings.EqualFold(b.Name, "INBOX") {
			if b.Delim != 0 {
				prefix = "INBOX" + string(b.Delim)
			}
			break
		}
	}
	under := prefix != ""
	for _, b := range boxes {
		if !strings.EqualFold(b.Name, "INBOX") && !strings.HasPrefix(b.Name, prefix) {
			under = false
		}
	}
	if under && len(boxes) > 1 {
		return prefix + name
	}
	return name
}

// Append stores msg in the mailbox with the flags, received at date: a copy
// of a message sent, say.
func (c *Client) Append(ctx context.Context, mailbox string, msg []byte, flags []string, date time.Time) error {
	stop := c.watch(ctx)
	defer stop()
	op := fmt.Sprintf("imap append to %q", mailbox)
	opts := &goimap.AppendOptions{Time: date}
	for _, f := range flags {
		opts.Flags = append(opts.Flags, goimap.Flag(f))
	}
	cmd := c.c.Append(mailbox, int64(len(msg)), opts)
	if _, err := cmd.Write(msg); err != nil {
		cmd.Close()
		return c.fail(ctx, op, err)
	}
	if err := cmd.Close(); err != nil {
		return c.fail(ctx, op, err)
	}
	if _, err := cmd.Wait(); err != nil {
		return c.fail(ctx, op, err)
	}
	return nil
}

// CreateMailbox makes a new mailbox; with Gmail, a new label.
func (c *Client) CreateMailbox(ctx context.Context, name string) error {
	stop := c.watch(ctx)
	defer stop()
	if err := c.c.Create(name, nil).Wait(); err != nil {
		return c.fail(ctx, fmt.Sprintf("imap create %q", name), err)
	}
	return nil
}

// RenameMailbox renames a mailbox, and with it those below it in the
// hierarchy. Gmail renames the label; its messages keep it.
func (c *Client) RenameMailbox(ctx context.Context, name, newName string) error {
	stop := c.watch(ctx)
	defer stop()
	if err := c.leave(ctx, name); err != nil {
		return err
	}
	if err := c.c.Rename(name, newName, nil).Wait(); err != nil {
		return c.fail(ctx, fmt.Sprintf("imap rename %q to %q", name, newName), err)
	}
	return nil
}

// DeleteMailbox deletes a mailbox. Gmail deletes only the label: its
// messages stay in All Mail and their other labels. Other servers delete
// the messages in the mailbox with it.
func (c *Client) DeleteMailbox(ctx context.Context, name string) error {
	stop := c.watch(ctx)
	defer stop()
	if err := c.leave(ctx, name); err != nil {
		return err
	}
	if err := c.c.Delete(name).Wait(); err != nil {
		return c.fail(ctx, fmt.Sprintf("imap delete %q", name), err)
	}
	return nil
}

// leave closes name if it is selected, before it is renamed or deleted:
// the server should not hold a mailbox open that is gone, and the next change
// then selects anew instead of relying on it. UNSELECT expunges nothing;
// without it, INBOX is opened read-only in its place, which neither does.
func (c *Client) leave(ctx context.Context, name string) error {
	if c.selected != name && c.writable != name && c.watching != name {
		return nil
	}
	var err error
	if c.c.Caps().Has(goimap.CapUnselect) {
		err = c.c.Unselect().Wait()
	} else {
		_, err = c.c.Select("INBOX", &goimap.SelectOptions{ReadOnly: true}).Wait()
	}
	c.selected, c.selectedCount, c.writable, c.watching = "", 0, "", ""
	if err != nil {
		return c.fail(ctx, "imap unselect "+name, err)
	}
	return nil
}

// Move moves one message to another mailbox. uidValidity is the value stored
// at the last sync; if the server's differs, nothing is moved and
// ErrUIDValidityChanged is returned. The message gets a new UID in the target.
func (c *Client) Move(ctx context.Context, mailbox string, uidValidity, uid uint32, dest string) error {
	stop := c.watch(ctx)
	defer stop()

	// Check first, so moving a message that is already gone is an error
	// instead of a silent success.
	if err := c.selectMessage(ctx, mailbox, uidValidity, uid); err != nil {
		return err
	}

	if _, err := c.c.Move(goimap.UIDSetNum(goimap.UID(uid)), dest).Wait(); err != nil {
		return c.fail(ctx, fmt.Sprintf("imap move uid %d to %q", uid, dest), err)
	}
	return nil
}

// Copy copies one message into another mailbox, where it stays also in the
// mailbox it came from. With Gmail that gives the message the label dest:
// it is still one message, in two places. uidValidity is as for Move.
//
// It answers the UIDVALIDITY of dest and the UID the copy got there, which
// a server with UIDPLUS reports; both are 0 for a server without, and the
// copy is then known only after dest is synced.
func (c *Client) Copy(ctx context.Context, mailbox string, uidValidity, uid uint32, dest string) (destUIDValidity, destUID uint32, err error) {
	stop := c.watch(ctx)
	defer stop()

	// As in Move: copying a message that is gone must not look like success.
	if err := c.selectMessage(ctx, mailbox, uidValidity, uid); err != nil {
		return 0, 0, err
	}

	data, err := c.c.Copy(goimap.UIDSetNum(goimap.UID(uid)), dest).Wait()
	if err != nil {
		return 0, 0, c.fail(ctx, fmt.Sprintf("imap copy uid %d to %q", uid, dest), err)
	}
	if data == nil {
		return 0, 0, nil
	}
	dst, ok := data.DestUIDs.Nums()
	if !ok || len(dst) != 1 {
		return 0, 0, nil // no COPYUID, or not one we understand
	}
	return data.UIDValidity, uint32(dst[0]), nil
}

// selectWritable opens mailbox read-write and checks that its UIDVALIDITY is
// the one stored at the last sync.
//
// On a connection that already has the mailbox selected read-write, it sends
// nothing: the server confirmed the UIDVALIDITY when it was selected, and it
// cannot change during a session (RFC 3501, 2.3.1.1).
//
// reused says so. Such a connection may not know the newest messages: the
// server tells it about them only with the answer to its next command, and
// until then ignores their UIDs without an error (RFC 3501, 6.4.8). So a
// message not found on a reused selection is looked for again after
// selectAnew, before it counts as gone.
func (c *Client) selectWritable(ctx context.Context, mailbox string, uidValidity uint32) (reused bool, err error) {
	if c.writable != "" && c.writable == mailbox {
		if c.writableUIDValidity != uidValidity {
			return false, fmt.Errorf("%w (stored %d, server %d)", ErrUIDValidityChanged, uidValidity, c.writableUIDValidity)
		}
		return true, nil
	}
	return false, c.selectAnew(ctx, mailbox, uidValidity)
}

// selectAnew is selectWritable that always asks the server. After it the
// connection knows every message a sync has seen, since a sync selects the
// mailbox too.
func (c *Client) selectAnew(ctx context.Context, mailbox string, uidValidity uint32) error {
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

// selectMessage selects the mailbox read-write and checks that the message
// is in it; ErrMessageGone if not.
func (c *Client) selectMessage(ctx context.Context, mailbox string, uidValidity, uid uint32) error {
	_, gone, err := c.presentOf(ctx, mailbox, uidValidity, []uint32{uid})
	if err != nil {
		return err
	}
	if len(gone) > 0 {
		return fmt.Errorf("uid %d: %w", uid, ErrMessageGone)
	}
	return nil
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
	if err := c.selectMessage(ctx, mailbox, uidValidity, uid); err != nil {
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
