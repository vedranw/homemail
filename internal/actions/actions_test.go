package actions

import (
	"context"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/vedranw/homemail/internal/imap"
	"github.com/vedranw/homemail/internal/store"
)

var errBoom = errors.New("boom")

// testAccount is the account the actions in the tests work for.
const testAccount = 4

type updateCall struct {
	mailbox     string
	uidValidity uint32
	uid         uint32
	op          imap.FlagOp
	flags       []string
}

type moveCall struct {
	mailbox     string
	uidValidity uint32
	uid         uint32
	dest        string
}

// fakeRemote records calls and answers with the flags it was told to return.
type fakeRemote struct {
	calls  []updateCall
	result []string
	err    error

	moves     []moveCall
	moveErr   error
	mailboxes []imap.MailboxInfo
	listErr   error

	reads   []string // ReadPart calls: mailbox, uidvalidity, uid, part
	readErr error

	forever  []string // DeleteForever calls: mailbox, uidvalidity, uid
	emptied  []string // Empty calls: mailbox
	emptyN   int      // what Empty answers
	purgeErr error    // for DeleteForever and Empty

	labelCalls []string // CreateMailbox, RenameMailbox, DeleteMailbox calls
	labelErr   error

	appended  []string // Append calls: mailbox, flags and the message
	appendErr error

	many    []string // the calls for several messages
	manyErr error
	gone    []uint32 // UIDs those find missing

	copies       []moveCall // Copy calls
	copyErr      error
	copyValidity uint32 // what Copy answers: the UIDVALIDITY of the target
	copyUID      uint32 // and the UID there, 0 for a server without UIDPLUS
}

// The commands for several messages: recorded, with gone the UIDs they
// find missing and manyErr their error.
func (f *fakeRemote) UpdateFlagsOf(_ context.Context, mailbox string, uidValidity uint32, uids []uint32, op imap.FlagOp, flags ...string) (map[uint32][]string, error) {
	f.many = append(f.many, fmt.Sprintf("flags %s %d %v %v %v", mailbox, uidValidity, uids, op, flags))
	if f.manyErr != nil {
		return nil, f.manyErr
	}
	got := map[uint32][]string{}
	for _, uid := range uids {
		if !slices.Contains(f.gone, uid) {
			got[uid] = f.result
		}
	}
	return got, nil
}

func (f *fakeRemote) MoveMessages(_ context.Context, mailbox string, uidValidity uint32, uids []uint32, dest string) ([]uint32, error) {
	f.many = append(f.many, fmt.Sprintf("move %s %d %v %s", mailbox, uidValidity, uids, dest))
	return f.goneOf(uids), f.manyErr
}

func (f *fakeRemote) DeleteForeverMessages(_ context.Context, mailbox string, uidValidity uint32, uids []uint32) ([]uint32, error) {
	f.many = append(f.many, fmt.Sprintf("forever %s %d %v", mailbox, uidValidity, uids))
	return f.goneOf(uids), f.manyErr
}

func (f *fakeRemote) goneOf(uids []uint32) []uint32 {
	var gone []uint32
	for _, uid := range uids {
		if slices.Contains(f.gone, uid) {
			gone = append(gone, uid)
		}
	}
	return gone
}

func (f *fakeRemote) Copy(_ context.Context, mailbox string, uidValidity, uid uint32, dest string) (uint32, uint32, error) {
	f.copies = append(f.copies, moveCall{mailbox, uidValidity, uid, dest})
	if f.copyErr != nil {
		return 0, 0, f.copyErr
	}
	return f.copyValidity, f.copyUID, nil
}

func (f *fakeRemote) CreateMailbox(_ context.Context, name string) error {
	f.labelCalls = append(f.labelCalls, "create "+name)
	return f.labelErr
}

func (f *fakeRemote) Append(_ context.Context, mailbox string, msg []byte, flags []string, _ time.Time) error {
	f.appended = append(f.appended, fmt.Sprintf("%s %v %s", mailbox, flags, msg))
	return f.appendErr
}

func (f *fakeRemote) RenameMailbox(_ context.Context, name, newName string) error {
	f.labelCalls = append(f.labelCalls, "rename "+name+" -> "+newName)
	return f.labelErr
}

