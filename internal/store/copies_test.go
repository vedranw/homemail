package store

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/vedranw/homemail/internal/mail"
)

func TestFindAndCopyMessage(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	inbox := newTestMailbox(t, s)
	accountID, err := s.UpsertAccount(ctx, "me@example.com", "imap.example.com")
	if err != nil {
		t.Fatal(err)
	}
	all, err := s.UpsertMailbox(ctx, accountID, "[Gmail]/All Mail")
	if err != nil {
		t.Fatal(err)
	}
	otherAccount, err := s.UpsertAccount(ctx, "other@example.com", "imap.example.com")
	if err != nil {
		t.Fatal(err)
	}

	arrived := time.Date(2026, 11, 3, 9, 15, 0, 0, time.UTC)
	facts := ServerFacts{Size: 2048, Date: arrived}
	msg := &mail.Message{
		MessageID: "offer@example.com",
		Subject:   "Offer",
		TextBody:  "Attached.",
		Attachments: []mail.Attachment{
			{Filename: "offer.pdf", ContentType: "application/pdf", Size: 900_000,
				OnServer: &mail.ServerPart{Part: "2", Encoding: "base64"}},
		},
	}
	if _, err := s.SaveMessage(ctx, inbox, 7, []byte("raw offer"), []string{`\Seen`}, msg, facts); err != nil {
		t.Fatal(err)
	}
	original := messageAt(t, s, inbox, 7)
	// The PDF was opened in INBOX: its content is kept, and comes along.
	if err := s.SetAttachmentContent(ctx, original, 0, []byte("%PDF")); err != nil {
		t.Fatal(err)
	}

	key, ok := NewCopyKey("offer@example.com", facts)
	if !ok {
		t.Fatal("NewCopyKey: no key for a message with a Message-ID and facts")
	}
	if _, ok := NewCopyKey("", facts); ok {
		t.Error("NewCopyKey: a key without a Message-ID")
	}
	if _, ok := NewCopyKey("offer@example.com", ServerFacts{}); ok {
		t.Error("NewCopyKey: a key without the server's facts")
	}
	later := key
	later.Date++ // the same Message-ID and size, but arrived another time: another message

	found, err := s.FindCopies(ctx, accountID, []CopyKey{key, later})
	if err != nil {
		t.Fatal(err)
	}
	if len(found) != 1 || found[key] != original {
		t.Fatalf("FindCopies = %v, want only %v -> %d", found, key, original)
	}
	if found, _ := s.FindCopies(ctx, otherAccount, []CopyKey{key}); len(found) != 0 {
		t.Errorf("FindCopies in another account = %v, want nothing", found)
	}

	inserted, err := s.CopyMessage(ctx, original, all.ID, 31, []string{`\Flagged`}, false)
	if err != nil || !inserted {
		t.Fatalf("CopyMessage = %v, %v; want a new message", inserted, err)
	}
	copied, err := s.GetMessage(ctx, messageAt(t, s, all.ID, 31))
	if err != nil {
		t.Fatal(err)
	}
	if copied.Subject != "Offer" || copied.TextBody != "Attached." || copied.MessageID != "offer@example.com" ||
		!slices.Equal(copied.Flags, []string{`\Flagged`}) {
		t.Errorf("copy = %q %q %q flags %q; want the original's content with its own flags",
			copied.Subject, copied.TextBody, copied.MessageID, copied.Flags)
	}
	if len(copied.Attachments) != 1 || copied.Attachments[0].OnServer == nil || copied.Attachments[0].OnServer.Part != "2" {
		t.Errorf("copy's attachments = %+v, want the PDF, left on the server as part 2", copied.Attachments)
	}
	if content, err := s.AttachmentContent(ctx, copied.ID, 0); err != nil || string(content) != "%PDF" {
		t.Errorf("copy's PDF = %q, %v; want what was fetched in INBOX", content, err)
	}
	if raw, err := s.GetRaw(ctx, copied.ID); err != nil || string(raw) != "raw offer" {
		t.Errorf("copy's raw = %q, %v", raw, err)
	}
	// The copy can be copied from in turn: it has the facts too.
	if found, _ := s.FindCopies(ctx, accountID, []CopyKey{key}); len(found) != 1 {
		t.Errorf("FindCopies after the copy = %v, want one", found)
	}

	if inserted, err := s.CopyMessage(ctx, original, all.ID, 31, nil, false); err != nil || inserted {
		t.Errorf("CopyMessage again = %v, %v; want nothing new", inserted, err)
	}
	if _, err := s.CopyMessage(ctx, 99_999_999, all.ID, 32, nil, false); !errors.Is(err, ErrNotFound) {
		t.Errorf("CopyMessage from a message that is gone: error = %v, want ErrNotFound", err)
	}
}

// messageAt returns the id of the message stored as uid in the mailbox.
func messageAt(t *testing.T, s *Store, mailboxID int64, uid uint32) int64 {
	t.Helper()
	var id int64
	err := s.pool.QueryRow(context.Background(),
		`SELECT id FROM messages WHERE mailbox_id = $1 AND uid = $2`, mailboxID, uid).Scan(&id)
	if err != nil {
		t.Fatal(err)
	}
	return id
}
