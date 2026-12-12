package store

import (
	"context"
	"errors"
	"testing"
	"time"
)

// The first user is the admin and takes the account from .env; the next
// ones are not, and start without mail.
func TestFirstUserIsAdmin(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	envAccount, err := s.UpsertAccount(ctx, "jane@example.com", "imap.example.com")
	if err != nil {
		t.Fatal(err)
	}

	if _, err := s.SetPassword(ctx, "jane", "hash"); err != nil {
		t.Fatal(err)
	}
	jane, _ := s.GetUser(ctx, "jane")
	if !jane.IsAdmin || jane.MustChangePassword {
		t.Errorf("jane = %+v, want the admin, with a password of her own", jane)
	}
	if a, _ := s.GetAccountByEmail(ctx, "jane@example.com"); a.ID != envAccount || a.UserID != jane.ID {
		t.Errorf("account = %+v, want jane's (%d)", a, jane.ID)
	}

	if _, err := s.SetPassword(ctx, "john", "hash"); err != nil {
		t.Fatal(err)
	}
	if john, _ := s.GetUser(ctx, "john"); john.IsAdmin {
		t.Error("the second user is an admin")
	}
}

func TestCreateFirstUserTakesAccounts(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	if _, err := s.UpsertAccount(ctx, "jane@example.com", "imap.example.com"); err != nil {
		t.Fatal(err)
	}
	u, err := s.CreateFirstUser(ctx, "jane", "hash")
	if err != nil {
		t.Fatal(err)
	}
	if !u.IsAdmin {
		t.Error("the first user is not the admin")
	}
	if a, _ := s.GetAccountByEmail(ctx, "jane@example.com"); a.UserID != u.ID {
		t.Errorf("account's user = %d, want %d", a.UserID, u.ID)
	}
}

func TestManageUsers(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	admin, err := s.CreateFirstUser(ctx, "jane", "hash")
	if err != nil {
		t.Fatal(err)
	}

	john, err := s.CreateUser(ctx, " John ", "made-up")
	if err != nil {
		t.Fatal(err)
	}
	if john.Username != "john" || john.IsAdmin || !john.MustChangePassword {
		t.Errorf("CreateUser = %+v, want john, no admin, to change the password", john)
	}
	if _, err := s.CreateUser(ctx, "JOHN", "x"); !errors.Is(err, ErrExists) {
		t.Errorf("CreateUser of a taken name: error = %v, want ErrExists", err)
	}

	// John's account, with mail; jane's stays hers.
	id, err := s.CreateAccount(ctx, Account{Email: "john@example.com", IMAPHost: "imap.example.com",
		SMTPHost: "smtp.example.com", SMTPSecurity: SMTPTLS, Password: []byte("sealed"), UserID: john.ID})
	if err != nil {
		t.Fatal(err)
	}
	inbox, err := s.UpsertMailbox(ctx, id, "INBOX")
	if err != nil {
		t.Fatal(err)
	}

	list, err := s.ListUsers(ctx)
	if err != nil || len(list) != 2 {
		t.Fatalf("ListUsers = %+v, %v", list, err)
	}
	if list[0].ID != admin.ID || list[1].Accounts != 1 || list[0].Accounts != 0 {
		t.Errorf("ListUsers = %+v, want jane first, john with one account", list)
	}

	// He logs in on two devices and chooses his own password on one.
	for _, token := range []string{"phone", "laptop"} {
		if err := s.CreateSession(ctx, []byte(token), john.ID, time.Now().Add(time.Hour), ""); err != nil {
			t.Fatal(err)
		}
	}
	if sess, _ := s.GetSession(ctx, []byte("phone")); !sess.MustChangePassword || sess.IsAdmin {
		t.Errorf("session = %+v, want one that must change the password", sess)
	}
	ended, err := s.ChangePassword(ctx, john.ID, "his-own", []byte("phone"))
	if err != nil || ended != 1 {
		t.Errorf("ChangePassword = %d, %v; want the other login ended", ended, err)
	}
	if sess, err := s.GetSession(ctx, []byte("phone")); err != nil || sess.MustChangePassword {
		t.Errorf("session after the change = %+v, %v", sess, err)
	}
	if u, _ := s.GetUserByID(ctx, john.ID); u.PasswordHash != "his-own" {
		t.Errorf("hash = %q", u.PasswordHash)
	}

	// He forgot it: the admin makes a new one, and every login ends.
	if err := s.ResetPassword(ctx, john.ID, "made-up-2"); err != nil {
		t.Fatal(err)
	}
	if u, _ := s.GetUserByID(ctx, john.ID); !u.MustChangePassword || u.PasswordHash != "made-up-2" {
		t.Errorf("after ResetPassword: %+v", u)
	}
	if _, err := s.GetSession(ctx, []byte("phone")); !errors.Is(err, ErrNotFound) {
		t.Errorf("session after ResetPassword: error = %v, want ErrNotFound", err)
	}
	if err := s.ResetPassword(ctx, 999, "x"); !errors.Is(err, ErrNotFound) {
		t.Errorf("ResetPassword of nobody: error = %v", err)
	}

	// Deleting him deletes his account and its mail.
	if err := s.DeleteUser(ctx, john.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.GetAccountByEmail(ctx, "john@example.com"); !errors.Is(err, ErrNotFound) {
		t.Errorf("john's account after DeleteUser: error = %v, want ErrNotFound", err)
	}
	if _, err := s.MailboxByID(ctx, inbox.ID); !errors.Is(err, ErrNotFound) {
		t.Errorf("john's inbox after DeleteUser: error = %v, want ErrNotFound", err)
	}
	if err := s.DeleteUser(ctx, john.ID); !errors.Is(err, ErrNotFound) {
		t.Errorf("DeleteUser again: error = %v", err)
	}
}