func (f *fakeRemote) DeleteMailbox(_ context.Context, name string) error {
	f.labelCalls = append(f.labelCalls, "delete "+name)
	return f.labelErr
}

func (f *fakeRemote) DeleteForever(_ context.Context, mailbox string, uidValidity, uid uint32) error {
	f.forever = append(f.forever, fmt.Sprintf("%s %d %d", mailbox, uidValidity, uid))
	return f.purgeErr
}

func (f *fakeRemote) Empty(_ context.Context, mailbox string) (int, error) {
	f.emptied = append(f.emptied, mailbox)
	return f.emptyN, f.purgeErr
}

func (f *fakeRemote) Move(_ context.Context, mailbox string, uidValidity, uid uint32, dest string) error {
	f.moves = append(f.moves, moveCall{mailbox, uidValidity, uid, dest})
	return f.moveErr
}

func (f *fakeRemote) ListMailboxes(context.Context) ([]imap.MailboxInfo, error) {
	return f.mailboxes, f.listErr
}

func (f *fakeRemote) ReadPart(_ context.Context, mailbox string, uidValidity, uid uint32, part string, read func(io.Reader) error) error {
	f.reads = append(f.reads, fmt.Sprintf("%s %d %d %s", mailbox, uidValidity, uid, part))
	if f.readErr != nil {
		return f.readErr
	}
	return read(strings.NewReader("content of " + part))
}

func (f *fakeRemote) UpdateFlags(_ context.Context, mailbox string, uidValidity, uid uint32, op imap.FlagOp, flags ...string) ([]string, error) {
	f.calls = append(f.calls, updateCall{mailbox, uidValidity, uid, op, flags})
	return f.result, f.err
}

// fakeLocal holds one message and records what was written back.
type fakeLocal struct {
	ref        store.MessageRef
	getErr     error
	setErr     error
	savedFlags []string
	saved      bool

	deleted   []uint32
	deleteErr error

	mailbox store.Mailbox // MailboxByID
	cleared []int64       // ClearMailbox calls

	labelCalls []string // UpsertMailbox, RenameMailbox, DeleteMailbox calls

	boxes     map[int64]store.Mailbox      // MailboxByID, besides mailbox
	copiesOf  []store.MessageRef           // what CopiesOf answers
	copiesBy  map[int64][]store.MessageRef // what CopiesOf answers by id, instead of copiesOf
	copied    []string                     // CopyMessage calls: from, mailbox, uid
	deletedIn []int64                      // the mailbox of each DeleteMessages call
	adopted   []string                     // AdoptUIDValidity calls: mailbox, uidvalidity

	refs     map[int64]store.MessageRef // GetMessageRef by id, instead of ref
	setFlags []string                   // SetFlags calls: mailbox, uid
}

func (f *fakeLocal) AdoptUIDValidity(_ context.Context, mailboxID int64, uidValidity uint32) error {
	f.adopted = append(f.adopted, fmt.Sprintf("%d %d", mailboxID, uidValidity))
	return nil
}

func (f *fakeLocal) CopiesOf(_ context.Context, id int64) ([]store.MessageRef, error) {
	if c, ok := f.copiesBy[id]; ok {
		return slices.Clone(c), nil
	}
	return slices.Clone(f.copiesOf), nil
}

func (f *fakeLocal) CopyMessage(_ context.Context, from, mailboxID int64, uid uint32, _ []string, _ bool) (bool, error) {
	f.copied = append(f.copied, fmt.Sprintf("%d %d %d", from, mailboxID, uid))
	return true, nil
}

func (f *fakeLocal) UpsertMailbox(_ context.Context, accountID int64, name string) (store.Mailbox, error) {
	f.labelCalls = append(f.labelCalls, fmt.Sprintf("upsert %d %s", accountID, name))
	return store.Mailbox{ID: 50, AccountID: accountID, Name: name}, nil
}

func (f *fakeLocal) SetMailboxRole(_ context.Context, accountID int64, name, role string) error {
	f.labelCalls = append(f.labelCalls, fmt.Sprintf("role %d %s %s", accountID, name, role))
	return nil
}

