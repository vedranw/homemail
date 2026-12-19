package actions

import (
	"context"
	"errors"
	"fmt"

	"github.com/vedranw/homemail/internal/imap"
	"github.com/vedranw/homemail/internal/store"
)

// The changes of several messages at once, picked in a list. The messages
// are grouped by mailbox, and each group is changed with one command to the
// server where IMAP has one (flags, moving, deleting for good). A message
// that cannot be changed does not stop the others: each answers with the
// messages changed and, for the rest, why not.

// Failures says why each message that a change of several could not change
// was not changed, by local id.
type Failures map[int64]error

// group is the messages of one mailbox a change of several is about.
type group struct {
	mailboxID   int64
	mailbox     string
	role        string
	uidValidity uint32
	refs        []store.MessageRef
}

func (g group) uids() []uint32 {
	uids := make([]uint32, len(g.refs))
	for i, r := range g.refs {
		uids[i] = r.UID
	}
	return uids
}

// fail records err for every message of the group.
func (g group) fail(failed Failures, err error) {
	for _, r := range g.refs {
		failed[r.ID] = err
	}
}

// groups finds where the messages are and groups them by mailbox, in the
// order of their first message. An id this account has no message of
// fails with store.ErrNotFound; one given twice counts once.
func (a *Actions) groups(ctx context.Context, ids []int64) ([]group, Failures) {
	failed := Failures{}
	var list []group
	at := map[int64]int{} // mailbox id -> index in list
	seen := map[int64]bool{}
	for _, id := range ids {
		if seen[id] {
			continue
		}
		seen[id] = true
		ref, err := a.messageRef(ctx, id)
		if err != nil {
			failed[id] = err
			continue
		}
		i, ok := at[ref.MailboxID]
		if !ok {
			i = len(list)
			at[ref.MailboxID] = i
			list = append(list, group{mailboxID: ref.MailboxID, mailbox: ref.Mailbox, role: ref.Role, uidValidity: ref.UIDValidity})
		}
		list[i].refs = append(list[i].refs, ref)
	}
	return list, failed
}

// SetFlagOf turns a flag on or off for several messages, like SetFlag for
// one, and returns the ids of those changed.
func (a *Actions) SetFlagOf(ctx context.Context, ids []int64, flag string, on bool) ([]int64, Failures) {
	groups, failed := a.groups(ctx, ids)
	op := imap.AddFlags
	if !on {
		op = imap.RemoveFlags
	}
	var done []int64
	for _, g := range groups {
		flags, err := a.remote.UpdateFlagsOf(ctx, g.mailbox, g.uidValidity, g.uids(), op, flag)
		if err != nil {
			g.fail(failed, err)
			continue
		}
		for _, r := range g.refs {
			f, ok := flags[r.UID]
			if !ok {
				failed[r.ID] = fmt.Errorf("message %d: %w", r.ID, imap.ErrMessageGone)
				continue
			}
			// What the server says the flags are now, as SetFlag stores.
			if err := a.local.SetFlags(ctx, r.MailboxID, r.UID, imap.NormalizeFlags(f)); err != nil {
				failed[r.ID] = fmt.Errorf("message %d changed on the server but not locally (run sync): %w", r.ID, err)
				continue
			}
			done = append(done, r.ID)
		}
	}
	return done, failed
}

// MoveOf moves several messages to the mailbox dest, like Move one, and
// returns the ids of those moved.
func (a *Actions) MoveOf(ctx context.Context, ids []int64, dest string) ([]int64, Failures) {
	return a.moveOf(ctx, ids, func(boxes []imap.MailboxInfo) (string, error) {
		if !canHoldMessages(boxes, dest) {
			return "", fmt.Errorf("%q: %w", dest, ErrNoSuchMailbox)
		}
		return dest, nil
	})
}

// DeleteOf moves several messages to Trash, like Delete one, and returns
// the ids of those moved and the name of Trash.
func (a *Actions) DeleteOf(ctx context.Context, ids []int64) ([]int64, Failures, string) {
	var trash string
	done, failed := a.moveOf(ctx, ids, func(boxes []imap.MailboxInfo) (string, error) {
		if trash = trashMailbox(boxes); trash == "" {
			return "", ErrNoTrash
		}
		return trash, nil
	})
	return done, failed, trash
}

// SpamOf moves several messages to the mailbox the server marks \Junk,
// which teaches its spam filter, and returns the ids of those moved and
// the name of that mailbox.
func (a *Actions) SpamOf(ctx context.Context, ids []int64) ([]int64, Failures, string) {
	var junk string
	done, failed := a.moveOf(ctx, ids, func(boxes []imap.MailboxInfo) (string, error) {
		for _, b := range boxes {
			if b.Role() == "junk" {
				junk = b.Name
				return junk, nil
			}
		}
		return "", fmt.Errorf("the server marks no mailbox as \\Junk: %w", ErrNoSuchMailbox)
	})
	return done, failed, junk
}

