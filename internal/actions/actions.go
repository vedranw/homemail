// Package actions changes messages: first on the IMAP server, then in the
// local database.
//
// The order matters. The server is the source of truth, so the local copy is
// updated only after the server accepted the change, and with what the server
// reports back. A failure in between leaves the local copy stale, never wrong:
// the next sync repairs it.
package actions

import (
	"context"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"time"

	"github.com/vedranw/homemail/internal/imap"
	"github.com/vedranw/homemail/internal/store"
)

// Standard IMAP flags the commands use.
const (
	FlagSeen    = `\Seen`    // the message has been read
	FlagStarred = `\Flagged` // the message is starred
)

// Errors a caller may want to tell apart, for example to answer with the
// right HTTP status. They are wrapped, so compare with errors.Is.
var (
	// ErrNoSuchMailbox means the destination of a move does not exist on the
	// server, or cannot hold messages (a \Noselect parent such as [Gmail]).
	ErrNoSuchMailbox = errors.New("no such mailbox on the server")
	// ErrAlreadyThere means the message is already in the destination.
	ErrAlreadyThere = errors.New("the message is already in that mailbox")
	// ErrNoTrash means the server marks no mailbox as \Trash.
	ErrNoTrash = errors.New("the server has no mailbox marked \\Trash; move the message to another mailbox instead")
	// ErrNotTrash means deleting for good was asked for outside Trash and
	// Spam, where Delete moves to Trash instead.
	ErrNotTrash = errors.New("only Trash and Spam can be deleted from for good; Delete moves to Trash first")
	// ErrNotInInbox means archiving was asked for a message that is not in
	// the inbox: it is archived already, or never was there.
	ErrNotInInbox = errors.New("the message is not in the inbox")
)

// Remote is the part of an IMAP connection the actions need.
type Remote interface {
	UpdateFlags(ctx context.Context, mailbox string, uidValidity, uid uint32, op imap.FlagOp, flags ...string) ([]string, error)
	Move(ctx context.Context, mailbox string, uidValidity, uid uint32, dest string) error
	Copy(ctx context.Context, mailbox string, uidValidity, uid uint32, dest string) (destUIDValidity, destUID uint32, err error)
	UpdateFlagsOf(ctx context.Context, mailbox string, uidValidity uint32, uids []uint32, op imap.FlagOp, flags ...string) (map[uint32][]string, error)
	MoveMessages(ctx context.Context, mailbox string, uidValidity uint32, uids []uint32, dest string) (gone []uint32, err error)
	DeleteForeverMessages(ctx context.Context, mailbox string, uidValidity uint32, uids []uint32) (gone []uint32, err error)
	ListMailboxes(ctx context.Context) ([]imap.MailboxInfo, error)
	ReadPart(ctx context.Context, mailbox string, uidValidity, uid uint32, part string, read func(io.Reader) error) error
	DeleteForever(ctx context.Context, mailbox string, uidValidity, uid uint32) error
	Empty(ctx context.Context, mailbox string) (int, error)
	CreateMailbox(ctx context.Context, name string) error
	Append(ctx context.Context, mailbox string, msg []byte, flags []string, date time.Time) error
	RenameMailbox(ctx context.Context, name, newName string) error
	DeleteMailbox(ctx context.Context, name string) error
}

// Local is the part of the database the actions need.
type Local interface {
	GetMessageRef(ctx context.Context, id int64) (store.MessageRef, error)
	CopiesOf(ctx context.Context, id int64) ([]store.MessageRef, error)
	CopyMessage(ctx context.Context, from, mailboxID int64, uid uint32, flags []string, fromSearch bool) (bool, error)
	AdoptUIDValidity(ctx context.Context, mailboxID int64, uidValidity uint32) error
	SetFlags(ctx context.Context, mailboxID int64, uid uint32, flags []string) error
	DeleteMessages(ctx context.Context, mailboxID int64, uids []uint32) (int, error)
	MailboxByID(ctx context.Context, id int64) (store.Mailbox, error)
	ClearMailbox(ctx context.Context, mailboxID int64) (int, error)
	UpsertMailbox(ctx context.Context, accountID int64, name string) (store.Mailbox, error)
	SetMailboxRole(ctx context.Context, accountID int64, name, role string) error
	RenameMailbox(ctx context.Context, id int64, newName string, delim rune) error
	DeleteMailbox(ctx context.Context, id int64) error
}