func (f *fakeLocal) RenameMailbox(_ context.Context, id int64, newName string, delim rune) error {
	f.labelCalls = append(f.labelCalls, fmt.Sprintf("rename %d %s %q", id, newName, delim))
	f.mailbox.Name = newName
	return nil
}

func (f *fakeLocal) DeleteMailbox(_ context.Context, id int64) error {
	f.labelCalls = append(f.labelCalls, fmt.Sprintf("delete %d", id))
	return nil
}

func (f *fakeLocal) MailboxByID(_ context.Context, id int64) (store.Mailbox, error) {
	if mb, ok := f.boxes[id]; ok {
		return mb, nil
	}
	if f.mailbox.ID != id {
		return store.Mailbox{}, store.ErrNotFound
	}
	return f.mailbox, nil
}

func (f *fakeLocal) ClearMailbox(_ context.Context, id int64) (int, error) {
	f.cleared = append(f.cleared, id)
	return 2, nil
}

func (f *fakeLocal) DeleteMessages(_ context.Context, mailboxID int64, uids []uint32) (int, error) {
	f.deletedIn = append(f.deletedIn, mailboxID)
	f.deleted = append(f.deleted, uids...)
	return len(uids), f.deleteErr
}

func (f *fakeLocal) GetMessageRef(_ context.Context, id int64) (store.MessageRef, error) {
	if f.refs != nil {
		ref, ok := f.refs[id]
		if !ok {
			return store.MessageRef{}, store.ErrNotFound
		}
		return ref, nil
	}
	return f.ref, f.getErr
}

func (f *fakeLocal) SetFlags(_ context.Context, mailboxID int64, uid uint32, flags []string) error {
	f.setFlags = append(f.setFlags, fmt.Sprintf("%d %d", mailboxID, uid))
	f.saved, f.savedFlags = true, flags
	return f.setErr
}

func newFakes() (*fakeRemote, *fakeLocal) {
	local := &fakeLocal{ref: store.MessageRef{ID: 3, AccountID: testAccount, MailboxID: 1, Mailbox: "INBOX", UID: 1118, UIDValidity: 7}}
	remote := &fakeRemote{mailboxes: []imap.MailboxInfo{
		{Name: "INBOX"},
		{Name: "Archive"},
		{Name: "[Gmail]", Attrs: []string{`\HasChildren`, `\Noselect`}},
		{Name: "[Gmail]/Trash", Attrs: []string{`\HasNoChildren`, `\Trash`}},
	}}
	return remote, local
}

func TestSetFlagAddsFlagOnServerThenLocally(t *testing.T) {
	remote, local := newFakes()
	remote.result = []string{`\Seen`}

	err := New(remote, local, testAccount).SetFlag(context.Background(), 3, FlagSeen, true)

	if err != nil {
		t.Fatal(err)
	}
	want := updateCall{"INBOX", 7, 1118, imap.AddFlags, []string{`\Seen`}}
	if len(remote.calls) != 1 || remote.calls[0].mailbox != want.mailbox || remote.calls[0].uidValidity != want.uidValidity ||
		remote.calls[0].uid != want.uid || remote.calls[0].op != want.op || !slices.Equal(remote.calls[0].flags, want.flags) {
		t.Errorf("server call = %+v, want %+v", remote.calls, want)
	}
	if !local.saved || !slices.Equal(local.savedFlags, []string{`\Seen`}) {
		t.Errorf("local flags = %v (saved %v), want [\\Seen]", local.savedFlags, local.saved)
	}
}

func TestSetFlagRemoves(t *testing.T) {
	remote, local := newFakes()
	remote.result = []string{}

	if err := New(remote, local, testAccount).SetFlag(context.Background(), 3, FlagStarred, false); err != nil {
		t.Fatal(err)
	}

	if remote.calls[0].op != imap.RemoveFlags {
		t.Errorf("op = %v, want RemoveFlags", remote.calls[0].op)
	}
}

