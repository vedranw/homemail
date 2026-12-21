package actions

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/vedranw/homemail/internal/imap"
	"github.com/vedranw/homemail/internal/store"
)

// gmailLabels is how Gmail lists the mailboxes of an account with two
// labels, one below the other.
func gmailLabels() []imap.MailboxInfo {
	return []imap.MailboxInfo{
		{Name: "INBOX", Delim: '/'},
		{Name: "Work", Delim: '/', Attrs: []string{`\HasChildren`}},
		{Name: "Work/Old", Delim: '/'},
		{Name: "[Gmail]", Delim: '/', Attrs: []string{`\HasChildren`, `\Noselect`}},
		{Name: "[Gmail]/Spam", Delim: '/', Attrs: []string{`\Junk`}},
	}
}

func TestCreateLabel(t *testing.T) {
	remote, local := newFakes()
	remote.mailboxes = gmailLabels()

	mb, err := New(remote, local, testAccount).CreateLabel(context.Background(), "  Travel/2027 ")
	if err != nil {
		t.Fatal(err)
	}
	if mb.Name != "Travel/2027" || mb.ID != 50 {
		t.Errorf("label = %+v, want the stored Travel/2027", mb)
	}
	if want := []string{"create Travel/2027"}; !slices.Equal(remote.labelCalls, want) {
		t.Errorf("server calls = %q, want %q", remote.labelCalls, want)
	}
	if want := []string{"upsert 4 Travel/2027"}; !slices.Equal(local.labelCalls, want) {
		t.Errorf("local calls = %q, want %q", local.labelCalls, want)
	}
}

func TestCreateLabelRefuses(t *testing.T) {
	for _, tc := range []struct {
		name string
		want error
	}{
		{"", ErrInvalidLabel},
		{"   ", ErrInvalidLabel},
		{"inbox", ErrInvalidLabel},
		{"INBOX/Sub", ErrInvalidLabel},
		{"[Gmail]/Mine", ErrInvalidLabel},
		{"Work//Old", ErrInvalidLabel},
		{"/Work", ErrInvalidLabel},
		{"Work/", ErrInvalidLabel},
		{"Tab\there", ErrInvalidLabel},
		{strings.Repeat("x", maxLabelLength+1), ErrInvalidLabel},
		{"work", ErrLabelExists}, // Gmail does not tell letter case apart
		{"Work/Old", ErrLabelExists},
	} {
		remote, local := newFakes()
		remote.mailboxes = gmailLabels()
		_, err := New(remote, local, testAccount).CreateLabel(context.Background(), tc.name)
		if !errors.Is(err, tc.want) {
			t.Errorf("CreateLabel(%q) = %v, want %v", tc.name, err, tc.want)
		}
		if len(remote.labelCalls) > 0 || len(local.labelCalls) > 0 {
			t.Errorf("CreateLabel(%q) made it anyway: %q %q", tc.name, remote.labelCalls, local.labelCalls)
		}
	}
}

func TestCreateLabelServerRefuses(t *testing.T) {
	remote, local := newFakes()
	remote.mailboxes = gmailLabels()
	remote.labelErr = errBoom

	if _, err := New(remote, local, testAccount).CreateLabel(context.Background(), "Travel"); !errors.Is(err, errBoom) {
		t.Errorf("err = %v, want the server's", err)
	}
	if len(local.labelCalls) > 0 {
		t.Errorf("stored locally although the server refused: %q", local.labelCalls)
	}
}

// labelFakes is an account with the labels of gmailLabels, mailbox 9
// being the local copy of "Work".
func labelFakes() (*fakeRemote, *fakeLocal) {
	remote, local := newFakes()
	remote.mailboxes = gmailLabels()
	local.mailbox = store.Mailbox{ID: 9, AccountID: testAccount, Name: "Work"}
	return remote, local
}

func TestRenameLabel(t *testing.T) {
	remote, local := labelFakes()

	mb, err := New(remote, local, testAccount).RenameLabel(context.Background(), 9, "Jobs")
	if err != nil {
		t.Fatal(err)
	}
	if mb.Name != "Jobs" {
		t.Errorf("label = %+v, want it renamed", mb)
	}
	if want := []string{"rename Work -> Jobs"}; !slices.Equal(remote.labelCalls, want) {
		t.Errorf("server calls = %q, want %q", remote.labelCalls, want)
	}
	// The delimiter goes along, so the labels below follow.
	if want := []string{`rename 9 Jobs '/'`}; !slices.Equal(local.labelCalls, want) {
		t.Errorf("local calls = %q, want %q", local.labelCalls, want)
	}
}

