package store

import (
	"bytes"
	"context"
	"errors"
	"testing"
	"time"

	"github.com/vedranw/homemail/internal/mail"
)

func TestPushSubscriptions(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	// The account syncs before there is a user; jane, the first, takes it.
	acct, err := s.UpsertAccount(ctx, "jane@example.com", "imap.example.com")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.SetPassword(ctx, "jane", "hash"); err != nil {
		t.Fatal(err)
	}
	// Bob's browser is never told about jane's mail.
	bob, err := s.CreateUser(ctx, "bob", "hash")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.CreateSession(ctx, []byte("bob"), bob.ID, time.Now().Add(time.Hour), ""); err != nil {
		t.Fatal(err)
	}
	if err := s.SavePushSubscription(ctx, []byte("bob"), PushSubscription{Endpoint: "https://push.example/bob", P256dh: []byte("k"), Auth: []byte("a")}); err != nil {
		t.Fatal(err)
	}
	jane, err := s.GetUser(ctx, "jane")
	if err != nil {
		t.Fatal(err)
	}
	laptop, phone, old := []byte("laptop"), []byte("phone"), []byte("old")
	for _, sess := range [][]byte{laptop, phone} {
		if err := s.CreateSession(ctx, sess, jane.ID, time.Now().Add(time.Hour), ""); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.CreateSession(ctx, old, jane.ID, time.Now().Add(-time.Minute), ""); err != nil {
		t.Fatal(err)
	}
	endpoints := func() []string {
		t.Helper()
		subs, err := s.PushSubscriptions(ctx, acct)
		if err != nil {
			t.Fatal(err)
		}
		var list []string
		for _, sub := range subs {
			list = append(list, sub.Endpoint)
		}
		return list
	}
	save := func(sess []byte, endpoint string) {
		t.Helper()
		sub := PushSubscription{Endpoint: endpoint, P256dh: []byte("key"), Auth: []byte("auth")}
		if err := s.SavePushSubscription(ctx, sess, sub); err != nil {
			t.Fatal(err)
		}
	}

	save(laptop, "https://push.example/laptop")
	save(phone, "https://push.example/phone")
	save(old, "https://push.example/old") // an expired login is never told
	if got := endpoints(); len(got) != 2 || got[0] != "https://push.example/laptop" || got[1] != "https://push.example/phone" {
		t.Errorf("PushSubscriptions = %v, want laptop and phone", got)
	}
	subs, _ := s.PushSubscriptions(ctx, acct)
	if !bytes.Equal(subs[0].P256dh, []byte("key")) || !bytes.Equal(subs[0].Auth, []byte("auth")) {
		t.Errorf("keys = %q, %q; want them as saved", subs[0].P256dh, subs[0].Auth)
	}

	// The browser subscribed anew: the new endpoint replaces the old one.
	save(laptop, "https://push.example/laptop-2")
	if got := endpoints(); len(got) != 2 || got[1] != "https://push.example/laptop-2" {
		t.Errorf("after a new subscription: %v, want phone and laptop-2", got)
	}
	// The same browser logged in again: its endpoint moves to the new login.
	again := []byte("laptop-again")
	if err := s.CreateSession(ctx, again, jane.ID, time.Now().Add(time.Hour), ""); err != nil {
		t.Fatal(err)
	}
	save(again, "https://push.example/laptop-2")
	if got := endpoints(); len(got) != 2 {
		t.Errorf("after moving to a new login: %v, want 2 subscriptions", got)
	}

	if err := s.DeletePushSubscriptionOf(ctx, again); err != nil {
		t.Fatal(err)
	}
	if got := endpoints(); len(got) != 1 || got[0] != "https://push.example/phone" {
		t.Errorf("after deleting the laptop's: %v, want phone", got)
	}
	// Logging out ends the notifications too.
	if err := s.DeleteSession(ctx, phone); err != nil {
		t.Fatal(err)
	}
	if got := endpoints(); len(got) != 0 {
		t.Errorf("after logging out: %v, want none", got)
	}

	save(laptop, "https://push.example/laptop-3")
	subs, _ = s.PushSubscriptions(ctx, acct)
	if err := s.DeletePushSubscription(ctx, subs[0].ID); err != nil {
		t.Fatal(err)
	}
	if got := endpoints(); len(got) != 0 {
		t.Errorf("after DeletePushSubscription: %v, want none", got)
	}
}

func TestPushKey(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()

	if _, err := s.PushKey(ctx); !errors.Is(err, ErrNotFound) {
		t.Fatalf("PushKey before any: error = %v, want ErrNotFound", err)
	}
	if err := s.AddPushKey(ctx, []byte("first")); err != nil {
		t.Fatal(err)
	}
	if err := s.AddPushKey(ctx, []byte("second")); err != nil {
		t.Fatal(err)
	}
	if key, err := s.PushKey(ctx); err != nil || string(key) != "first" {
		t.Errorf("PushKey = %q, %v; want the first one, kept", key, err)
	}
}

func TestTakeNewMail(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	mailboxID := newTestMailbox(t, s)
	mb, err := s.MailboxByID(ctx, mailboxID)
	if err != nil {
		t.Fatal(err)
	}
	accountID := mb.AccountID
	now := time.Now()

	save := func(uid uint32, flags []string, subject string, sent time.Time) {
		t.Helper()
		m := &mail.Message{Subject: subject, Date: sent, From: []mail.Address{{Name: "Jane", Email: "jane@example.com"}}}
		if _, err := s.SaveMessage(ctx, mailboxID, uid, []byte("x"), flags, m, ServerFacts{}); err != nil {
			t.Fatal(err)
		}
		if err := s.UpdateMailboxState(ctx, mailboxID, 7, uid); err != nil {
			t.Fatal(err)
		}
	}
	take := func() NewMail {
		t.Helper()
		nm, err := s.TakeNewMail(ctx, accountID, "INBOX", now.Add(-24*time.Hour), 2)
		if err != nil {
			t.Fatal(err)
		}
		return nm
	}

	if nm, err := s.TakeNewMail(ctx, accountID, "Nowhere", now, 2); err != nil || nm.Count != 0 {
		t.Errorf("TakeNewMail of an unknown mailbox = %+v, %v; want nothing", nm, err)
	}

	// The first sync: what is there is not announced.
	save(1, nil, "old", now.Add(-time.Hour))
	if nm := take(); nm.Count != 0 || len(nm.Messages) != 0 || nm.MailboxID != mailboxID {
		t.Errorf("first TakeNewMail = %+v, want nothing for mailbox %d", nm, mailboxID)
	}

	// New mail: three to announce, and three that are not news.
	save(2, nil, "first", now.Add(-time.Minute))
	save(3, []string{`\Seen`}, "read elsewhere", now)
	save(4, nil, "back from the archive", now.Add(-30*24*time.Hour))
	save(5, nil, "second", now)
	if _, err := s.SaveFoundMessage(ctx, mailboxID, 6, []byte("x"), nil, &mail.Message{Subject: "found", Date: now}, ServerFacts{}); err != nil {
		t.Fatal(err)
	}
	save(7, nil, "third", time.Time{}) // no Date header: still news

	nm := take()
	if nm.Count != 3 {
		t.Errorf("Count = %d, want 3", nm.Count)
	}
	var subjects []string
	for _, m := range nm.Messages {
		subjects = append(subjects, m.Subject)
	}
	if len(subjects) != 2 || subjects[0] != "third" || subjects[1] != "second" {
		t.Errorf("Messages = %v, want the newest 2: third, second", subjects)
	}
	if m := nm.Messages[0]; m.FromName != "Jane" || m.FromAddr != "jane@example.com" || m.ID == 0 {
		t.Errorf("message = %+v, want Jane's with an id", m)
	}

	// Taken: the next call has nothing, until more comes.
	if nm := take(); nm.Count != 0 {
		t.Errorf("TakeNewMail again = %+v, want nothing", nm)
	}
	save(8, nil, "fourth", now)
	if nm := take(); nm.Count != 1 || nm.Messages[0].Subject != "fourth" {
		t.Errorf("TakeNewMail after one more = %+v, want fourth", nm)
	}

	// A new UIDVALIDITY starts over: the mail stored after it is the first
	// sync again, not news.
	if err := s.ResetMailbox(ctx, mailboxID, 8); err != nil {
		t.Fatal(err)
	}
	save(1, nil, "renumbered", now)
	if nm := take(); nm.Count != 0 {
		t.Errorf("TakeNewMail after a reset = %+v, want nothing", nm)
	}
}
