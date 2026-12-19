package store

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/vedranw/homemail/internal/mail"
	"github.com/vedranw/homemail/internal/search"
)

// labelNames returns the names of the account's mailboxes, sorted.
func labelNames(t *testing.T, s *Store, accountID int64) []string {
	t.Helper()
	list, err := s.ListMailboxes(context.Background(), accountID)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, m := range list {
		names = append(names, m.Name)
	}
	slices.Sort(names)
	return names
}

func TestLabelColorRenameAndDelete(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	accountID, err := s.UpsertAccount(ctx, "me@example.com", "imap.example.com")
	if err != nil {
		t.Fatal(err)
	}
	other, err := s.UpsertAccount(ctx, "other@example.com", "imap.example.com")
	if err != nil {
		t.Fatal(err)
	}
	mailbox := func(account int64, name string) Mailbox {
		t.Helper()
		mb, err := s.UpsertMailbox(ctx, account, name)
		if err != nil {
			t.Fatal(err)
		}
		return mb
	}
	work := mailbox(accountID, "Work")
	mailbox(accountID, "Work/Old")
	mailbox(accountID, "Work/Old/2020")
	mailbox(accountID, "Workshop")  // not below Work, though it starts so
	mailbox(accountID, "100%_sure") // LIKE would read % and _ as wildcards
	mailbox(other, "Work/Old")      // another account's
	if _, err := s.SaveMessage(ctx, work.ID, 7, []byte("x"), nil, &mail.Message{Subject: "kept"}, ServerFacts{}); err != nil {
		t.Fatal(err)
	}

	// Colour.
	if err := s.SetMailboxColor(ctx, work.ID, "teal"); err != nil {
		t.Fatal(err)
	}
	if got, _ := s.MailboxByID(ctx, work.ID); got.Color != "teal" {
		t.Errorf("colour = %q, want teal", got.Color)
	}
	if err := s.SetMailboxColor(ctx, 999999, "red"); !errors.Is(err, ErrNotFound) {
		t.Errorf("colour of an unknown mailbox: err = %v, want ErrNotFound", err)
	}

	// Rename, with the labels below it.
	if err := s.RenameMailbox(ctx, work.ID, "Jobs", '/'); err != nil {
		t.Fatal(err)
	}
	want := []string{"100%_sure", "Jobs", "Jobs/Old", "Jobs/Old/2020", "Workshop"}
	if got := labelNames(t, s, accountID); !slices.Equal(got, want) {
		t.Errorf("after rename: %q, want %q", got, want)
	}
	if got := labelNames(t, s, other); !slices.Equal(got, []string{"Work/Old"}) {
		t.Errorf("the other account's: %q, want it untouched", got)
	}
	got, err := s.MailboxByID(ctx, work.ID)
	if err != nil || got.Color != "teal" {
		t.Errorf("renamed label = %+v, %v; want it with its colour", got, err)
	}
	if list, _ := s.ListMessages(ctx, work.ID, 10, Cursor{}); len(list) != 1 {
		t.Errorf("renamed label holds %d messages, want its 1", len(list))
	}

	// A name taken by another mailbox.
	if err := s.RenameMailbox(ctx, work.ID, "Workshop", '/'); !errors.Is(err, ErrExists) {
		t.Errorf("rename onto Workshop: err = %v, want ErrExists", err)
	}
	if err := s.RenameMailbox(ctx, 999999, "X", '/'); !errors.Is(err, ErrNotFound) {
		t.Errorf("rename of an unknown mailbox: err = %v, want ErrNotFound", err)
	}

	// Delete: the mailbox and its messages go.
	if err := s.DeleteMailbox(ctx, work.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.MailboxByID(ctx, work.ID); !errors.Is(err, ErrNotFound) {
		t.Errorf("deleted label: err = %v, want ErrNotFound", err)
	}
	if err := s.DeleteMailbox(ctx, work.ID); !errors.Is(err, ErrNotFound) {
		t.Errorf("deleting twice: err = %v, want ErrNotFound", err)
	}
}

func TestForgetMailboxes(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	accountID, err := s.UpsertAccount(ctx, "me@example.com", "imap.example.com")
	if err != nil {
		t.Fatal(err)
	}
	other, err := s.UpsertAccount(ctx, "other@example.com", "imap.example.com")
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"INBOX", "Travel", "Renamed on the web"} {
		if _, err := s.UpsertMailbox(ctx, accountID, name); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.UpsertMailbox(ctx, other, "Renamed on the web"); err != nil {
		t.Fatal(err)
	}

	gone, err := s.ForgetMailboxes(ctx, accountID, []string{"INBOX", "Travel", "[Gmail]"})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(gone, []string{"Renamed on the web"}) {
		t.Errorf("forgot %q, want the one the server no longer has", gone)
	}
	if got := labelNames(t, s, accountID); !slices.Equal(got, []string{"INBOX", "Travel"}) {
		t.Errorf("left %q", got)
	}
	if got := labelNames(t, s, other); len(got) != 1 {
		t.Errorf("the other account's: %q, want it untouched", got)
	}

	// An empty list from the server is a fault: nothing is forgotten.
	if gone, err := s.ForgetMailboxes(ctx, accountID, nil); err != nil || len(gone) > 0 {
		t.Errorf("ForgetMailboxes(nil) = %q, %v; want nothing forgotten", gone, err)
	}
	if got := labelNames(t, s, accountID); len(got) != 2 {
		t.Errorf("after an empty list: %q", got)
	}
}

func TestCopiesAndLabelsOf(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	accountID, err := s.UpsertAccount(ctx, "me@example.com", "imap.example.com")
	if err != nil {
		t.Fatal(err)
	}
	other, err := s.UpsertAccount(ctx, "other@example.com", "imap.example.com")
	if err != nil {
		t.Fatal(err)
	}
	mailbox := func(account int64, name, role string) Mailbox {
		t.Helper()
		mb, err := s.UpsertMailbox(ctx, account, name)
		if err != nil {
			t.Fatal(err)
		}
		if err := s.SetMailboxRole(ctx, account, name, role); err != nil {
			t.Fatal(err)
		}
		mb.Role = role
		return mb
	}
	inbox := mailbox(accountID, "INBOX", "inbox")
	all := mailbox(accountID, "[Gmail]/All Mail", "all")
	work := mailbox(accountID, "Work", "")
	travel := mailbox(accountID, "Travel", "")
	elsewhere := mailbox(other, "Work", "")

	facts := ServerFacts{Size: 1234, Date: time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)}
	save := func(mb Mailbox, uid uint32, messageID string, facts ServerFacts) int64 {
		t.Helper()
		if _, err := s.SaveMessage(ctx, mb.ID, uid, []byte("x"), nil, &mail.Message{MessageID: messageID, Subject: "x"}, facts); err != nil {
			t.Fatal(err)
		}
		ref := messageIDOf(t, s, mb.ID, uid)
		return ref
	}
	id := save(inbox, 1, "a@example.com", facts)
	save(all, 10, "a@example.com", facts)
	save(travel, 3, "a@example.com", facts)
	save(work, 4, "a@example.com", facts)
	save(elsewhere, 5, "a@example.com", facts)                               // another account
	save(work, 5, "a@example.com", ServerFacts{Size: 999, Date: facts.Date}) // another message with that Message-ID
	lonely := save(work, 6, "", facts)                                       // no Message-ID: no copies known
	save(travel, 7, "", facts)

	copies, err := s.CopiesOf(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	var where []string
	for _, c := range copies {
		if c.AccountID != accountID {
			t.Errorf("copy %+v is of another account", c)
		}
		where = append(where, fmt.Sprintf("%s:%d", c.Mailbox, c.UID))
	}
	if want := []string{"INBOX:1", "[Gmail]/All Mail:10", "Travel:3", "Work:4"}; !slices.Equal(where, want) {
		t.Errorf("copies = %q, want %q", where, want)
	}
	labels, err := s.LabelsOf(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	if want := []int64{min(work.ID, travel.ID), max(work.ID, travel.ID)}; !slices.Equal(labels, want) {
		t.Errorf("labels = %v, want %v", labels, want)
	}

	if labels, err := s.LabelsOf(ctx, lonely); err != nil || !slices.Equal(labels, []int64{work.ID}) {
		t.Errorf("labels without a Message-ID = %v, %v; want only its own mailbox", labels, err)
	}
	if labels, err := s.LabelsOf(ctx, messageIDOf(t, s, inbox.ID, 1)); err != nil || len(labels) != 2 {
		t.Errorf("labels again = %v, %v", labels, err)
	}
	if _, err := s.CopiesOf(ctx, 999999); !errors.Is(err, ErrNotFound) {
		t.Errorf("copies of an unknown message: err = %v, want ErrNotFound", err)
	}
}

// messageIDOf returns the local id of the message stored as uid in the
// mailbox.
func messageIDOf(t *testing.T, s *Store, mailboxID int64, uid uint32) int64 {
	t.Helper()
	var id int64
	if err := s.pool.QueryRow(context.Background(), `SELECT id FROM messages WHERE mailbox_id = $1 AND uid = $2`, mailboxID, uid).Scan(&id); err != nil {
		t.Fatal(err)
	}
	return id
}

func TestAdoptUIDValidity(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	accountID, err := s.UpsertAccount(ctx, "me@example.com", "imap.example.com")
	if err != nil {
		t.Fatal(err)
	}
	fresh, err := s.UpsertMailbox(ctx, accountID, "Fresh")
	if err != nil {
		t.Fatal(err)
	}
	synced, err := s.UpsertMailbox(ctx, accountID, "Synced")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.UpdateMailboxState(ctx, synced.ID, 5, 10); err != nil {
		t.Fatal(err)
	}
	for _, id := range []int64{fresh.ID, synced.ID} {
		if err := s.AdoptUIDValidity(ctx, id, 77); err != nil {
			t.Fatal(err)
		}
	}
	got, _ := s.MailboxByID(ctx, fresh.ID)
	if got.UIDValidity != 77 || !got.LastSyncedAt.IsZero() || got.LastUID != 0 {
		t.Errorf("fresh mailbox = %+v; want UIDVALIDITY 77 and still never synced", got)
	}
	if got, _ := s.MailboxByID(ctx, synced.ID); got.UIDValidity != 5 {
		t.Errorf("synced mailbox UIDVALIDITY = %d, want its own 5 kept", got.UIDValidity)
	}
}

func TestListAndSearchShowLabels(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	accountID, err := s.UpsertAccount(ctx, "me@example.com", "imap.example.com")
	if err != nil {
		t.Fatal(err)
	}
	other, err := s.UpsertAccount(ctx, "other@example.com", "imap.example.com")
	if err != nil {
		t.Fatal(err)
	}
	mailbox := func(account int64, name, role string) Mailbox {
		t.Helper()
		mb, err := s.UpsertMailbox(ctx, account, name)
		if err != nil {
			t.Fatal(err)
		}
		if err := s.SetMailboxRole(ctx, account, name, role); err != nil {
			t.Fatal(err)
		}
		return mb
	}
	inbox := mailbox(accountID, "INBOX", "inbox")
	all := mailbox(accountID, "[Gmail]/All Mail", "all")
	work := mailbox(accountID, "Work", "")
	travel := mailbox(accountID, "Travel", "")
	theirs := mailbox(other, "Work", "")

	facts := ServerFacts{Size: 1234, Date: time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)}
	save := func(mb Mailbox, uid uint32, messageID, subject string, facts ServerFacts) {
		t.Helper()
		m := &mail.Message{MessageID: messageID, Subject: subject, Date: facts.Date}
		if _, err := s.SaveMessage(ctx, mb.ID, uid, []byte("x"), nil, m, facts); err != nil {
			t.Fatal(err)
		}
	}
	save(inbox, 1, "a@example.com", "labelled", facts)
	save(all, 1, "a@example.com", "labelled", facts)
	save(travel, 1, "a@example.com", "labelled", facts)
	save(work, 1, "a@example.com", "labelled", facts)
	save(theirs, 1, "a@example.com", "labelled", facts) // another account's
	save(inbox, 2, "", "plain", ServerFacts{})

	want := map[string][]int64{
		"labelled": {min(work.ID, travel.ID), max(work.ID, travel.ID)},
		"plain":    {},
	}
	list, err := s.ListMessages(ctx, inbox.ID, 10, Cursor{})
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 2 {
		t.Fatalf("listed %d messages, want 2", len(list))
	}
	for _, m := range list {
		if !slices.Equal(m.Labels, want[m.Subject]) {
			t.Errorf("list: labels of %q = %v, want %v", m.Subject, m.Labels, want[m.Subject])
		}
	}
	// In a label, its own is among them.
	inWork, err := s.ListMessages(ctx, work.ID, 10, Cursor{})
	if err != nil || len(inWork) != 1 || !slices.Equal(inWork[0].Labels, want["labelled"]) {
		t.Errorf("list of Work = %+v, %v; want the message with both labels", inWork, err)
	}

	found, err := s.Search(ctx, []int64{accountID}, search.Query{}, 10, Cursor{})
	if err != nil {
		t.Fatal(err)
	}
	if len(found) != 2 {
		t.Fatalf("found %d messages, want 2", len(found))
	}
	for _, r := range found {
		if !slices.Equal(r.Labels, want[r.Subject]) {
			t.Errorf("search: labels of %q = %v, want %v", r.Subject, r.Labels, want[r.Subject])
		}
	}
}

func TestAccountsOf(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	mine, _ := s.UpsertAccount(ctx, "me@example.com", "imap.example.com")
	theirs, _ := s.UpsertAccount(ctx, "other@example.com", "imap.example.com")
	inbox, _ := s.UpsertMailbox(ctx, mine, "INBOX")
	other, _ := s.UpsertMailbox(ctx, theirs, "INBOX")
	for _, mb := range []Mailbox{inbox, other} {
		if _, err := s.SaveMessage(ctx, mb.ID, 1, []byte("x"), nil, &mail.Message{Subject: "x"}, ServerFacts{}); err != nil {
			t.Fatal(err)
		}
	}
	a, b := messageIDOf(t, s, inbox.ID, 1), messageIDOf(t, s, other.ID, 1)

	got, err := s.AccountsOf(ctx, []int64{a, b, 999999})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[a] != mine || got[b] != theirs {
		t.Errorf("AccountsOf = %v, want %d: %d and %d: %d", got, a, mine, b, theirs)
	}
}

func TestListArchived(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	accountID, err := s.UpsertAccount(ctx, "me@example.com", "imap.example.com")
	if err != nil {
		t.Fatal(err)
	}
	other, err := s.UpsertAccount(ctx, "other@example.com", "imap.example.com")
	if err != nil {
		t.Fatal(err)
	}
	mailbox := func(account int64, name, role string) Mailbox {
		t.Helper()
		mb, err := s.UpsertMailbox(ctx, account, name)
		if err != nil {
			t.Fatal(err)
		}
		if err := s.SetMailboxRole(ctx, account, name, role); err != nil {
			t.Fatal(err)
		}
		return mb
	}
	inbox := mailbox(accountID, "INBOX", "inbox")
	sent := mailbox(accountID, "[Gmail]/Sent Mail", "sent")
	all := mailbox(accountID, "[Gmail]/All Mail", "all")
	work := mailbox(accountID, "Work", "")
	elsewhere := mailbox(other, "INBOX", "inbox")

	day := time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)
	save := func(mb Mailbox, uid uint32, messageID, subject string, n int) {
		t.Helper()
		facts := ServerFacts{Size: 1000 + int64(n), Date: day.Add(time.Duration(n) * time.Hour)}
		msg := &mail.Message{MessageID: messageID, Subject: subject, Date: facts.Date}
		if _, err := s.SaveMessage(ctx, mb.ID, uid, []byte("x"), nil, msg, facts); err != nil {
			t.Fatal(err)
		}
	}
	// In All Mail: one also in the inbox, one sent, one only in a label,
	// one only there, one without a Message-ID, one in another account's
	// inbox (which is not this one's).
	save(all, 1, "in@x", "in the inbox", 1)
	save(inbox, 1, "in@x", "in the inbox", 1)
	save(all, 2, "sent@x", "sent", 2)
	save(sent, 1, "sent@x", "sent", 2)
	save(all, 3, "label@x", "in a label", 3)
	save(work, 1, "label@x", "in a label", 3)
	save(all, 4, "only@x", "only in All Mail", 4)
	save(all, 5, "", "no Message-ID", 5)
	save(all, 6, "theirs@x", "in their inbox", 6)
	save(elsewhere, 1, "theirs@x", "in their inbox", 6)

	list, err := s.ListArchived(ctx, all.ID, 10, Cursor{})
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, m := range list {
		got = append(got, m.Subject)
	}
	want := []string{"in their inbox", "no Message-ID", "only in All Mail", "in a label"}
	if !slices.Equal(got, want) {
		t.Errorf("archived = %q, want %q", got, want)
	}

	// Pages go on from the cursor.
	page, err := s.ListArchived(ctx, all.ID, 2, Cursor{})
	if err != nil {
		t.Fatal(err)
	}
	rest, err := s.ListArchived(ctx, all.ID, 10, page[len(page)-1].Cursor())
	if err != nil {
		t.Fatal(err)
	}
	if len(page) != 2 || len(rest) != 2 || rest[0].Subject != "only in All Mail" {
		t.Errorf("pages %d + %d, then %q", len(page), len(rest), rest[0].Subject)
	}
}

