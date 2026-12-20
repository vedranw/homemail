package store

import (
	"context"
	"errors"
	"slices"
	"testing"
)

func TestAccounts(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()

	// The account from .env, as serve and sync create it: no password here.
	configID, err := s.UpsertAccount(ctx, "me@example.com", "imap.example.com")
	if err != nil {
		t.Fatal(err)
	}

	work := Account{
		Email: "Jane@Work.example", Name: "Work", Username: "jane@work.example",
		IMAPHost: "imap.work.example", IMAPPort: 993, IMAPTLS: true,
		SMTPHost: "smtp.work.example", SMTPPort: 587, SMTPSecurity: SMTPStartTLS,
		Password: []byte{1, 2, 3},
	}
	id, err := s.CreateAccount(ctx, work)
	if err != nil {
		t.Fatal(err)
	}

	// The same address in other letters is the same account.
	dup := work
	dup.Email = "jane@work.EXAMPLE"
	if _, err := s.CreateAccount(ctx, dup); !errors.Is(err, ErrExists) {
		t.Errorf("second account with the same address: err = %v, want ErrExists", err)
	}
	noPassword := work
	noPassword.Email, noPassword.Password = "john@work.example", nil
	if _, err := s.CreateAccount(ctx, noPassword); err == nil {
		t.Error("account without a password: no error")
	}

	list, err := s.ListAccounts(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 2 || list[0].ID != configID || list[1].ID != id {
		t.Fatalf("accounts = %+v, want the configured one, then Work", list)
	}
	if !list[0].FromConfig() || list[1].FromConfig() {
		t.Errorf("FromConfig = %v, %v; want true, false", list[0].FromConfig(), list[1].FromConfig())
	}
	got := list[1]
	if got.Email != work.Email || got.SMTPSecurity != SMTPStartTLS || got.SMTPPort != 587 ||
		string(got.Password) != string(work.Password) || got.Name != "Work" {
		t.Errorf("stored account = %+v, want %+v", got, work)
	}

	// The .env account taken over: it gets settings and a password, and
	// keeps its id (and so its mail); an account with a password cannot be.
	adopted := work
	adopted.Email, adopted.Name = "me@example.com", "Me"
	if err := s.AdoptAccount(ctx, configID, adopted); err != nil {
		t.Fatal(err)
	}
	if got, _ := s.GetAccountByEmail(ctx, "me@example.com"); got.ID != configID || got.FromConfig() || got.Name != "Me" {
		t.Errorf("adopted account = %+v", got)
	}
	if err := s.AdoptAccount(ctx, configID, adopted); !errors.Is(err, ErrNotFound) {
		t.Errorf("adopting twice: err = %v, want ErrNotFound", err)
	}

	found, err := s.GetAccountByEmail(ctx, "jane@work.example")
	if err != nil || found.ID != id {
		t.Errorf("GetAccountByEmail = %+v, %v", found, err)
	}
	if _, err := s.GetAccountByEmail(ctx, "nobody@example.com"); !errors.Is(err, ErrNotFound) {
		t.Errorf("unknown address: err = %v, want ErrNotFound", err)
	}

	// Deleting takes the account's mail with it.
	mb, err := s.UpsertMailbox(ctx, id, "INBOX")
	if err != nil {
		t.Fatal(err)
	}
	if got, err := s.MailboxByID(ctx, mb.ID); err != nil || got.AccountID != id || got.Name != "INBOX" {
		t.Errorf("MailboxByID = %+v, %v; want INBOX of account %d", got, err, id)
	}
	if err := s.DeleteAccount(ctx, id); err != nil {
		t.Fatal(err)
	}
	if _, err := s.MailboxByID(ctx, mb.ID); !errors.Is(err, ErrNotFound) {
		t.Errorf("mailbox after deleting its account: err = %v, want ErrNotFound", err)
	}
	if err := s.DeleteAccount(ctx, id); !errors.Is(err, ErrNotFound) {
		t.Errorf("deleting twice: err = %v, want ErrNotFound", err)
	}
}

// Accounts come in the order chosen for them; an account added later comes
// after the others.
func TestAccountOrder(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()

	configID, err := s.UpsertAccount(ctx, "me@example.com", "imap.example.com")
	if err != nil {
		t.Fatal(err)
	}
	add := func(email string) int64 {
		t.Helper()
		id, err := s.CreateAccount(ctx, Account{Email: email, Username: email, IMAPHost: "imap.example.com",
			IMAPPort: 993, IMAPTLS: true, SMTPHost: "smtp.example.com", SMTPPort: 465, SMTPSecurity: SMTPTLS,
			Password: []byte{1}})
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	order := func() []int64 {
		t.Helper()
		list, err := s.ListAccounts(ctx)
		if err != nil {
			t.Fatal(err)
		}
		ids := make([]int64, len(list))
		for i, a := range list {
			ids[i] = a.ID
		}
		return ids
	}
	work, home := add("jane@work.example"), add("jane@home.example")
	if got, want := order(), []int64{configID, work, home}; !slices.Equal(got, want) {
		t.Errorf("before any order: %v, want %v", got, want)
	}

	if err := s.SetAccountOrder(ctx, []int64{home, configID, work}); err != nil {
		t.Fatal(err)
	}
	if got, want := order(), []int64{home, configID, work}; !slices.Equal(got, want) {
		t.Errorf("after ordering: %v, want %v", got, want)
	}

	later := add("jane@later.example")
	if got, want := order(), []int64{home, configID, work, later}; !slices.Equal(got, want) {
		t.Errorf("after adding one: %v, want %v", got, want)
	}
}

func TestSetSaveSent(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	id, err := s.UpsertAccount(ctx, "me@example.com", "imap.example.com")
	if err != nil {
		t.Fatal(err)
	}
	saved := func() *bool {
		t.Helper()
		a, err := s.GetAccountByEmail(ctx, "me@example.com")
		if err != nil {
			t.Fatal(err)
		}
		return a.SaveSent
	}
	if got := saved(); got != nil {
		t.Errorf("a new account: SaveSent = %v, want none chosen", *got)
	}
	for _, on := range []bool{false, true} {
		if err := s.SetSaveSent(ctx, id, on); err != nil {
			t.Fatal(err)
		}
		if got := saved(); got == nil || *got != on {
			t.Errorf("after SetSaveSent(%v): %v", on, got)
		}
	}
	if err := s.SetSaveSent(ctx, id+100, true); !errors.Is(err, ErrNotFound) {
		t.Errorf("a missing account: err = %v, want ErrNotFound", err)
	}
}