func TestSetFlagStoresWhatTheServerReports(t *testing.T) {
	remote, local := newFakes()
	// The server returns more flags (and \Recent in odd order); we store them normalized.
	remote.result = []string{`\Seen`, `\Recent`, `$Forwarded`, `\Flagged`}

	if err := New(remote, local, testAccount).SetFlag(context.Background(), 3, FlagSeen, true); err != nil {
		t.Fatal(err)
	}

	if want := []string{`$Forwarded`, `\Flagged`, `\Seen`}; !slices.Equal(local.savedFlags, want) {
		t.Errorf("saved flags = %q, want %q", local.savedFlags, want)
	}
}

func TestSetFlagUnknownMessage(t *testing.T) {
	remote, local := newFakes()
	local.getErr = store.ErrNotFound

	err := New(remote, local, testAccount).SetFlag(context.Background(), 99, FlagSeen, true)

	if !errors.Is(err, store.ErrNotFound) {
		t.Errorf("error = %v, want store.ErrNotFound", err)
	}
	if len(remote.calls) != 0 {
		t.Errorf("the server was contacted for an unknown message: %+v", remote.calls)
	}
}

func TestSetFlagServerFailureLeavesLocalCopyUntouched(t *testing.T) {
	for _, serverErr := range []error{errBoom, imap.ErrUIDValidityChanged, imap.ErrMessageGone} {
		remote, local := newFakes()
		remote.err = serverErr

		err := New(remote, local, testAccount).SetFlag(context.Background(), 3, FlagSeen, true)

		if !errors.Is(err, serverErr) {
			t.Errorf("error = %v, want it to wrap %v", err, serverErr)
		}
		if local.saved {
			t.Errorf("local copy was changed although the server failed with %v", serverErr)
		}
	}
}

func TestSetFlagLocalFailureIsReported(t *testing.T) {
	remote, local := newFakes()
	remote.result = []string{`\Seen`}
	local.setErr = errBoom

	err := New(remote, local, testAccount).SetFlag(context.Background(), 3, FlagSeen, true)

	if !errors.Is(err, errBoom) {
		t.Errorf("error = %v, want it to wrap errBoom", err)
	}
}

func TestMoveMovesOnServerThenForgetsLocally(t *testing.T) {
	remote, local := newFakes()

	err := New(remote, local, testAccount).Move(context.Background(), 3, "Archive")

	if err != nil {
		t.Fatal(err)
	}
	if want := (moveCall{"INBOX", 7, 1118, "Archive"}); len(remote.moves) != 1 || remote.moves[0] != want {
		t.Errorf("server moves = %+v, want %+v", remote.moves, want)
	}
	if !slices.Equal(local.deleted, []uint32{1118}) {
		t.Errorf("locally deleted uids = %v, want [1118]", local.deleted)
	}
}

func TestMoveToTheSameMailboxIsRejected(t *testing.T) {
	// INBOX is case-insensitive in IMAP, so "inbox" is the same mailbox.
	for _, dest := range []string{"INBOX", "inbox"} {
		remote, local := newFakes()

		err := New(remote, local, testAccount).Move(context.Background(), 3, dest)

		if !errors.Is(err, ErrAlreadyThere) {
			t.Errorf("Move to %q: error = %v, want ErrAlreadyThere", dest, err)
		}
		if len(remote.moves) != 0 || len(local.deleted) != 0 {
			t.Errorf("something was changed: moves %v, deleted %v", remote.moves, local.deleted)
		}
	}
}

func TestMoveToAMailboxThatCannotHoldMessages(t *testing.T) {
	for _, dest := range []string{"Arhiva", "archive", "[Gmail]"} {
		remote, local := newFakes()

		err := New(remote, local, testAccount).Move(context.Background(), 3, dest)

		if !errors.Is(err, ErrNoSuchMailbox) {
			t.Errorf("Move to %q: error = %v, want ErrNoSuchMailbox", dest, err)
		}
		if len(remote.moves) != 0 {
			t.Errorf("Move to %q still asked the server to move: %+v", dest, remote.moves)
		}
	}
}

func TestMoveListFailure(t *testing.T) {
	remote, local := newFakes()
	remote.listErr = errBoom

	err := New(remote, local, testAccount).Move(context.Background(), 3, "Archive")

	if !errors.Is(err, errBoom) || len(remote.moves) != 0 {
		t.Errorf("error = %v, moves = %v, want errBoom and no move", err, remote.moves)
	}
}

