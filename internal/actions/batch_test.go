package actions

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/vedranw/homemail/internal/imap"
	"github.com/vedranw/homemail/internal/store"
)

// batchFakes holds messages 1 and 2 in INBOX (mailbox 1), 3 in Archive
// (mailbox 2), 4 in Trash (mailbox 3) and 9 of another account, on a server
// with Trash and Spam.
func batchFakes() (*fakeRemote, *fakeLocal) {
	remote, local := newFakes()
	remote.mailboxes = []imap.MailboxInfo{
		{Name: "INBOX"},
		{Name: "Archive"},
		{Name: "Trash", Attrs: []string{`\Trash`}},
		{Name: "Spam", Attrs: []string{`\Junk`}},
	}
	remote.result = []string{`\Seen`}
	local.refs = map[int64]store.MessageRef{
		1: {ID: 1, AccountID: testAccount, MailboxID: 1, Role: "inbox", Mailbox: "INBOX", UID: 11, UIDValidity: 7},
		2: {ID: 2, AccountID: testAccount, MailboxID: 1, Role: "inbox", Mailbox: "INBOX", UID: 12, UIDValidity: 7},
		3: {ID: 3, AccountID: testAccount, MailboxID: 2, Mailbox: "Archive", UID: 13, UIDValidity: 8},
		4: {ID: 4, AccountID: testAccount, MailboxID: 3, Role: "trash", Mailbox: "Trash", UID: 14, UIDValidity: 9},
		9: {ID: 9, AccountID: testAccount + 1, MailboxID: 5, Mailbox: "INBOX", UID: 19, UIDValidity: 7},
	}
	return remote, local
}