func TestListOutgoing(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	mailbox := func(account int64, name, role string) Mailbox {
		t.Helper()
		mb, err := s.UpsertMailbox(ctx, account, name)
		if err == nil {
			err = s.SetMailboxRole(ctx, account, name, role)
		}
		if err != nil {
			t.Fatal(err)
		}
		return mb
	}
	me, err := s.UpsertAccount(ctx, "me@example.com", "imap.example.com")
	if err != nil {
		t.Fatal(err)
	}
	other, err := s.UpsertAccount(ctx, "other@example.com", "imap.example.com")
	if err != nil {
		t.Fatal(err)
	}
	sent := mailbox(me, "Sent", "sent")
	drafts := mailbox(me, "Drafts", "drafts")
	inbox := mailbox(me, "INBOX", "inbox")
	theirs := mailbox(other, "Drafts", "drafts")

	day := time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)
	save := func(mb Mailbox, uid uint32, subject string, hour int) {
		t.Helper()
		msg := &mail.Message{MessageID: fmt.Sprintf("%s@x", subject), Subject: subject, Date: day.Add(time.Duration(hour) * time.Hour)}
		if _, err := s.SaveMessage(ctx, mb.ID, uid, []byte("x"), nil, msg, ServerFacts{Size: 100, Date: msg.Date}); err != nil {
			t.Fatal(err)
		}
	}
	save(sent, 1, "sent early", 1)
	save(drafts, 1, "draft", 2)
	save(sent, 2, "sent late", 3)
	save(inbox, 1, "received", 4)
	save(theirs, 1, "their draft", 5)

	list, err := s.ListOutgoing(ctx, sent.ID, 10, Cursor{})
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, m := range list {
		got = append(got, m.Subject)
	}
	if want := []string{"sent late", "draft", "sent early"}; !slices.Equal(got, want) {
		t.Errorf("outgoing = %q, want %q", got, want)
	}
	rest, err := s.ListOutgoing(ctx, sent.ID, 10, list[0].Cursor())
	if err != nil || len(rest) != 2 {
		t.Errorf("after the first: %d, %v; want 2", len(rest), err)
	}
}