func TestMoveServerFailureLeavesLocalCopyUntouched(t *testing.T) {
	for _, serverErr := range []error{errBoom, imap.ErrUIDValidityChanged, imap.ErrMessageGone} {
		remote, local := newFakes()
		remote.moveErr = serverErr

		err := New(remote, local, testAccount).Move(context.Background(), 3, "Archive")

		if !errors.Is(err, serverErr) {
			t.Errorf("error = %v, want it to wrap %v", err, serverErr)
		}
		if len(local.deleted) != 0 {
			t.Errorf("local copy was deleted although the server failed with %v", serverErr)
		}
	}
}

func TestMoveUnknownMessage(t *testing.T) {
	remote, local := newFakes()
	local.getErr = store.ErrNotFound

	err := New(remote, local, testAccount).Move(context.Background(), 99, "Archive")

	if !errors.Is(err, store.ErrNotFound) || len(remote.moves) != 0 {
		t.Errorf("error = %v, moves = %v, want ErrNotFound and no server call", err, remote.moves)
	}
}

func TestMoveLocalFailureIsReported(t *testing.T) {
	remote, local := newFakes()
	local.deleteErr = errBoom

	err := New(remote, local, testAccount).Move(context.Background(), 3, "Archive")

	if !errors.Is(err, errBoom) {
		t.Errorf("error = %v, want it to wrap errBoom", err)
	}
}

func TestDeleteMovesToTheTrashMailbox(t *testing.T) {
	remote, local := newFakes()
	remote.mailboxes = []imap.MailboxInfo{
		{Name: "INBOX"},
		{Name: "[Gmail]/Spam", Attrs: []string{`\Junk`}},
		{Name: "[Gmail]/Trash", Attrs: []string{`\HasNoChildren`, `\Trash`}},
	}

	trash, err := New(remote, local, testAccount).Delete(context.Background(), 3)

	if err != nil {
		t.Fatal(err)
	}
	if trash != "[Gmail]/Trash" {
		t.Errorf("trash = %q, want [Gmail]/Trash", trash)
	}
	if len(remote.moves) != 1 || remote.moves[0].dest != "[Gmail]/Trash" {
		t.Errorf("server moves = %+v, want one move to [Gmail]/Trash", remote.moves)
	}
}

func TestDeleteWithoutTrashMailbox(t *testing.T) {
	remote, local := newFakes()
	remote.mailboxes = []imap.MailboxInfo{{Name: "INBOX"}, {Name: "Archive"}}

	_, err := New(remote, local, testAccount).Delete(context.Background(), 3)

	if !errors.Is(err, ErrNoTrash) {
		t.Fatalf("error = %v, want ErrNoTrash", err)
	}
	if len(remote.moves) != 0 {
		t.Errorf("a message was moved although no Trash mailbox exists: %+v", remote.moves)
	}
}

func TestDeleteListFailure(t *testing.T) {
	remote, local := newFakes()
	remote.listErr = errBoom

	_, err := New(remote, local, testAccount).Delete(context.Background(), 3)

	if !errors.Is(err, errBoom) || len(remote.moves) != 0 {
		t.Errorf("error = %v, moves = %v, want errBoom and no move", err, remote.moves)
	}
}

func TestDeleteFromTheTrash(t *testing.T) {
	remote, local := newFakes()
	local.ref.Mailbox = "[Gmail]/Trash"

	_, err := New(remote, local, testAccount).Delete(context.Background(), 3)

	if !errors.Is(err, ErrAlreadyThere) || len(remote.moves) != 0 {
		t.Errorf("error = %v, moves = %v, want ErrAlreadyThere and no move", err, remote.moves)
	}
}

func TestDeleteUnknownMessage(t *testing.T) {
	remote, local := newFakes()
	local.getErr = store.ErrNotFound

	_, err := New(remote, local, testAccount).Delete(context.Background(), 99)

	if !errors.Is(err, store.ErrNotFound) || len(remote.moves) != 0 {
		t.Errorf("error = %v, moves = %v, want ErrNotFound and no server call", err, remote.moves)
	}
}

