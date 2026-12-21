package actions

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/vedranw/homemail/internal/imap"
	"github.com/vedranw/homemail/internal/store"
)

// A label is an ordinary mailbox, one without a role: with Gmail a label,
// with other servers a folder. Inbox, Sent, Spam and the like belong to the
// server and are not renamed or deleted here.

// maxLabelLength is the longest name a label may have, in characters.
const maxLabelLength = 100

var (
	// ErrInvalidLabel means a name cannot be a label's.
	ErrInvalidLabel = errors.New("invalid label name")
	// ErrLabelExists means a mailbox of that name exists already.
	ErrLabelExists = errors.New("a label or mailbox of that name exists already")
	// ErrNotLabel means the mailbox has a role (Inbox, Sent, Spam, ...),
	// which only the mail server changes.
	ErrNotLabel = errors.New("only labels can be renamed or deleted, not Inbox, Sent, Spam and the like")
	// ErrHasSublabels means the label has labels below it, which would
	// go with it on some servers and stay behind on others.
	ErrHasSublabels = errors.New("the label has labels below it; delete those first")
	// ErrLastCopy means taking the label away would delete the message.
	// Only Gmail keeps every message in All Mail; on other servers a label
	// is a folder like any other, and this one holds the only copy. One in
	// Trash or Spam does not count: it goes when they are emptied.
	ErrLastCopy = errors.New("this is the only copy of the message outside Trash and Spam; move it elsewhere instead of taking the label away")
)

// CreateLabel makes a new label on the server, and here, where it shows at
// once, before the next sync.
func (a *Actions) CreateLabel(ctx context.Context, name string) (store.Mailbox, error) {
	boxes, err := a.remote.ListMailboxes(ctx)
	if err != nil {
		return store.Mailbox{}, err
	}
	name, err = labelName(name, delimOf(boxes))
	if err != nil {
		return store.Mailbox{}, err
	}
	if taken(boxes, name, "") {
		return store.Mailbox{}, fmt.Errorf("%q: %w", name, ErrLabelExists)
	}
	if err := a.remote.CreateMailbox(ctx, name); err != nil {
		return store.Mailbox{}, err
	}
	mb, err := a.local.UpsertMailbox(ctx, a.accountID, name)
	if err != nil {
		return store.Mailbox{}, fmt.Errorf("label %q made on the server but not here (run sync): %w", name, err)
	}
	return mb, nil
}

// RenameLabel renames the label with the given local id, and the labels
// below it, on the server and here. Its messages keep it.
func (a *Actions) RenameLabel(ctx context.Context, mailboxID int64, newName string) (store.Mailbox, error) {
	mb, err := a.label(ctx, mailboxID)
	if err != nil {
		return store.Mailbox{}, err
	}
	boxes, err := a.remote.ListMailboxes(ctx)
	if err != nil {
		return store.Mailbox{}, err
	}
	delim := delimOf(boxes)
	newName, err = labelName(newName, delim)
	if err != nil {
		return store.Mailbox{}, err
	}
	if newName == mb.Name {
		return mb, nil
	}
	if !onServer(boxes, mb.Name) {
		return store.Mailbox{}, fmt.Errorf("%q: %w", mb.Name, ErrNoSuchMailbox)
	}
	if taken(boxes, newName, mb.Name) {
		return store.Mailbox{}, fmt.Errorf("%q: %w", newName, ErrLabelExists)
	}
	if delim != 0 && strings.HasPrefix(newName, mb.Name+string(delim)) {
		return store.Mailbox{}, fmt.Errorf("%q cannot go below itself: %w", mb.Name, ErrInvalidLabel)
	}
	if err := a.remote.RenameMailbox(ctx, mb.Name, newName); err != nil {
		return store.Mailbox{}, err
	}
	if err := a.local.RenameMailbox(ctx, mb.ID, newName, delim); err != nil {
		return store.Mailbox{}, fmt.Errorf("label renamed on the server but not here (run sync): %w", err)
	}
	return a.local.MailboxByID(ctx, mb.ID)
}