// ArchiveOf archives several messages, like Archive one, and returns the
// ids of those archived (the ids asked about, not those of their copies in
// the inbox) and where they went.
func (a *Actions) ArchiveOf(ctx context.Context, ids []int64) ([]int64, Failures, string) {
	failed := Failures{}
	asked := map[int64][]int64{} // the inbox copy's id: the ids asked about
	var inbox []int64
	for _, id := range ids {
		ref, err := a.inboxCopy(ctx, id)
		if err != nil {
			failed[id] = err
			continue
		}
		if _, seen := asked[ref.ID]; !seen {
			inbox = append(inbox, ref.ID)
		}
		asked[ref.ID] = append(asked[ref.ID], id)
	}
	if len(inbox) == 0 {
		return nil, failed, ""
	}
	var dest string
	moved, more := a.moveOf(ctx, inbox, func(boxes []imap.MailboxInfo) (string, error) {
		var err error
		dest, err = a.archiveMailbox(ctx, boxes)
		return dest, err
	})
	var done []int64
	for _, id := range moved {
		done = append(done, asked[id]...)
	}
	for id, err := range more {
		for _, orig := range asked[id] {
			failed[orig] = err
		}
	}
	return done, failed, dest
}

// moveOf moves the messages to the mailbox that where picks from the
// server's, group by group, and forgets them here.
func (a *Actions) moveOf(ctx context.Context, ids []int64, where func([]imap.MailboxInfo) (string, error)) ([]int64, Failures) {
	groups, failed := a.groups(ctx, ids)
	if len(groups) == 0 {
		return nil, failed
	}
	boxes, err := a.remote.ListMailboxes(ctx)
	if err == nil {
		var dest string
		if dest, err = where(boxes); err == nil {
			return a.moveGroups(ctx, groups, failed, dest)
		}
	}
	for _, g := range groups {
		g.fail(failed, err)
	}
	return nil, failed
}

func (a *Actions) moveGroups(ctx context.Context, groups []group, failed Failures, dest string) ([]int64, Failures) {
	var done []int64
	for _, g := range groups {
		if sameMailbox(g.mailbox, dest) {
			g.fail(failed, fmt.Errorf("%s: %w", dest, ErrAlreadyThere))
			continue
		}
		gone, err := a.remote.MoveMessages(ctx, g.mailbox, g.uidValidity, g.uids(), dest)
		if err != nil {
			g.fail(failed, fmt.Errorf("move to %s: %w", dest, err))
			continue
		}
		done = append(done, a.forget(ctx, g, gone, failed, "moved")...)
	}
	return done, failed
}

// DeleteForeverOf deletes several messages of Trash and Spam for good, like
// DeleteForever one, and returns the ids of those deleted.
func (a *Actions) DeleteForeverOf(ctx context.Context, ids []int64) ([]int64, Failures) {
	groups, failed := a.groups(ctx, ids)
	var done []int64
	for _, g := range groups {
		if !forGood(g.role) {
			g.fail(failed, fmt.Errorf("%s: %w", g.mailbox, ErrNotTrash))
			continue
		}
		gone, err := a.remote.DeleteForeverMessages(ctx, g.mailbox, g.uidValidity, g.uids())
		if err != nil {
			g.fail(failed, err)
			continue
		}
		done = append(done, a.forget(ctx, g, gone, failed, "deleted")...)
	}
	return done, failed
}

// forget deletes here the messages of the group that left the mailbox on
// the server, all but those gone from it before (which the next sync
// forgets), and returns their ids.
func (a *Actions) forget(ctx context.Context, g group, gone []uint32, failed Failures, what string) []int64 {
	isGone := map[uint32]bool{}
	for _, uid := range gone {
		isGone[uid] = true
	}
	var done []int64
	var uids []uint32
	for _, r := range g.refs {
		if isGone[r.UID] {
			failed[r.ID] = fmt.Errorf("message %d: %w", r.ID, imap.ErrMessageGone)
			continue
		}
		done = append(done, r.ID)
		uids = append(uids, r.UID)
	}
	if len(uids) == 0 {
		return nil
	}
	if _, err := a.local.DeleteMessages(ctx, g.mailboxID, uids); err != nil {
		err = fmt.Errorf("%d messages %s on the server but not locally (run sync): %w", len(uids), what, err)
		for _, id := range done {
			failed[id] = err
		}
		return nil
	}
	return done
}

// ChangeLabelsOf gives several messages the labels in add and takes away
// those in remove, as ChangeLabels does for one, and returns what it did
// to each it changed.
func (a *Actions) ChangeLabelsOf(ctx context.Context, ids []int64, add, remove []int64) (map[int64]LabelChange, Failures) {
	done := map[int64]LabelChange{}
	failed := Failures{}
	for _, id := range ids {
		if _, ok := done[id]; ok {
			continue
		}
		if _, ok := failed[id]; ok {
			continue
		}
		change, err := a.ChangeLabels(ctx, id, add, remove)
		if err != nil {
			failed[id] = err
			// The same for each: a label that does not exist will not for
			// the next message either. Say so for all at once.
			if errors.Is(err, ErrNoSuchMailbox) || errors.Is(err, ErrNotLabel) || ctx.Err() != nil {
				for _, other := range ids {
					if _, ok := done[other]; !ok {
						failed[other] = err
					}
				}
				break
			}
			continue
		}
		done[id] = change
	}
	return done, failed
}