func TestMailboxes(t *testing.T) {
	remote, local := newFakes()

	boxes, err := New(remote, local, testAccount).Mailboxes(context.Background())

	if err != nil || len(boxes) != len(remote.mailboxes) {
		t.Errorf("Mailboxes = %v, %v, want the server's list", boxes, err)
	}
}

func TestReadPartAsksTheServerWhereTheMessageIs(t *testing.T) {
	remote, local := newFakes()
	var got []byte
	err := New(remote, local, testAccount).ReadPart(context.Background(), 3, "2", func(r io.Reader) error {
		var err error
		got, err = io.ReadAll(r)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(remote.reads, []string{"INBOX 7 1118 2"}) || string(got) != "content of 2" {
		t.Errorf("server reads %v, content %q", remote.reads, got)
	}

	remote.readErr = imap.ErrMessageGone
	err = New(remote, local, testAccount).ReadPart(context.Background(), 3, "2", func(io.Reader) error { return nil })
	if !errors.Is(err, imap.ErrMessageGone) {
		t.Errorf("error = %v, want ErrMessageGone", err)
	}
}

func TestRefusesAMessageOfAnotherAccount(t *testing.T) {
	remote, local := newFakes()
	local.ref.AccountID = testAccount + 1

	err := New(remote, local, testAccount).SetFlag(context.Background(), 3, FlagSeen, true)
	if !errors.Is(err, store.ErrNotFound) || !strings.Contains(err.Error(), "another account") {
		t.Errorf("err = %v, want not found, for another account", err)
	}
	if len(remote.calls) != 0 {
		t.Errorf("the server was asked %v, want nothing", remote.calls)
	}
}

func TestDeleteForever(t *testing.T) {
	remote, local := newFakes()
	ctx := context.Background()

	// In INBOX: refused, nothing happens anywhere.
	err := New(remote, local, testAccount).DeleteForever(ctx, 3)
	if !errors.Is(err, ErrNotTrash) || len(remote.forever) != 0 || len(local.deleted) != 0 {
		t.Fatalf("in INBOX: err %v, server %v, local %v; want ErrNotTrash and nothing done", err, remote.forever, local.deleted)
	}

	for _, role := range []string{"trash", "junk"} {
		remote, local := newFakes()
		local.ref.Role, local.ref.Mailbox = role, "Bin"
		if err := New(remote, local, testAccount).DeleteForever(ctx, 3); err != nil {
			t.Fatalf("in %s: %v", role, err)
		}
		if !slices.Equal(remote.forever, []string{"Bin 7 1118"}) || !slices.Equal(local.deleted, []uint32{1118}) {
			t.Errorf("in %s: server %v, local %v", role, remote.forever, local.deleted)
		}
	}

	// The server refuses: nothing is deleted here.
	remote, local = newFakes()
	local.ref.Role = "trash"
	remote.purgeErr = imap.ErrMessageGone
	if err := New(remote, local, testAccount).DeleteForever(ctx, 3); !errors.Is(err, imap.ErrMessageGone) || len(local.deleted) != 0 {
		t.Errorf("server error: err %v, local %v", err, local.deleted)
	}
}

func TestEmpty(t *testing.T) {
	ctx := context.Background()
	tests := []struct {
		name    string
		mailbox store.Mailbox
		want    error
	}{
		{"trash", store.Mailbox{ID: 9, AccountID: testAccount, Name: "[Gmail]/Trash", Role: "trash"}, nil},
		{"spam", store.Mailbox{ID: 9, AccountID: testAccount, Name: "Junk", Role: "junk"}, nil},
		{"inbox", store.Mailbox{ID: 9, AccountID: testAccount, Name: "INBOX", Role: "inbox"}, ErrNotTrash},
		{"another account", store.Mailbox{ID: 9, AccountID: testAccount + 1, Name: "Trash", Role: "trash"}, store.ErrNotFound},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			remote, local := newFakes()
			local.mailbox = tt.mailbox
			remote.emptyN = 5
			n, err := New(remote, local, testAccount).Empty(ctx, 9)
			if !errors.Is(err, tt.want) {
				t.Fatalf("err = %v, want %v", err, tt.want)
			}
			if tt.want != nil {
				if len(remote.emptied) != 0 || len(local.cleared) != 0 {
					t.Errorf("refused, but server %v, local %v", remote.emptied, local.cleared)
				}
				return
			}
			if n != 5 || !slices.Equal(remote.emptied, []string{tt.mailbox.Name}) || !slices.Equal(local.cleared, []int64{9}) {
				t.Errorf("n %d, server %v, local %v", n, remote.emptied, local.cleared)
			}
		})
	}
}

