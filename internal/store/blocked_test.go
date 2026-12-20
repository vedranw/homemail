package store

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/vedranw/homemail/internal/block"
	"github.com/vedranw/homemail/internal/mail"
)

func TestBlockedSenders(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	account, err := s.UpsertAccount(ctx, "jane@example.com", "imap.example.com")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.SetPassword(ctx, "jane", "hash"); err != nil { // the first user takes the account
		t.Fatal(err)
	}
	jane, err := s.GetUser(ctx, "jane")
	if err != nil {
		t.Fatal(err)
	}
	bob, err := s.CreateUser(ctx, "bob", "hash")
	if err != nil {
		t.Fatal(err)
	}
	box := map[string]int64{}
	for _, name := range []string{"INBOX", "Work"} {
		mb, err := s.UpsertMailbox(ctx, account, name)
		if err != nil {
			t.Fatal(err)
		}
		box[name] = mb.ID
	}
	var uid uint32
	save := func(mailbox, from string, arrived time.Time) int64 {
		t.Helper()
		uid++
		msg := &mail.Message{Subject: from, From: []mail.Address{{Email: from}}}
		if _, err := s.SaveMessage(ctx, box[mailbox], uid, []byte("x"), nil, msg, ServerFacts{Size: 1, Date: arrived}); err != nil {
			t.Fatal(err)
		}
		var id int64
		if err := s.pool.QueryRow(ctx, `SELECT id FROM messages WHERE mailbox_id = $1 AND uid = $2`, box[mailbox], uid).Scan(&id); err != nil {
			t.Fatal(err)
		}
		return id
	}
	blocked := func() []int64 {
		t.Helper()
		ids, err := s.BlockedInInbox(ctx, account)
		if err != nil {
			t.Fatal(err)
		}
		return ids
	}

	now := time.Now()
	before := save("INBOX", "spam@example.org", now)
	if got := blocked(); len(got) != 0 {
		t.Errorf("nobody blocked: %v", got)
	}

	first, err := s.BlockSender(ctx, jane.ID, "spam@example.org")
	if err != nil {
		t.Fatal(err)
	}
	if again, err := s.BlockSender(ctx, jane.ID, "spam@example.org"); err != nil || again != first {
		t.Errorf("blocked twice: %+v, %v; want %+v as before", again, err, first)
	}
	if _, err := s.BlockSender(ctx, jane.ID, "shop_x.test"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.BlockSender(ctx, bob.ID, "friend@example.org"); err != nil {
		t.Fatal(err)
	}

	addr := save("INBOX", "Spam@Example.org", now)
	domain := save("INBOX", "any@shop_x.test", now)
	below := save("INBOX", "any@news.shop_x.test", now)
	save("INBOX", "friend@example.org", now)                  // blocked by bob, not by jane
	save("INBOX", "any@shopax.test", now)                     // _ is no wildcard
	save("INBOX", "any@myshop_x.test", now)                   // another domain
	save("INBOX", "not.spam@example.org", now)                // another address
	save("INBOX", "spam@example.org", now.Add(-48*time.Hour)) // old mail, stored only now
	save("Work", "spam@example.org", now)                     // not in the inbox
	if got, want := blocked(), []int64{addr, domain, below}; !slices.Equal(got, want) {
		t.Errorf("blocked in the inbox: %v, want %v", got, want)
	}

	// All of them, for the one who asks to clear the inbox.
	all, err := s.InInboxFrom(ctx, account, "spam@example.org")
	if err != nil || len(all) != 3 || all[0] != before {
		t.Errorf("all from the address: %v, %v; want 3, the first %d", all, err, before)
	}

	// SQL and block.Matches agree.
	for _, sender := range []string{"spam@example.org", "shop_x.test", "example.org"} {
		var want []int64
		rows, err := s.pool.Query(ctx, `SELECT id, from_addr FROM messages WHERE mailbox_id = $1 ORDER BY id`, box["INBOX"])
		if err != nil {
			t.Fatal(err)
		}
		for rows.Next() {
			var id int64
			var from string
			if err := rows.Scan(&id, &from); err != nil {
				t.Fatal(err)
			}
			if block.Matches(sender, from) {
				want = append(want, id)
			}
		}
		if got, err := s.InInboxFrom(ctx, account, sender); err != nil || !slices.Equal(got, want) {
			t.Errorf("%s: SQL finds %v (%v), Matches %v", sender, got, err, want)
		}
	}

	// Each user has a list of their own.
	if err := s.UnblockSender(ctx, bob.ID, first.ID); !errors.Is(err, ErrNotFound) {
		t.Errorf("bob unblocks jane's: %v, want ErrNotFound", err)
	}
	if err := s.UnblockSender(ctx, jane.ID, first.ID); err != nil {
		t.Fatal(err)
	}
	list, err := s.BlockedSenders(ctx, jane.ID)
	if err != nil || len(list) != 1 || list[0].Sender != "shop_x.test" {
		t.Errorf("jane's list: %+v, %v; want shop_x.test alone", list, err)
	}
	if got, want := blocked(), []int64{domain, below}; !slices.Equal(got, want) {
		t.Errorf("after unblocking: %v, want %v", got, want)
	}
}
