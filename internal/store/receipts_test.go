package store

import (
	"context"
	"testing"
	"time"

	"github.com/vedranw/homemail/internal/mail"
)

func TestReadReceipts(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	inbox := newTestMailbox(t, s)
	accountID, err := s.UpsertAccount(ctx, "me@example.com", "imap.example.com")
	if err != nil {
		t.Fatal(err)
	}
	sentBox, err := s.UpsertMailbox(ctx, accountID, "Sent")
	if err != nil {
		t.Fatal(err)
	}

	// The message sent, asking for receipts.
	lunch := &mail.Message{MessageID: "lunch-1@example.com", From: []mail.Address{{Email: "me@example.com"}},
		Subject: "Lunch?", ReceiptTo: "me@example.com"}
	if _, err := s.SaveMessage(ctx, sentBox.ID, 1, []byte("x"), nil, lunch, ServerFacts{}); err != nil {
		t.Fatal(err)
	}
	stored, err := s.GetMessage(ctx, firstID(t, s, sentBox.ID))
	if err != nil || stored.ReceiptTo != "me@example.com" {
		t.Fatalf("ReceiptTo = %q (%v), want the address kept", stored.ReceiptTo, err)
	}

	// Receipts arrive: one displayed, one deleted unread, the first again.
	readAt := time.Date(2026, 12, 6, 14, 32, 0, 0, time.UTC)
	receipts := []*mail.Message{
		{MessageID: "r1@example.org", Date: readAt, From: []mail.Address{{Email: "john@example.org"}},
			Receipt: &mail.Receipt{OriginalMessageID: "lunch-1@example.com", Disposition: "displayed", Recipient: "john@example.org"}},
		{MessageID: "r2@example.org", Date: readAt, From: []mail.Address{{Email: "ann@example.org"}},
			Receipt: &mail.Receipt{OriginalMessageID: "lunch-1@example.com", Disposition: "deleted"}},
		{MessageID: "r3@example.org", Date: readAt.Add(time.Hour), From: []mail.Address{{Email: "john@example.org"}},
			Receipt: &mail.Receipt{OriginalMessageID: "lunch-1@example.com", Disposition: "displayed", Recipient: "john@example.org"}},
	}
	for i, r := range receipts {
		if _, err := s.SaveMessage(ctx, inbox, uint32(i+1), []byte("x"), nil, r, ServerFacts{}); err != nil {
			t.Fatal(err)
		}
	}

	got, err := s.ReadBy(ctx, accountID, "lunch-1@example.com")
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].Reader != "john@example.org" || !got[0].ReadAt.Equal(readAt) {
		t.Errorf("ReadBy() = %+v, want john@example.org once, at the first time", got)
	}

	list, err := s.ListMessages(ctx, sentBox.ID, 10, Cursor{})
	if err != nil || len(list) != 1 || !list[0].ReadReceipt {
		t.Errorf("ListMessages() = %+v (%v), want the sent message marked read", list, err)
	}
	list, err = s.ListMessages(ctx, inbox, 10, Cursor{})
	if err != nil || len(list) != 3 || list[0].ReadReceipt {
		t.Errorf("ListMessages() of the inbox = %+v (%v), want no mark on the receipts", list, err)
	}
}

func TestAnswerReceipt(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	accountID, err := s.UpsertAccount(ctx, "me@example.com", "imap.example.com")
	if err != nil {
		t.Fatal(err)
	}

	if answered, err := s.ReceiptAnswered(ctx, accountID, "a@example.com"); err != nil || answered {
		t.Fatalf("ReceiptAnswered() = %t, %v before any answer", answered, err)
	}
	if ok, err := s.AnswerReceipt(ctx, accountID, "a@example.com", true); err != nil || !ok {
		t.Fatalf("AnswerReceipt() = %t, %v, want the first answer taken", ok, err)
	}
	if ok, err := s.AnswerReceipt(ctx, accountID, "a@example.com", true); err != nil || ok {
		t.Errorf("AnswerReceipt() again = %t, %v, want false: one receipt only", ok, err)
	}
	if answered, _ := s.ReceiptAnswered(ctx, accountID, "a@example.com"); !answered {
		t.Error("ReceiptAnswered() = false after an answer")
	}
	if err := s.ForgetReceiptAnswer(ctx, accountID, "a@example.com"); err != nil {
		t.Fatal(err)
	}
	if answered, _ := s.ReceiptAnswered(ctx, accountID, "a@example.com"); answered {
		t.Error("ReceiptAnswered() = true after ForgetReceiptAnswer")
	}
}

// firstID returns the id of the one message in the mailbox.
func firstID(t *testing.T, s *Store, mailboxID int64) int64 {
	t.Helper()
	list, err := s.ListMessages(context.Background(), mailboxID, 1, Cursor{})
	if err != nil || len(list) == 0 {
		t.Fatalf("no message in mailbox %d: %v", mailboxID, err)
	}
	return list[0].ID
}