// The real types must satisfy the interfaces; this fails to compile if not.
var (
	_ Remote = (*imap.Client)(nil)
	_ Local  = (*store.Store)(nil)
)

// Actions performs changes on messages.
type Actions struct {
	remote    Remote
	local     Local
	accountID int64
}

// New creates Actions working on the given server connection and database.
// remote must be connected to the mail account with the given id: the
// actions refuse messages of other accounts, which live on other servers.
func New(remote Remote, local Local, accountID int64) *Actions {
	return &Actions{remote: remote, local: local, accountID: accountID}
}

// messageRef returns where the message with the local id is on the server.
// A message of another account is not found: acting on it over this
// connection would act on whatever message has its UID here.
func (a *Actions) messageRef(ctx context.Context, id int64) (store.MessageRef, error) {
	ref, err := a.local.GetMessageRef(ctx, id)
	if err != nil {
		return store.MessageRef{}, err
	}
	if ref.AccountID != a.accountID {
		return store.MessageRef{}, fmt.Errorf("message %d belongs to another account: %w", id, store.ErrNotFound)
	}
	return ref, nil
}

// SetFlag turns a flag on or off for the message with the given local id.
func (a *Actions) SetFlag(ctx context.Context, id int64, flag string, on bool) error {
	ref, err := a.messageRef(ctx, id)
	if err != nil {
		return err
	}

	op := imap.AddFlags
	if !on {
		op = imap.RemoveFlags
	}
	flags, err := a.remote.UpdateFlags(ctx, ref.Mailbox, ref.UIDValidity, ref.UID, op, flag)
	if err != nil {
		return fmt.Errorf("message %d: %w", id, err)
	}

	// Store what the server says the flags are now, not what we assume.
	if err := a.local.SetFlags(ctx, ref.MailboxID, ref.UID, imap.NormalizeFlags(flags)); err != nil {
		return fmt.Errorf("message %d changed on the server but not locally (run sync): %w", id, err)
	}
	return nil
}

// ReadPart reads one part of the message with the given local id from the
// server, an attachment the sync left there; see imap.Client.ReadPart.
func (a *Actions) ReadPart(ctx context.Context, id int64, part string, read func(io.Reader) error) error {
	ref, err := a.messageRef(ctx, id)
	if err != nil {
		return err
	}
	if err := a.remote.ReadPart(ctx, ref.Mailbox, ref.UIDValidity, ref.UID, part, read); err != nil {
		return fmt.Errorf("message %d: %w", id, err)
	}
	return nil
}

// Move moves the message with the given local id to another mailbox, which
// must exist on the server.
//
// Afterwards it is removed from the old mailbox in the database. The server
// gives it a new UID in the new mailbox, where the next sync of that mailbox
// stores it.
func (a *Actions) Move(ctx context.Context, id int64, dest string) error {
	ref, err := a.messageRef(ctx, id)
	if err != nil {
		return err
	}
	if sameMailbox(ref.Mailbox, dest) {
		return fmt.Errorf("message %d, %s: %w", id, dest, ErrAlreadyThere)
	}
	// Check the name first: the server's own error for an unknown mailbox
	// is cryptic ("[TRYCREATE]"), and a typo should not look like a failure.
	boxes, err := a.remote.ListMailboxes(ctx)
	if err != nil {
		return err
	}
	if !canHoldMessages(boxes, dest) {
		return fmt.Errorf("%q: %w", dest, ErrNoSuchMailbox)
	}
	return a.move(ctx, ref, dest)
}

// Delete moves the message to the Trash mailbox and returns its name.
//
// It does not erase anything: the message stays recoverable in Trash, which
// the server empties on its own schedule. With Gmail, IMAP's usual "mark
// \Deleted and expunge" would only remove the INBOX label and keep the message
// in All Mail, so moving to Trash is also the only way to really delete.
func (a *Actions) Delete(ctx context.Context, id int64) (string, error) {
	ref, err := a.messageRef(ctx, id)
	if err != nil {
		return "", err
	}
	boxes, err := a.remote.ListMailboxes(ctx)
	if err != nil {
		return "", err
	}
	trash := trashMailbox(boxes)
	if trash == "" {
		return "", ErrNoTrash
	}
	if sameMailbox(ref.Mailbox, trash) {
		return "", fmt.Errorf("message %d, %s: %w", id, trash, ErrAlreadyThere)
	}
	if err := a.move(ctx, ref, trash); err != nil {
		return "", err
	}
	return trash, nil
}