func TestRenameLabelOnlyInLetterCase(t *testing.T) {
	remote, local := labelFakes()
	if _, err := New(remote, local, testAccount).RenameLabel(context.Background(), 9, "WORK"); err != nil {
		t.Fatalf("err = %v, want Work renamed to WORK", err)
	}
	if want := []string{"rename Work -> WORK"}; !slices.Equal(remote.labelCalls, want) {
		t.Errorf("server calls = %q, want %q", remote.labelCalls, want)
	}
}

func TestRenameLabelToTheSameNameDoesNothing(t *testing.T) {
	remote, local := labelFakes()
	mb, err := New(remote, local, testAccount).RenameLabel(context.Background(), 9, " Work ")
	if err != nil || mb.Name != "Work" {
		t.Fatalf("RenameLabel = %+v, %v; want Work unchanged", mb, err)
	}
	if len(remote.labelCalls) > 0 || len(local.labelCalls) > 0 {
		t.Errorf("renamed anyway: %q %q", remote.labelCalls, local.labelCalls)
	}
}

func TestRenameLabelRefuses(t *testing.T) {
	for _, tc := range []struct {
		about   string
		mailbox store.Mailbox
		newName string
		want    error
	}{
		{"the server's own name", store.Mailbox{ID: 9, AccountID: testAccount, Name: "Work"}, "inbox", ErrInvalidLabel},
		{"another label's name", store.Mailbox{ID: 9, AccountID: testAccount, Name: "Work/Old"}, "work", ErrLabelExists},
		{"below itself", store.Mailbox{ID: 9, AccountID: testAccount, Name: "Work"}, "Work/Old/Work", ErrInvalidLabel},
		{"a role", store.Mailbox{ID: 9, AccountID: testAccount, Name: "[Gmail]/Spam", Role: "junk"}, "Junk", ErrNotLabel},
		{"another account's", store.Mailbox{ID: 9, AccountID: testAccount + 1, Name: "Work"}, "Jobs", store.ErrNotFound},
		{"gone from the server", store.Mailbox{ID: 9, AccountID: testAccount, Name: "Gone"}, "Jobs", ErrNoSuchMailbox},
		{"unknown", store.Mailbox{ID: 8}, "Jobs", store.ErrNotFound},
	} {
		remote, local := labelFakes()
		local.mailbox = tc.mailbox
		_, err := New(remote, local, testAccount).RenameLabel(context.Background(), 9, tc.newName)
		if !errors.Is(err, tc.want) {
			t.Errorf("%s: err = %v, want %v", tc.about, err, tc.want)
		}
		if len(remote.labelCalls) > 0 || len(local.labelCalls) > 0 {
			t.Errorf("%s: renamed anyway: %q %q", tc.about, remote.labelCalls, local.labelCalls)
		}
	}
}

func TestDeleteLabel(t *testing.T) {
	remote, local := labelFakes()
	local.mailbox.Name = "Work/Old"

	if err := New(remote, local, testAccount).DeleteLabel(context.Background(), 9); err != nil {
		t.Fatal(err)
	}
	if want := []string{"delete Work/Old"}; !slices.Equal(remote.labelCalls, want) {
		t.Errorf("server calls = %q, want %q", remote.labelCalls, want)
	}
	if want := []string{"delete 9"}; !slices.Equal(local.labelCalls, want) {
		t.Errorf("local calls = %q, want %q", local.labelCalls, want)
	}
}

func TestDeleteLabelGoneFromTheServerIsForgotten(t *testing.T) {
	remote, local := labelFakes()
	local.mailbox.Name = "Deleted on the web"

	if err := New(remote, local, testAccount).DeleteLabel(context.Background(), 9); err != nil {
		t.Fatal(err)
	}
	if len(remote.labelCalls) > 0 {
		t.Errorf("asked the server to delete what it has not: %q", remote.labelCalls)
	}
	if want := []string{"delete 9"}; !slices.Equal(local.labelCalls, want) {
		t.Errorf("local calls = %q, want %q", local.labelCalls, want)
	}
}