// failedIDs returns the ids of the failures, sorted.
func failedIDs(failed Failures) []int64 {
	var ids []int64
	for id := range failed {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	return ids
}

func TestSetFlagOfGroupsByMailbox(t *testing.T) {
	remote, local := batchFakes()
	remote.gone = []uint32{12}

	done, failed := New(remote, local, testAccount).SetFlagOf(context.Background(), []int64{1, 2, 3, 1, 9, 77}, FlagSeen, true)

	// One command per mailbox, with all of its messages.
	want := []string{`flags INBOX 7 [11 12] 0 [\Seen]`, `flags Archive 8 [13] 0 [\Seen]`}
	if !slices.Equal(remote.many, want) {
		t.Errorf("server calls = %q, want %q", remote.many, want)
	}
	if !slices.Equal(done, []int64{1, 3}) {
		t.Errorf("done = %v, want [1 3]", done)
	}
	if !slices.Equal(failedIDs(failed), []int64{2, 9, 77}) {
		t.Errorf("failed = %v, want 2 (gone), 9 (another account's) and 77 (unknown)", failed)
	}
	if !errors.Is(failed[2], imap.ErrMessageGone) || !errors.Is(failed[9], store.ErrNotFound) || !errors.Is(failed[77], store.ErrNotFound) {
		t.Errorf("reasons = %v", failed)
	}
	if !slices.Equal(local.setFlags, []string{"1 11", "2 13"}) {
		t.Errorf("stored flags of %q, want INBOX 11 and Archive 13", local.setFlags)
	}
}

func TestSetFlagOfServerFails(t *testing.T) {
	remote, local := batchFakes()
	remote.manyErr = errBoom

	done, failed := New(remote, local, testAccount).SetFlagOf(context.Background(), []int64{1, 2}, FlagStarred, false)
	if len(done) != 0 || !errors.Is(failed[1], errBoom) || !errors.Is(failed[2], errBoom) {
		t.Errorf("done %v, failed %v; want both failed with the server's error", done, failed)
	}
	if len(local.setFlags) != 0 {
		t.Errorf("stored %q though the server refused", local.setFlags)
	}
}

func TestMoveOf(t *testing.T) {
	remote, local := batchFakes()
	remote.gone = []uint32{12}

	done, failed := New(remote, local, testAccount).MoveOf(context.Background(), []int64{1, 2, 3}, "Archive")

	if want := []string{"move INBOX 7 [11 12] Archive"}; !slices.Equal(remote.many, want) {
		t.Errorf("server calls = %q, want %q", remote.many, want)
	}
	if !slices.Equal(done, []int64{1}) {
		t.Errorf("done = %v, want [1]", done)
	}
	if !errors.Is(failed[2], imap.ErrMessageGone) || !errors.Is(failed[3], ErrAlreadyThere) {
		t.Errorf("failed = %v; want 2 gone, 3 in Archive already", failed)
	}
	// Only the moved one is forgotten here; the gone one is the sync's.
	if !slices.Equal(local.deleted, []uint32{11}) || !slices.Equal(local.deletedIn, []int64{1}) {
		t.Errorf("deleted here %v in %v, want 11 in INBOX", local.deleted, local.deletedIn)
	}

	remote, local = batchFakes()
	_, failed = New(remote, local, testAccount).MoveOf(context.Background(), []int64{1, 3}, "Nowhere")
	if !errors.Is(failed[1], ErrNoSuchMailbox) || !errors.Is(failed[3], ErrNoSuchMailbox) || len(remote.many) != 0 {
		t.Errorf("to an unknown mailbox: failed %v, calls %q", failed, remote.many)
	}
}

func TestDeleteAndSpamOf(t *testing.T) {
	remote, local := batchFakes()
	done, failed, trash := New(remote, local, testAccount).DeleteOf(context.Background(), []int64{1, 4})
	if trash != "Trash" || !slices.Equal(done, []int64{1}) || !errors.Is(failed[4], ErrAlreadyThere) {
		t.Errorf("DeleteOf = %v, %v, %q; want 1 to Trash, 4 there already", done, failed, trash)
	}

	remote, local = batchFakes()
	done, failed, junk := New(remote, local, testAccount).SpamOf(context.Background(), []int64{1, 3})
	if junk != "Spam" || !slices.Equal(done, []int64{1, 3}) || len(failed) != 0 {
		t.Errorf("SpamOf = %v, %v, %q; want both to Spam", done, failed, junk)
	}
	if want := []string{"move INBOX 7 [11] Spam", "move Archive 8 [13] Spam"}; !slices.Equal(remote.many, want) {
		t.Errorf("server calls = %q, want %q", remote.many, want)
	}

	remote, local = batchFakes()
	remote.mailboxes = remote.mailboxes[:2] // no Trash, no Spam
	if _, failed, _ := New(remote, local, testAccount).DeleteOf(context.Background(), []int64{1}); !errors.Is(failed[1], ErrNoTrash) {
		t.Errorf("without Trash: %v, want ErrNoTrash", failed)
	}
	if _, failed, _ := New(remote, local, testAccount).SpamOf(context.Background(), []int64{1}); !errors.Is(failed[1], ErrNoSuchMailbox) {
		t.Errorf("without Spam: %v, want ErrNoSuchMailbox", failed)
	}
}

func TestDeleteForeverOf(t *testing.T) {
	remote, local := batchFakes()

	done, failed := New(remote, local, testAccount).DeleteForeverOf(context.Background(), []int64{4, 1})
	if want := []string{"forever Trash 9 [14]"}; !slices.Equal(remote.many, want) {
		t.Errorf("server calls = %q, want %q", remote.many, want)
	}
	if !slices.Equal(done, []int64{4}) || !errors.Is(failed[1], ErrNotTrash) {
		t.Errorf("done %v, failed %v; want 4 deleted, 1 refused outside Trash", done, failed)
	}
}

func TestChangeLabelsOf(t *testing.T) {
	remote, local := taggedFakes(true)
	local.refs = map[int64]store.MessageRef{3: local.ref, 5: {ID: 5, AccountID: testAccount, MailboxID: 1, Role: "inbox", Mailbox: "INBOX", UID: 1119, UIDValidity: 7}}

	done, failed := New(remote, local, testAccount).ChangeLabelsOf(context.Background(), []int64{3, 5, 3}, []int64{21}, nil)
	if len(failed) != 0 || len(done) != 2 {
		t.Fatalf("done %v, failed %v; want both", done, failed)
	}
	if len(remote.copies) != 2 {
		t.Errorf("copies on the server = %v, want one for each message", remote.copies)
	}

	// A label that is not there fails for every message, after the first.
	remote, local = taggedFakes(true)
	local.refs = map[int64]store.MessageRef{3: local.ref, 5: local.ref}
	done, failed = New(remote, local, testAccount).ChangeLabelsOf(context.Background(), []int64{3, 5}, []int64{99}, nil)
	if len(done) != 0 || !errors.Is(failed[3], ErrNoSuchMailbox) || !errors.Is(failed[5], ErrNoSuchMailbox) {
		t.Errorf("unknown label: done %v, failed %v", done, failed)
	}
}

func TestArchiveOf(t *testing.T) {
	remote, local := newFakes()
	remote.mailboxes = gmailBoxes
	inbox := store.MessageRef{ID: 1, AccountID: testAccount, MailboxID: 1, Role: "inbox", Mailbox: "INBOX", UID: 11, UIDValidity: 7}
	starred := store.MessageRef{ID: 2, AccountID: testAccount, MailboxID: 4, Role: "flagged", Mailbox: "[Gmail]/Starred", UID: 21, UIDValidity: 9}
	archived := store.MessageRef{ID: 3, AccountID: testAccount, MailboxID: 5, Role: "all", Mailbox: "[Gmail]/All Mail", UID: 31, UIDValidity: 8}
	other := store.MessageRef{ID: 5, AccountID: testAccount, MailboxID: 1, Role: "inbox", Mailbox: "INBOX", UID: 12, UIDValidity: 7}
	local.refs = map[int64]store.MessageRef{1: inbox, 2: starred, 3: archived, 5: other}
	// 2 is the starred copy of 1; 3 is in no inbox.
	local.copiesBy = map[int64][]store.MessageRef{2: {inbox, starred}, 3: {archived}}

	done, failed, dest := New(remote, local, testAccount).ArchiveOf(context.Background(), []int64{1, 2, 3, 5})

	if dest != "[Gmail]/All Mail" {
		t.Errorf("dest = %q", dest)
	}
	slices.Sort(done)
	if !slices.Equal(done, []int64{1, 2, 5}) || len(failed) != 1 || !errors.Is(failed[3], ErrNotInInbox) {
		t.Errorf("done %v, failed %v; want 1, 2 and 5, and 3 not in the inbox", done, failed)
	}
	// One command, each message once.
	if want := []string{"move INBOX 7 [11 12] [Gmail]/All Mail"}; !slices.Equal(remote.many, want) {
		t.Errorf("server calls = %q, want %q", remote.many, want)
	}

	remote, local = newFakes()
	remote.mailboxes = remote.mailboxes[:1]
	remote.labelErr = errBoom
	local.refs = map[int64]store.MessageRef{1: inbox}
	if _, failed, _ := New(remote, local, testAccount).ArchiveOf(context.Background(), []int64{1}); !errors.Is(failed[1], errBoom) {
		t.Errorf("Archive not made: %v, want boom", failed)
	}
}