// DeleteLabel deletes the label with the given local id, on the server and
// here. With Gmail its messages stay in All Mail and keep their other
// labels; other servers delete the messages in the folder with it.
func (a *Actions) DeleteLabel(ctx context.Context, mailboxID int64) error {
	mb, err := a.label(ctx, mailboxID)
	if err != nil {
		return err
	}
	boxes, err := a.remote.ListMailboxes(ctx)
	if err != nil {
		return err
	}
	if delim := delimOf(boxes); delim != 0 {
		below := mb.Name + string(delim)
		for _, b := range boxes {
			if strings.HasPrefix(b.Name, below) {
				return fmt.Errorf("%q: %w", mb.Name, ErrHasSublabels)
			}
		}
	}
	// Gone from the server already (deleted in another program): only the
	// local copy is left to forget.
	if onServer(boxes, mb.Name) {
		if err := a.remote.DeleteMailbox(ctx, mb.Name); err != nil {
			return err
		}
	}
	if err := a.local.DeleteMailbox(ctx, mb.ID); err != nil {
		return fmt.Errorf("label deleted on the server but not here (run sync): %w", err)
	}
	return nil
}

// LabelChange is what ChangeLabels did.
type LabelChange struct {
	// Labels are the ids of the labels the message has now.
	Labels []int64
	// Gone is true when the message was asked for in a label that was
	// taken away: its id is no more, the message lives on elsewhere.
	Gone bool
}

// ChangeLabels gives the message with the given local id the labels in add
// and takes away those in remove, ids of label mailboxes of the account. A
// label it has already, or does not have, is skipped. No label may be in
// both lists.
//
// A label is a mailbox, so adding one copies the message into it (COPY),
// and taking one away deletes the copy there. With Gmail both change only
// the labels of the one message; elsewhere the copies are separate
// messages, and the last one outside Trash and Spam is never deleted
// (ErrLastCopy). The copy is stored here at once when the server says where
// it went (UIDPLUS); otherwise the next sync of the label brings it.
//
// The labels are changed one after the other. If one fails, those before
// it stay changed, and the error is returned.
func (a *Actions) ChangeLabels(ctx context.Context, id int64, add, remove []int64) (LabelChange, error) {
	ref, err := a.messageRef(ctx, id)
	if err != nil {
		return LabelChange{}, err
	}
	labels := map[int64]store.Mailbox{}
	for _, l := range slices.Concat(add, remove) {
		if slices.Contains(add, l) && slices.Contains(remove, l) {
			return LabelChange{}, fmt.Errorf("label %d is both to be added and taken away", l)
		}
		mb, err := a.label(ctx, l)
		if errors.Is(err, store.ErrNotFound) {
			return LabelChange{}, fmt.Errorf("label %d: %w", l, ErrNoSuchMailbox)
		}
		if err != nil {
			return LabelChange{}, err
		}
		labels[l] = mb
	}
	copies, err := a.local.CopiesOf(ctx, id)
	if err != nil {
		return LabelChange{}, err
	}
	boxes, err := a.remote.ListMailboxes(ctx)
	if err != nil {
		return LabelChange{}, err
	}
	in := func(l int64) bool {
		return slices.ContainsFunc(copies, func(c store.MessageRef) bool { return c.MailboxID == l })
	}

	// Adding first: a copy made in one label lets the last one go from
	// another, which is how a message moves between labels elsewhere than
	// Gmail.
	var unstored []int64 // labelled on the server, not stored here yet
	for _, l := range add {
		mb := labels[l]
		if in(l) || slices.Contains(unstored, l) {
			continue
		}
		if !canHoldMessages(boxes, mb.Name) {
			return LabelChange{}, fmt.Errorf("%q: %w", mb.Name, ErrNoSuchMailbox)
		}
		validity, uid, err := a.remote.Copy(ctx, ref.Mailbox, ref.UIDValidity, ref.UID, mb.Name)
		if err != nil {
			return LabelChange{}, fmt.Errorf("message %d, label %s: %w", id, mb.Name, err)
		}
		// A label never synced has no UIDVALIDITY yet; its first sync finds
		// the copy stored and keeps it.
		if uid == 0 || (mb.UIDValidity != 0 && mb.UIDValidity != validity) {
			unstored = append(unstored, l)
			continue
		}
		if mb.UIDValidity == 0 {
			// Without it, the copy could not be changed again before the
			// label's first sync: taking the label away would fail.
			if err := a.local.AdoptUIDValidity(ctx, mb.ID, validity); err != nil {
				return LabelChange{}, fmt.Errorf("message %d labelled %s on the server but not here (run sync): %w", id, mb.Name, err)
			}
		}
		if _, err := a.local.CopyMessage(ctx, ref.ID, mb.ID, uid, ref.Flags, false); err != nil {
			return LabelChange{}, fmt.Errorf("message %d labelled %s on the server but not here (run sync): %w", id, mb.Name, err)
		}
		copies = append(copies, store.MessageRef{AccountID: a.accountID, MailboxID: mb.ID, Mailbox: mb.Name, UID: uid, UIDValidity: validity})
	}

	var change LabelChange
	keepsAll := slices.ContainsFunc(boxes, func(b imap.MailboxInfo) bool { return b.Role() == "all" })
	for _, l := range remove {
		mb := labels[l]
		var here, elsewhere []store.MessageRef
		lasting := len(unstored) > 0 // a copy stays that is not in Trash or Spam
		for _, c := range copies {
			if c.MailboxID == l {
				here = append(here, c)
				continue
			}
			elsewhere = append(elsewhere, c)
			if !forGood(c.Role) {
				lasting = true
			}
		}
		if len(here) == 0 {
			continue
		}
		if !keepsAll && !lasting {
			return change, fmt.Errorf("message %d, label %s: %w", id, mb.Name, ErrLastCopy)
		}
		for _, c := range here {
			// Gone already from the server is as good as taken away.
			if err := a.remote.DeleteForever(ctx, c.Mailbox, c.UIDValidity, c.UID); err != nil && !errors.Is(err, imap.ErrMessageGone) {
				return change, fmt.Errorf("message %d, label %s: %w", id, mb.Name, err)
			}
			if _, err := a.local.DeleteMessages(ctx, c.MailboxID, []uint32{c.UID}); err != nil {
				return change, fmt.Errorf("message %d unlabelled %s on the server but not here (run sync): %w", id, mb.Name, err)
			}
			if c.ID == id {
				change.Gone = true
			}
		}
		copies = elsewhere
	}

	change.Labels = store.Labels(copies)
	for _, l := range unstored {
		if !slices.Contains(change.Labels, l) {
			change.Labels = append(change.Labels, l)
		}
	}
	slices.Sort(change.Labels)
	return change, nil
}