func TestDeleteLabelRefuses(t *testing.T) {
	for _, tc := range []struct {
		about   string
		mailbox store.Mailbox
		want    error
	}{
		{"with labels below", store.Mailbox{ID: 9, AccountID: testAccount, Name: "Work"}, ErrHasSublabels},
		{"a role", store.Mailbox{ID: 9, AccountID: testAccount, Name: "INBOX", Role: "inbox"}, ErrNotLabel},
		{"another account's", store.Mailbox{ID: 9, AccountID: testAccount + 1, Name: "Work/Old"}, store.ErrNotFound},
	} {
		remote, local := labelFakes()
		local.mailbox = tc.mailbox
		err := New(remote, local, testAccount).DeleteLabel(context.Background(), 9)
		if !errors.Is(err, tc.want) {
			t.Errorf("%s: err = %v, want %v", tc.about, err, tc.want)
		}
		if len(remote.labelCalls) > 0 || len(local.labelCalls) > 0 {
			t.Errorf("%s: deleted anyway: %q %q", tc.about, remote.labelCalls, local.labelCalls)
		}
	}
}

// taggedFakes holds message 3 in INBOX with a copy in the label Work; the
// account also has the label Travel and Spam. With gmail, the server keeps
// every message in All Mail, as Gmail does.
func taggedFakes(gmail bool) (*fakeRemote, *fakeLocal) {
	remote, local := newFakes()
	remote.mailboxes = []imap.MailboxInfo{
		{Name: "INBOX", Delim: '/'},
		{Name: "Work", Delim: '/'},
		{Name: "Travel", Delim: '/'},
		{Name: "Spam", Delim: '/', Attrs: []string{`\Junk`}},
	}
	if gmail {
		remote.mailboxes = append(remote.mailboxes, imap.MailboxInfo{Name: "[Gmail]/All Mail", Delim: '/', Attrs: []string{`\All`}})
	}
	local.boxes = map[int64]store.Mailbox{
		20: {ID: 20, AccountID: testAccount, Name: "Work", UIDValidity: 30},
		21: {ID: 21, AccountID: testAccount, Name: "Travel", UIDValidity: 31},
		22: {ID: 22, AccountID: testAccount, Name: "Spam", Role: "junk"},
		23: {ID: 23, AccountID: testAccount + 1, Name: "Theirs"},
	}
	local.ref.Role = "inbox"
	local.copiesOf = []store.MessageRef{
		local.ref,
		{ID: 8, AccountID: testAccount, MailboxID: 20, Mailbox: "Work", UID: 40, UIDValidity: 30},
	}
	remote.copyValidity, remote.copyUID = 31, 55
	return remote, local
}

func TestChangeLabelsAdds(t *testing.T) {
	remote, local := taggedFakes(true)

	change, err := New(remote, local, testAccount).ChangeLabels(context.Background(), 3, []int64{21, 20}, nil)
	if err != nil {
		t.Fatal(err)
	}
	// Work it has already: only Travel is copied to.
	if want := []moveCall{{"INBOX", 7, 1118, "Travel"}}; !slices.Equal(remote.copies, want) {
		t.Errorf("copies on the server = %v, want %v", remote.copies, want)
	}
	if want := []string{"3 21 55"}; !slices.Equal(local.copied, want) {
		t.Errorf("stored copies = %q, want %q", local.copied, want)
	}
	if len(local.adopted) != 0 {
		t.Errorf("adopted %q; Travel has its UIDVALIDITY already", local.adopted)
	}
	if !slices.Equal(change.Labels, []int64{20, 21}) || change.Gone {
		t.Errorf("change = %+v, want labels [20 21]", change)
	}
}

func TestChangeLabelsInALabelNeverSynced(t *testing.T) {
	remote, local := taggedFakes(true)
	travel := local.boxes[21]
	travel.UIDValidity = 0 // made a moment ago
	local.boxes[21] = travel

	if _, err := New(remote, local, testAccount).ChangeLabels(context.Background(), 3, []int64{21}, nil); err != nil {
		t.Fatal(err)
	}
	// The copy is stored, with the UIDVALIDITY the server said, so that
	// the label can be taken away again before the first sync.
	if !slices.Equal(local.adopted, []string{"21 31"}) || !slices.Equal(local.copied, []string{"3 21 55"}) {
		t.Errorf("adopted %q, stored %q; want Travel's 31 adopted and the copy stored", local.adopted, local.copied)
	}
}