// gmailBoxes are the mailboxes of a Gmail account, as far as archiving goes.
var gmailBoxes = []imap.MailboxInfo{
	{Name: "INBOX"},
	{Name: "[Gmail]", Attrs: []string{`\Noselect`}},
	{Name: "[Gmail]/All Mail", Attrs: []string{`\All`}},
	{Name: "[Gmail]/Starred", Attrs: []string{`\Flagged`}},
	{Name: "[Gmail]/Trash", Attrs: []string{`\Trash`}},
}

func TestArchiveOnGmailMovesToAllMail(t *testing.T) {
	remote, local := newFakes()
	remote.mailboxes = gmailBoxes
	local.ref.Role = "inbox"

	dest, err := New(remote, local, testAccount).Archive(context.Background(), 3)

	if err != nil || dest != "[Gmail]/All Mail" {
		t.Fatalf("Archive = %q, %v; want [Gmail]/All Mail", dest, err)
	}
	if want := []moveCall{{"INBOX", 7, 1118, "[Gmail]/All Mail"}}; !slices.Equal(remote.moves, want) {
		t.Errorf("server moves = %+v, want %+v", remote.moves, want)
	}
	if !slices.Equal(local.deleted, []uint32{1118}) {
		t.Errorf("forgot %v here, want 1118", local.deleted)
	}
}

func TestArchivePrefersTheArchiveMailbox(t *testing.T) {
	remote, local := newFakes()
	remote.mailboxes = []imap.MailboxInfo{
		{Name: "INBOX"},
		{Name: "All", Attrs: []string{`\All`}},
		{Name: "Old mail", Attrs: []string{`\Archive`}},
	}
	local.ref.Role = "inbox"

	if dest, err := New(remote, local, testAccount).Archive(context.Background(), 3); err != nil || dest != "Old mail" {
		t.Errorf("Archive = %q, %v; want Old mail", dest, err)
	}
}

// Archiving a message shown in Starred moves its copy in the inbox: moving
// the one in Starred would only take its star away.
func TestArchiveMovesTheCopyInTheInbox(t *testing.T) {
	remote, local := newFakes()
	remote.mailboxes = gmailBoxes
	local.ref = store.MessageRef{ID: 3, AccountID: testAccount, MailboxID: 4, Role: "flagged", Mailbox: "[Gmail]/Starred", UID: 20, UIDValidity: 9}
	local.copiesOf = []store.MessageRef{
		local.ref,
		{ID: 8, AccountID: testAccount, MailboxID: 1, Role: "inbox", Mailbox: "INBOX", UID: 50, UIDValidity: 7},
	}

	if _, err := New(remote, local, testAccount).Archive(context.Background(), 3); err != nil {
		t.Fatal(err)
	}
	if want := []moveCall{{"INBOX", 7, 50, "[Gmail]/All Mail"}}; !slices.Equal(remote.moves, want) {
		t.Errorf("server moves = %+v, want %+v", remote.moves, want)
	}
	if !slices.Equal(local.deletedIn, []int64{1}) || !slices.Equal(local.deleted, []uint32{50}) {
		t.Errorf("forgot %v in %v, want 50 in the inbox", local.deleted, local.deletedIn)
	}
}

func TestArchiveRefuses(t *testing.T) {
	// Not in the inbox: archived already.
	remote, local := newFakes()
	remote.mailboxes = gmailBoxes
	local.ref.Role = "all"
	local.copiesOf = []store.MessageRef{local.ref}
	if _, err := New(remote, local, testAccount).Archive(context.Background(), 3); !errors.Is(err, ErrNotInInbox) {
		t.Errorf("archived already: %v, want ErrNotInInbox", err)
	}

	if len(remote.moves) != 0 {
		t.Errorf("server moves = %+v, want none", remote.moves)
	}
}