// Archive takes the message out of the inbox and returns where it went:
// the mailbox the server marks \Archive, or else All Mail (\All). With
// Gmail that takes the Inbox label away and leaves the others, as archiving
// there does. A server that marks neither gets a mailbox named Archive,
// made the first time if it has none. The message may be any copy of it, in Starred for example:
// it is always the copy in the inbox that moves, since moving the one in
// Starred would only take its star away.
func (a *Actions) Archive(ctx context.Context, id int64) (string, error) {
	ref, err := a.inboxCopy(ctx, id)
	if err != nil {
		return "", err
	}
	boxes, err := a.remote.ListMailboxes(ctx)
	if err != nil {
		return "", err
	}
	dest, err := a.archiveMailbox(ctx, boxes)
	if err != nil {
		return "", err
	}
	if err := a.move(ctx, ref, dest); err != nil {
		return "", err
	}
	return dest, nil
}

// inboxCopy returns where the message with the local id is in the inbox:
// the message itself, or a copy of it (see store.CopiesOf).
func (a *Actions) inboxCopy(ctx context.Context, id int64) (store.MessageRef, error) {
	ref, err := a.messageRef(ctx, id)
	if err != nil {
		return store.MessageRef{}, err
	}
	if ref.Role == "inbox" {
		return ref, nil
	}
	copies, err := a.local.CopiesOf(ctx, id)
	if err != nil {
		return store.MessageRef{}, err
	}
	for _, c := range copies {
		if c.Role == "inbox" {
			return c, nil
		}
	}
	return store.MessageRef{}, fmt.Errorf("message %d: %w", id, ErrNotInInbox)
}

// archiveMailbox returns the mailbox to archive to: the one marked
// \Archive, or else the one marked \All. On a server that marks neither,
// the mailbox named Archive counts as marked (see imap.ListMailboxes); if
// it has none, archiveMailbox makes it, on the server and here.
func (a *Actions) archiveMailbox(ctx context.Context, boxes []imap.MailboxInfo) (string, error) {
	all := ""
	for _, b := range boxes {
		switch b.Role() {
		case "archive":
			return b.Name, nil
		case "all":
			all = b.Name
		}
	}
	if all != "" {
		return all, nil
	}
	name := imap.ArchiveName(boxes)
	if err := a.remote.CreateMailbox(ctx, name); err != nil {
		return "", fmt.Errorf("make %s: %w", name, err)
	}
	// Here it is Archive at once, not a label until the next sync.
	_, err := a.local.UpsertMailbox(ctx, a.accountID, name)
	if err == nil {
		err = a.local.SetMailboxRole(ctx, a.accountID, name, "archive")
	}
	if err != nil {
		return "", fmt.Errorf("%s made on the server but not here (run sync): %w", name, err)
	}
	return name, nil
}

// SaveSent puts a copy of a message just sent into the mailbox for sent
// mail, marked as read, and returns that mailbox's name. A server without
// one gets a mailbox named Sent, as Thunderbird would make it; the next
// sync brings both here.
func (a *Actions) SaveSent(ctx context.Context, msg []byte, date time.Time) (string, error) {
	boxes, err := a.remote.ListMailboxes(ctx)
	if err != nil {
		return "", err
	}
	dest := ""
	for _, b := range boxes {
		if b.Role() == "sent" && b.Selectable() {
			dest = b.Name
			break
		}
	}
	if dest == "" {
		dest = imap.SentName(boxes)
		if err := a.remote.CreateMailbox(ctx, dest); err != nil {
			return "", fmt.Errorf("make %s: %w", dest, err)
		}
	}
	if err := a.remote.Append(ctx, dest, msg, []string{FlagSeen}, date); err != nil {
		return "", err
	}
	return dest, nil
}