func TestChangeLabelsLeavesTheCopyToTheSync(t *testing.T) {
	for _, tc := range []struct {
		name          string
		validity, uid uint32
	}{
		{"no UIDPLUS", 0, 0},
		{"renumbered label", 99, 55}, // the stored UIDs of Travel are stale
	} {
		t.Run(tc.name, func(t *testing.T) {
			remote, local := taggedFakes(true)
			remote.copyValidity, remote.copyUID = tc.validity, tc.uid

			change, err := New(remote, local, testAccount).ChangeLabels(context.Background(), 3, []int64{21}, nil)
			if err != nil {
				t.Fatal(err)
			}
			if len(remote.copies) != 1 || len(local.copied) != 0 {
				t.Errorf("copies: %v on the server, %q stored; want one there, none here", remote.copies, local.copied)
			}
			if !slices.Equal(change.Labels, []int64{20, 21}) {
				t.Errorf("labels = %v, want Travel among them, as the server has it", change.Labels)
			}
		})
	}
}

func TestChangeLabelsRemoves(t *testing.T) {
	remote, local := taggedFakes(true)

	change, err := New(remote, local, testAccount).ChangeLabels(context.Background(), 3, nil, []int64{20, 21})
	if err != nil {
		t.Fatal(err)
	}
	// Travel it does not have: nothing to do there.
	if want := []string{"Work 30 40"}; !slices.Equal(remote.forever, want) {
		t.Errorf("deleted on the server = %q, want %q", remote.forever, want)
	}
	if !slices.Equal(local.deletedIn, []int64{20}) || !slices.Equal(local.deleted, []uint32{40}) {
		t.Errorf("deleted here: uids %v in %v, want 40 in Work", local.deleted, local.deletedIn)
	}
	if len(change.Labels) != 0 || change.Gone {
		t.Errorf("change = %+v, want no labels, the message still there", change)
	}
}

func TestChangeLabelsOfTheMessageOpenInTheLabel(t *testing.T) {
	remote, local := taggedFakes(true)
	local.ref = local.copiesOf[1] // opened in Work

	change, err := New(remote, local, testAccount).ChangeLabels(context.Background(), 8, nil, []int64{20})
	if err != nil {
		t.Fatal(err)
	}
	if !change.Gone {
		t.Error("Gone = false; the message was asked for in Work, which it left")
	}
}

func TestChangeLabelsGoneFromTheServerAlready(t *testing.T) {
	remote, local := taggedFakes(true)
	remote.purgeErr = imap.ErrMessageGone

	if _, err := New(remote, local, testAccount).ChangeLabels(context.Background(), 3, nil, []int64{20}); err != nil {
		t.Fatalf("err = %v, want none: gone is as good as taken away", err)
	}
	if !slices.Equal(local.deletedIn, []int64{20}) {
		t.Errorf("deleted here in %v, want Work", local.deletedIn)
	}
}

func TestChangeLabelsKeepsTheLastCopy(t *testing.T) {
	// Not Gmail, and the message only in Work: taking the label away would
	// delete it.
	remote, local := taggedFakes(false)
	local.ref = local.copiesOf[1]
	local.copiesOf = local.copiesOf[1:]

	_, err := New(remote, local, testAccount).ChangeLabels(context.Background(), 8, nil, []int64{20})
	if !errors.Is(err, ErrLastCopy) {
		t.Fatalf("err = %v, want ErrLastCopy", err)
	}
	if len(remote.forever) != 0 || len(local.deleted) != 0 {
		t.Errorf("deleted %q on the server, %v here; want nothing", remote.forever, local.deleted)
	}

	// With a copy made in Travel first, Work may go: a move between labels.
	change, err := New(remote, local, testAccount).ChangeLabels(context.Background(), 8, []int64{21}, []int64{20})
	if err != nil {
		t.Fatal(err)
	}
	if len(remote.copies) != 1 || !slices.Equal(remote.forever, []string{"Work 30 40"}) {
		t.Errorf("server: copies %v, deleted %q; want a copy to Travel, then Work's deleted", remote.copies, remote.forever)
	}
	if !slices.Equal(change.Labels, []int64{21}) || !change.Gone {
		t.Errorf("change = %+v, want only Travel, the message gone from Work", change)
	}
}