// label returns the mailbox with the local id if it is a label of this
// account.
func (a *Actions) label(ctx context.Context, mailboxID int64) (store.Mailbox, error) {
	mb, err := a.local.MailboxByID(ctx, mailboxID)
	if err != nil {
		return store.Mailbox{}, err
	}
	if mb.AccountID != a.accountID {
		return store.Mailbox{}, fmt.Errorf("mailbox %d belongs to another account: %w", mailboxID, store.ErrNotFound)
	}
	if mb.Role != "" {
		return store.Mailbox{}, fmt.Errorf("%s: %w", mb.Name, ErrNotLabel)
	}
	return mb, nil
}

// labelName returns the name without the spaces around it, or
// ErrInvalidLabel: empty, too long, with control characters, an empty level
// ("Work//Old", "/Work"), INBOX, or below Gmail's own "[Gmail]".
func labelName(name string, delim rune) (string, error) {
	name = strings.TrimSpace(name)
	invalid := func(why string) (string, error) {
		return "", fmt.Errorf("%q %s: %w", name, why, ErrInvalidLabel)
	}
	switch {
	case name == "":
		return invalid("is empty")
	case utf8.RuneCountInString(name) > maxLabelLength:
		return invalid(fmt.Sprintf("is longer than %d characters", maxLabelLength))
	case strings.ContainsFunc(name, unicode.IsControl):
		return invalid("has control characters")
	}
	first := name
	if delim != 0 {
		levels := strings.Split(name, string(delim))
		for _, l := range levels {
			if strings.TrimSpace(l) == "" {
				return invalid("has an empty level")
			}
		}
		first = levels[0]
	}
	if strings.EqualFold(first, "INBOX") || strings.EqualFold(first, "[Gmail]") || strings.EqualFold(first, "[Google Mail]") {
		return invalid("belongs to the server")
	}
	return name, nil
}

// delimOf returns the hierarchy delimiter the server uses, 0 if none.
func delimOf(boxes []imap.MailboxInfo) rune {
	for _, b := range boxes {
		if b.Delim != 0 {
			return b.Delim
		}
	}
	return 0
}

// onServer reports whether boxes has a mailbox of exactly this name.
func onServer(boxes []imap.MailboxInfo, name string) bool {
	for _, b := range boxes {
		if sameMailbox(b.Name, name) {
			return true
		}
	}
	return false
}

// taken reports whether a mailbox other than except has the name, in any
// letter case: Gmail does not tell "Work" from "work", and two labels that
// differ only so would be confusing anywhere.
func taken(boxes []imap.MailboxInfo, name, except string) bool {
	for _, b := range boxes {
		if strings.EqualFold(b.Name, name) && b.Name != except {
			return true
		}
	}
	return false
}