// A server that marks no mailbox for it archives to one named Archive,
// made if it has none.
func TestArchiveWithoutSpecialUse(t *testing.T) {
	remote, local := newFakes()
	remote.mailboxes = []imap.MailboxInfo{{Name: "INBOX"}, {Name: "Trash", Attrs: []string{`\Trash`}}}
	local.ref.Role = "inbox"
	if dest, err := New(remote, local, testAccount).Archive(context.Background(), 3); err != nil || dest != "Archive" {
		t.Errorf("Archive = %q, %v; want Archive", dest, err)
	}
	if want := []string{"create Archive"}; !slices.Equal(remote.labelCalls, want) {
		t.Errorf("server calls = %q, want %q", remote.labelCalls, want)
	}
	if want := []string{"upsert 4 Archive", "role 4 Archive archive"}; !slices.Equal(local.labelCalls, want) {
		t.Errorf("here = %q, want %q", local.labelCalls, want)
	}
	if want := []moveCall{{"INBOX", 7, 1118, "Archive"}}; !slices.Equal(remote.moves, want) {
		t.Errorf("server moves = %+v, want %+v", remote.moves, want)
	}

	// Making it fails: nothing moves.
	remote, local = newFakes()
	remote.mailboxes = remote.mailboxes[:1]
	remote.labelErr = errBoom
	local.ref.Role = "inbox"
	if _, err := New(remote, local, testAccount).Archive(context.Background(), 3); !errors.Is(err, errBoom) || len(remote.moves) != 0 {
		t.Errorf("err %v, moves %+v; want boom and no move", err, remote.moves)
	}
}

func TestSaveSent(t *testing.T) {
	when := time.Date(2026, 12, 20, 18, 0, 0, 0, time.UTC)
	tests := []struct {
		name       string
		boxes      []imap.MailboxInfo
		wantDest   string
		wantCreate []string
	}{
		{"the server marks it", []imap.MailboxInfo{{Name: "INBOX"}, {Name: "Gesendet", Attrs: []string{`\Sent`}}}, "Gesendet", nil},
		{"none: Sent is made", []imap.MailboxInfo{{Name: "INBOX"}, {Name: "Archive"}}, "Sent", []string{"create Sent"}},
		{"none, all under INBOX", []imap.MailboxInfo{{Name: "INBOX", Delim: '.'}, {Name: "INBOX.Trash", Delim: '.'}}, "INBOX.Sent", []string{"create INBOX.Sent"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			remote, local := newFakes()
			remote.mailboxes = tt.boxes
			dest, err := New(remote, local, testAccount).SaveSent(context.Background(), []byte("Subject: Hi\r\n\r\nHello\r\n"), when)
			if err != nil || dest != tt.wantDest {
				t.Fatalf("SaveSent = %q, %v; want %q", dest, err, tt.wantDest)
			}
			if !slices.Equal(remote.labelCalls, tt.wantCreate) {
				t.Errorf("mailboxes made: %v, want %v", remote.labelCalls, tt.wantCreate)
			}
			if want := []string{tt.wantDest + " [\\Seen] Subject: Hi\r\n\r\nHello\r\n"}; !slices.Equal(remote.appended, want) {
				t.Errorf("appended %q, want %q", remote.appended, want)
			}
		})
	}
}

func TestSaveSentFails(t *testing.T) {
	remote, local := newFakes()
	remote.mailboxes = []imap.MailboxInfo{{Name: "Sent", Attrs: []string{`\Sent`}}}
	remote.appendErr = errors.New("NO over quota")
	if _, err := New(remote, local, testAccount).SaveSent(context.Background(), []byte("x"), time.Now()); err == nil {
		t.Error("SaveSent: no error, want the server's")
	}
	remote.mailboxes, remote.labelErr = nil, errors.New("NO cannot create")
	if _, err := New(remote, local, testAccount).SaveSent(context.Background(), []byte("x"), time.Now()); err == nil || len(remote.appended) != 1 {
		t.Errorf("SaveSent without a mailbox it can make: err = %v, appended %d; want an error and no second copy", err, len(remote.appended))
	}
}