// A copy in Trash or Spam is not one to live on in: they are emptied, and
// the message would go with them.
func TestChangeLabelsDoesNotCountTrashAndSpam(t *testing.T) {
	work := store.MessageRef{ID: 8, AccountID: testAccount, MailboxID: 20, Mailbox: "Work", UID: 40, UIDValidity: 30}
	travel := store.MessageRef{ID: 10, AccountID: testAccount, MailboxID: 21, Mailbox: "Travel", UID: 41, UIDValidity: 31}
	trash := store.MessageRef{ID: 9, AccountID: testAccount, MailboxID: 24, Mailbox: "Trash", Role: "trash", UID: 5, UIDValidity: 33}
	spam := store.MessageRef{ID: 9, AccountID: testAccount, MailboxID: 22, Mailbox: "Spam", Role: "junk", UID: 5, UIDValidity: 34}
	for _, tc := range []struct {
		name    string
		gmail   bool
		open    store.MessageRef
		copies  []store.MessageRef
		remove  []int64
		want    error
		deleted []string // on the server
	}{
		{name: "in Trash", open: work, copies: []store.MessageRef{work, trash}, remove: []int64{20}, want: ErrLastCopy},
		{name: "in Spam", open: work, copies: []store.MessageRef{work, spam}, remove: []int64{20}, want: ErrLastCopy},
		{name: "opened in Trash", open: trash, copies: []store.MessageRef{work, trash}, remove: []int64{20}, want: ErrLastCopy},
		{name: "in Trash and another label", open: work, copies: []store.MessageRef{work, trash, travel}, remove: []int64{20}, deleted: []string{"Work 30 40"}},
		{name: "both labels at once", open: work, copies: []store.MessageRef{work, trash, travel}, remove: []int64{20, 21}, want: ErrLastCopy, deleted: []string{"Work 30 40"}},
		{name: "Gmail", gmail: true, open: work, copies: []store.MessageRef{work, trash}, remove: []int64{20}, deleted: []string{"Work 30 40"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			remote, local := taggedFakes(tc.gmail)
			local.ref, local.copiesOf = tc.open, tc.copies

			_, err := New(remote, local, testAccount).ChangeLabels(context.Background(), tc.open.ID, nil, tc.remove)
			if !errors.Is(err, tc.want) {
				t.Errorf("err = %v, want %v", err, tc.want)
			}
			if !slices.Equal(remote.forever, tc.deleted) {
				t.Errorf("deleted on the server = %q, want %q", remote.forever, tc.deleted)
			}
		})
	}
}

func TestChangeLabelsRefuses(t *testing.T) {
	for _, tc := range []struct {
		name        string
		add, remove []int64
		notOnServer bool
		want        error
	}{
		{name: "Spam is no label", add: []int64{22}, want: ErrNotLabel},
		{name: "unknown mailbox", add: []int64{99}, want: ErrNoSuchMailbox},
		{name: "another account's", remove: []int64{23}, want: ErrNoSuchMailbox},
		{name: "gone from the server", add: []int64{21}, notOnServer: true, want: ErrNoSuchMailbox},
		{name: "both", add: []int64{21}, remove: []int64{21}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			remote, local := taggedFakes(true)
			if tc.notOnServer {
				remote.mailboxes = slices.DeleteFunc(remote.mailboxes, func(b imap.MailboxInfo) bool { return b.Name == "Travel" })
			}
			_, err := New(remote, local, testAccount).ChangeLabels(context.Background(), 3, tc.add, tc.remove)
			if err == nil || (tc.want != nil && !errors.Is(err, tc.want)) {
				t.Errorf("err = %v, want %v", err, tc.want)
			}
			if len(remote.copies)+len(remote.forever)+len(local.copied)+len(local.deleted) != 0 {
				t.Error("something was changed")
			}
		})
	}
}

func TestChangeLabelsCopyFails(t *testing.T) {
	remote, local := taggedFakes(true)
	remote.copyErr = errBoom

	if _, err := New(remote, local, testAccount).ChangeLabels(context.Background(), 3, []int64{21}, nil); !errors.Is(err, errBoom) {
		t.Fatalf("err = %v, want the server's", err)
	}
	if len(local.copied) != 0 {
		t.Errorf("stored %q though the server refused", local.copied)
	}
}
