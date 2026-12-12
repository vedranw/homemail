package store

import (
	"context"
	"slices"
	"testing"

	"github.com/vedranw/homemail/internal/mail"
)

func TestFoundMessages(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	mailboxID := newTestMailbox(t, s)

	save := func(uid uint32, found bool) {
		t.Helper()
		m := &mail.Message{Subject: "m"}
		var err error
		if found {
			_, err = s.SaveFoundMessage(ctx, mailboxID, uid, []byte("x"), nil, m, ServerFacts{})
		} else {
			_, err = s.SaveMessage(ctx, mailboxID, uid, []byte("x"), nil, m, ServerFacts{})
		}
		if err != nil {
			t.Fatal(err)
		}
	}
	// The run the sync keeps: 100 to 102. A search found 40 and 70.
	for _, uid := range []uint32{100, 101, 102} {
		save(uid, false)
	}
	save(40, true)
	save(70, true)

	if oldest, err := s.OldestUID(ctx, mailboxID); err != nil || oldest != 100 {
		t.Errorf("OldestUID = %d, %v; want 100, the found ones do not count", oldest, err)
	}
	list, err := s.ListMessages(ctx, mailboxID, 50, Cursor{})
	if err != nil || len(list) != 3 {
		t.Errorf("list = %d messages, %v; want the 3 of the run", len(list), err)
	}
	boxes, err := s.ListMailboxes(ctx, 1)
	if err != nil || len(boxes) != 1 || boxes[0].Total != 3 || boxes[0].Unread != 3 {
		t.Errorf("counts = %+v, %v; want 3 and 3", boxes, err)
	}
	if found, err := s.FoundUIDs(ctx, mailboxID); err != nil || !slices.Equal(found, []uint32{40, 70}) {
		t.Errorf("FoundUIDs = %v, %v", found, err)
	}
	stored, err := s.StoredUIDs(ctx, mailboxID, []uint32{40, 41, 101})
	if err != nil || len(stored) != 2 || !stored[40] || !stored[101] {
		t.Errorf("StoredUIDs = %v, %v", stored, err)
	}

	// Fetching older mail went down to 60: 70 joins, 40 not yet.
	save(60, false)
	if n, err := s.JoinFound(ctx, mailboxID, 60); err != nil || n != 1 {
		t.Errorf("JoinFound = %d, %v; want 1", n, err)
	}
	if found, _ := s.FoundUIDs(ctx, mailboxID); !slices.Equal(found, []uint32{40}) {
		t.Errorf("found after joining = %v, want [40]", found)
	}
	if list, _ := s.ListMessages(ctx, mailboxID, 50, Cursor{}); len(list) != 5 {
		t.Errorf("list after joining = %d messages, want 5", len(list))
	}
}

func TestClearMailbox(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	mailboxID := newTestMailbox(t, s)
	if err := s.SetMailboxRole(ctx, 1, "INBOX", "trash"); err != nil {
		t.Fatal(err)
	}
	for _, uid := range []uint32{1, 2} {
		if _, err := s.SaveMessage(ctx, mailboxID, uid, []byte("x"), nil, &mail.Message{}, ServerFacts{}); err != nil {
			t.Fatal(err)
		}
	}
	list, _ := s.ListMessages(ctx, mailboxID, 5, Cursor{})
	ref, err := s.GetMessageRef(ctx, list[0].ID)
	if err != nil || ref.Role != "trash" {
		t.Errorf("ref.Role = %q, %v; want trash", ref.Role, err)
	}

	n, err := s.ClearMailbox(ctx, mailboxID)
	if err != nil || n != 2 {
		t.Fatalf("ClearMailbox = %d, %v; want 2", n, err)
	}
	if list, _ := s.ListMessages(ctx, mailboxID, 5, Cursor{}); len(list) != 0 {
		t.Errorf("%d messages left, want none", len(list))
	}
	if mb, _ := s.MailboxByID(ctx, mailboxID); !mb.HistoryComplete {
		t.Error("an emptied mailbox is not marked complete: Load older would ask the server for nothing")
	}
}