// forGood reports whether a mailbox is one whose messages may be deleted for
// good: Trash and Spam. Anywhere else a mistake should still be undoable,
// and with Gmail expunging from another mailbox only takes a label away.
func forGood(role string) bool {
	return role == "trash" || role == "junk"
}

// DeleteForever deletes the message with the given local id for good, on the
// server and here. Only a message in Trash or Spam; elsewhere Delete moves to
// Trash first.
func (a *Actions) DeleteForever(ctx context.Context, id int64) error {
	ref, err := a.messageRef(ctx, id)
	if err != nil {
		return err
	}
	if !forGood(ref.Role) {
		return fmt.Errorf("message %d: %w", id, ErrNotTrash)
	}
	if err := a.remote.DeleteForever(ctx, ref.Mailbox, ref.UIDValidity, ref.UID); err != nil {
		return fmt.Errorf("message %d: %w", id, err)
	}
	if _, err := a.local.DeleteMessages(ctx, ref.MailboxID, []uint32{ref.UID}); err != nil {
		return fmt.Errorf("message %d deleted on the server but not locally (run sync): %w", id, err)
	}
	return nil
}

// Empty deletes every message of the mailbox with the given local id for
// good, on the server (also those not stored here) and here, and returns how
// many the server deleted. Only Trash and Spam.
func (a *Actions) Empty(ctx context.Context, mailboxID int64) (int, error) {
	mb, err := a.local.MailboxByID(ctx, mailboxID)
	if err != nil {
		return 0, err
	}
	if mb.AccountID != a.accountID {
		return 0, fmt.Errorf("mailbox %d belongs to another account: %w", mailboxID, store.ErrNotFound)
	}
	if !forGood(mb.Role) {
		return 0, fmt.Errorf("%s: %w", mb.Name, ErrNotTrash)
	}
	n, err := a.remote.Empty(ctx, mb.Name)
	if err != nil {
		return 0, fmt.Errorf("empty %s: %w", mb.Name, err)
	}
	if _, err := a.local.ClearMailbox(ctx, mailboxID); err != nil {
		return n, fmt.Errorf("%s emptied on the server but not locally (run sync): %w", mb.Name, err)
	}
	return n, nil
}

// Mailboxes lists the mailboxes on the server, for example to offer them as
// destinations of a move.
func (a *Actions) Mailboxes(ctx context.Context) ([]imap.MailboxInfo, error) {
	return a.remote.ListMailboxes(ctx)
}

// move moves the message on the server, then forgets it locally.
func (a *Actions) move(ctx context.Context, ref store.MessageRef, dest string) error {
	if err := a.remote.Move(ctx, ref.Mailbox, ref.UIDValidity, ref.UID, dest); err != nil {
		return fmt.Errorf("message %d: %w", ref.ID, err)
	}
	if _, err := a.local.DeleteMessages(ctx, ref.MailboxID, []uint32{ref.UID}); err != nil {
		return fmt.Errorf("message %d moved on the server but not locally (run sync): %w", ref.ID, err)
	}
	return nil
}

// trashMailbox returns the mailbox the server marks with the \Trash
// attribute, or "" if there is none.
func trashMailbox(boxes []imap.MailboxInfo) string {
	for _, b := range boxes {
		if hasAttr(b, `\Trash`) {
			return b.Name
		}
	}
	return ""
}

// canHoldMessages reports whether name is a mailbox in boxes that messages
// can be moved into.
func canHoldMessages(boxes []imap.MailboxInfo, name string) bool {
	for _, b := range boxes {
		if sameMailbox(b.Name, name) {
			return !hasAttr(b, `\Noselect`) && !hasAttr(b, `\NonExistent`)
		}
	}
	return false
}

// sameMailbox compares mailbox names. They are case-sensitive, except INBOX,
// which IMAP defines to be case-insensitive.
func sameMailbox(a, b string) bool {
	if strings.EqualFold(a, "INBOX") {
		return strings.EqualFold(b, "INBOX")
	}
	return a == b
}

// hasAttr reports whether the mailbox has an attribute such as \Trash.
// Attributes are case-insensitive.
func hasAttr(b imap.MailboxInfo, attr string) bool {
	return slices.ContainsFunc(b.Attrs, func(a string) bool { return strings.EqualFold(a, attr) })
}
