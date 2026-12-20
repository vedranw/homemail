package store

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"os"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/joho/godotenv"

	"github.com/vedranw/homemail/internal/mail"
)

// newTestStore connects to TEST_DATABASE_URL, migrates it and empties all
// tables. It skips the test when the variable is not set, so a plain
// "go test ./..." works without a database.
func newTestStore(t *testing.T) *Store {
	t.Helper()

	// Convenience: pick up TEST_DATABASE_URL from the project's .env file.
	_ = godotenv.Load("../../.env")

	dbURL := os.Getenv("TEST_DATABASE_URL")
	if dbURL == "" {
		t.Skip("TEST_DATABASE_URL not set; skipping integration test")
	}

	// These tests wipe the tables. Refuse to touch anything not named *_test,
	// so pointing this at the real database by mistake cannot destroy data.
	u, err := url.Parse(dbURL)
	if err != nil {
		t.Fatal("TEST_DATABASE_URL is not a valid URL")
	}
	if name := strings.TrimPrefix(u.Path, "/"); !strings.HasSuffix(name, "_test") {
		t.Fatalf("TEST_DATABASE_URL must point to a database whose name ends in _test, got %q", name)
	}

	ctx := context.Background()
	if _, err := Migrate(ctx, dbURL); err != nil {
		t.Fatalf("migrate test database: %v", err)
	}
	s, err := New(ctx, dbURL)
	if err != nil {
		t.Fatalf("connect to test database: %v", err)
	}
	t.Cleanup(s.Close)

	_, err = s.pool.Exec(ctx, `TRUNCATE accounts, mailboxes, messages, attachments, users, sessions, push_subscriptions, push_key RESTART IDENTITY CASCADE`)
	if err != nil {
		t.Fatalf("clean test database: %v", err)
	}
	return s
}

// newTestMailbox creates an account with one INBOX and returns its id.
func newTestMailbox(t *testing.T, s *Store) int64 {
	t.Helper()
	ctx := context.Background()

	accountID, err := s.UpsertAccount(ctx, "me@example.com", "imap.example.com")
	if err != nil {
		t.Fatal(err)
	}
	mb, err := s.UpsertMailbox(ctx, accountID, "INBOX")
	if err != nil {
		t.Fatal(err)
	}
	return mb.ID
}

// Unit test: needs no database, because the connection fails before any query.
func TestNewUnreachableDatabase(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	_, err := New(ctx, "postgres://user:topsecret@127.0.0.1:1/db?sslmode=disable")

	if err == nil {
		t.Fatal("New() error = nil, want a connection error")
	}
	if strings.Contains(err.Error(), "topsecret") {
		t.Errorf("error leaks the password: %v", err)
	}
}

func TestNewInvalidURL(t *testing.T) {
	_, err := New(context.Background(), "postgres://user:topsecret@host:notaport/db")

	if err == nil {
		t.Fatal("New() error = nil, want a parse error")
	}
	if strings.Contains(err.Error(), "topsecret") {
		t.Errorf("error leaks the password: %v", err)
	}
}

func TestMailboxes(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()

	accountID, err := s.UpsertAccount(ctx, "me@example.com", "imap.example.com")
	if err != nil {
		t.Fatal(err)
	}
	again, err := s.UpsertAccount(ctx, "me@example.com", "imap.other.example.com")
	if err != nil {
		t.Fatal(err)
	}
	if again != accountID {
		t.Errorf("second UpsertAccount id = %d, want %d", again, accountID)
	}

	if _, err := s.GetMailbox(ctx, accountID, "INBOX"); !errors.Is(err, ErrNotFound) {
		t.Errorf("GetMailbox before creation: error = %v, want ErrNotFound", err)
	}

	mb, err := s.UpsertMailbox(ctx, accountID, "INBOX")
	if err != nil {
		t.Fatal(err)
	}
	if mb.UIDValidity != 0 || mb.LastUID != 0 || !mb.LastSyncedAt.IsZero() {
		t.Errorf("new mailbox = %+v, want zero sync state", mb)
	}

	// 4294967295 is the largest UID; it does not fit a signed 32-bit column.
	const maxUID = 4294967295
	if err := s.UpdateMailboxState(ctx, mb.ID, 77, maxUID); err != nil {
		t.Fatal(err)
	}

	// Upserting again must keep the sync state.
	got, err := s.UpsertMailbox(ctx, accountID, "INBOX")
	if err != nil {
		t.Fatal(err)
	}
	if got.ID != mb.ID || got.UIDValidity != 77 || got.LastUID != maxUID || got.LastSyncedAt.IsZero() {
		t.Errorf("mailbox after update = %+v, want id %d, uidvalidity 77, last_uid %d, synced", got, mb.ID, uint32(maxUID))
	}

	// Nor write the row: every sync upserts each mailbox. Postgres gives
	// each new version of a row a new xmin.
	version := func() string {
		var xmin string
		if err := s.pool.QueryRow(ctx, `SELECT xmin::text FROM mailboxes WHERE id = $1`, mb.ID).Scan(&xmin); err != nil {
			t.Fatal(err)
		}
		return xmin
	}
	before := version()
	if _, err := s.UpsertMailbox(ctx, accountID, "INBOX"); err != nil {
		t.Fatal(err)
	}
	if after := version(); after != before {
		t.Errorf("upserting an existing mailbox wrote its row (xmin %s, then %s)", before, after)
	}

	if err := s.UpdateMailboxState(ctx, 999999, 1, 1); !errors.Is(err, ErrNotFound) {
		t.Errorf("UpdateMailboxState of unknown mailbox: error = %v, want ErrNotFound", err)
	}
}

func TestSaveAndGetMessage(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	mailboxID := newTestMailbox(t, s)

	sent := time.Date(2026, 10, 20, 14, 3, 0, 0, time.FixedZone("", 2*3600))
	msg := &mail.Message{
		MessageID: "abc@example.com",
		Date:      sent,
		From:      []mail.Address{{Name: "Test User", Email: "test@example.com"}},
		To:        []mail.Address{{Email: "me@example.com"}, {Name: "Other", Email: "other@example.com"}},
		Subject:   "Congratulations, Zoë",
		TextBody:  "Hello",
		HTMLBody:  "<p>Hello</p>",
		Attachments: []mail.Attachment{
			{Filename: "a.pdf", ContentType: "application/pdf", Size: 100},
			{Filename: "logo.png", ContentType: "image/png", Size: 70, Inline: true, ContentID: "logo123"},
		},
	}
	raw := []byte("raw message bytes")

	inserted, err := s.SaveMessage(ctx, mailboxID, 42, raw, []string{"\\Seen", "\\Flagged"}, msg, ServerFacts{})
	if err != nil {
		t.Fatal(err)
	}
	if !inserted {
		t.Fatal("first SaveMessage inserted = false, want true")
	}

	list, err := s.ListMessages(ctx, mailboxID, 10, Cursor{})
	if err != nil || len(list) != 1 {
		t.Fatalf("ListMessages = %v, %v, want one message", list, err)
	}
	got, err := s.GetMessage(ctx, list[0].ID)
	if err != nil {
		t.Fatal(err)
	}

	if got.UID != 42 || got.MailboxID != mailboxID || got.MessageID != "abc@example.com" {
		t.Errorf("ids = uid %d, mailbox %d, message-id %q", got.UID, got.MailboxID, got.MessageID)
	}
	if want := (mail.Address{Name: "Test User", Email: "test@example.com"}); got.From != want {
		t.Errorf("From = %+v, want %+v", got.From, want)
	}
	if !list[0].HasAttachments || !got.HasAttachments {
		t.Errorf("HasAttachments = %t in list, %t in message, want true for a.pdf",
			list[0].HasAttachments, got.HasAttachments)
	}
	if !slices.Equal(got.To, msg.To) || !slices.Equal(list[0].To, msg.To) {
		t.Errorf("To = %+v in message, %+v in list, want %+v", got.To, list[0].To, msg.To)
	}
	if got.Cc == nil || len(got.Cc) != 0 {
		t.Errorf("Cc = %#v, want an empty, non-nil slice", got.Cc)
	}
	if got.Subject != "Congratulations, Zoë" || got.TextBody != "Hello" || got.HTMLBody != "<p>Hello</p>" {
		t.Errorf("subject/bodies = %q, %q, %q", got.Subject, got.TextBody, got.HTMLBody)
	}
	if !got.SentAt.Equal(sent) {
		t.Errorf("SentAt = %v, want %v", got.SentAt, sent)
	}
	if len(got.Flags) != 2 || got.Flags[0] != `\Seen` || got.Flags[1] != `\Flagged` {
		t.Errorf("Flags = %q, want [\\Seen \\Flagged]", got.Flags)
	}
	if got.Size != int64(len(raw)) {
		t.Errorf("Size = %d, want %d", got.Size, len(raw))
	}
	if len(got.Attachments) != 2 || got.Attachments[0] != msg.Attachments[0] || got.Attachments[1] != msg.Attachments[1] {
		t.Errorf("Attachments = %+v, want %+v", got.Attachments, msg.Attachments)
	}

	// Saving the same (mailbox, uid) again must be a no-op, also for attachments.
	inserted, err = s.SaveMessage(ctx, mailboxID, 42, raw, nil, msg, ServerFacts{})
	if err != nil {
		t.Fatal(err)
	}
	if inserted {
		t.Error("second SaveMessage inserted = true, want false")
	}
	var messages, attachments int
	if err := s.pool.QueryRow(ctx, `SELECT count(*) FROM messages`).Scan(&messages); err != nil {
		t.Fatal(err)
	}
	if err := s.pool.QueryRow(ctx, `SELECT count(*) FROM attachments`).Scan(&attachments); err != nil {
		t.Fatal(err)
	}
	if messages != 1 || attachments != 2 {
		t.Errorf("rows after duplicate save = %d messages, %d attachments, want 1 and 2", messages, attachments)
	}
}

func TestGetMessageNotFound(t *testing.T) {
	s := newTestStore(t)

	_, err := s.GetMessage(context.Background(), 12345)

	if !errors.Is(err, ErrNotFound) {
		t.Errorf("GetMessage error = %v, want ErrNotFound", err)
	}
}

func TestSaveMessageWithoutDateOrAddresses(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	mailboxID := newTestMailbox(t, s)

	// A bare message: nil slices and a zero Date must not hit NOT NULL columns.
	if _, err := s.SaveMessage(ctx, mailboxID, 1, []byte("x"), nil, &mail.Message{Subject: "bare"}, ServerFacts{}); err != nil {
		t.Fatal(err)
	}

	list, err := s.ListMessages(ctx, mailboxID, 10, Cursor{})
	if err != nil || len(list) != 1 {
		t.Fatalf("ListMessages = %v, %v, want one message", list, err)
	}
	if !list[0].SentAt.IsZero() {
		t.Errorf("SentAt = %v, want zero", list[0].SentAt)
	}
	if list[0].From != (mail.Address{}) {
		t.Errorf("From = %+v, want empty", list[0].From)
	}
}

func TestSaveMessageCleansText(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	mailboxID := newTestMailbox(t, s)

	// Postgres TEXT rejects NUL bytes and invalid UTF-8; the store must cope.
	msg := &mail.Message{
		Subject:  "nul\x00byte",
		TextBody: "bad \xff\xfe bytes",
	}
	if _, err := s.SaveMessage(ctx, mailboxID, 1, []byte("x"), nil, msg, ServerFacts{}); err != nil {
		t.Fatalf("SaveMessage with dirty text: %v", err)
	}

	list, err := s.ListMessages(ctx, mailboxID, 10, Cursor{})
	if err != nil || len(list) != 1 {
		t.Fatalf("ListMessages = %v, %v", list, err)
	}
	got, err := s.GetMessage(ctx, list[0].ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Subject != "nulbyte" {
		t.Errorf("Subject = %q, want %q", got.Subject, "nulbyte")
	}
	if !strings.Contains(got.TextBody, "�") {
		t.Errorf("TextBody = %q, want invalid bytes replaced with U+FFFD", got.TextBody)
	}
}

func TestSaveMessageUnknownMailbox(t *testing.T) {
	s := newTestStore(t)

	inserted, err := s.SaveMessage(context.Background(), 999999, 1, []byte("x"), nil, &mail.Message{}, ServerFacts{})

	if err == nil || inserted {
		t.Errorf("SaveMessage into unknown mailbox = %v, %v, want an error", inserted, err)
	}
}

func TestFlagsAndDeleteMessages(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	mailboxID := newTestMailbox(t, s)

	withAttachment := &mail.Message{Attachments: []mail.Attachment{{Filename: "a.pdf", ContentType: "application/pdf"}}}
	for uid := uint32(1); uid <= 3; uid++ {
		if _, err := s.SaveMessage(ctx, mailboxID, uid, []byte("x"), []string{`\Seen`}, withAttachment, ServerFacts{}); err != nil {
			t.Fatal(err)
		}
	}

	flags, err := s.MessageFlags(ctx, mailboxID)
	if err != nil {
		t.Fatal(err)
	}
	if len(flags) != 3 || len(flags[2]) != 1 || flags[2][0] != `\Seen` {
		t.Errorf("MessageFlags = %v, want 3 messages flagged \\Seen", flags)
	}

	if err := s.SetFlags(ctx, mailboxID, 2, nil); err != nil {
		t.Fatal(err)
	}
	flags, _ = s.MessageFlags(ctx, mailboxID)
	if f := flags[2]; f == nil || len(f) != 0 {
		t.Errorf("flags of uid 2 after SetFlags(nil) = %#v, want an empty, non-nil slice", f)
	}
	if len(flags[1]) != 1 {
		t.Errorf("flags of uid 1 = %v, want them untouched", flags[1])
	}
	if err := s.SetFlags(ctx, mailboxID, 99, nil); !errors.Is(err, ErrNotFound) {
		t.Errorf("SetFlags of unknown uid: error = %v, want ErrNotFound", err)
	}

	// uid 99 does not exist; only the two real ones count.
	n, err := s.DeleteMessages(ctx, mailboxID, []uint32{1, 3, 99})
	if err != nil {
		t.Fatal(err)
	}
	if n != 2 {
		t.Errorf("DeleteMessages = %d, want 2", n)
	}
	flags, _ = s.MessageFlags(ctx, mailboxID)
	if len(flags) != 1 {
		t.Errorf("messages left = %v, want only uid 2", flags)
	}
	var attachments int
	if err := s.pool.QueryRow(ctx, `SELECT count(*) FROM attachments`).Scan(&attachments); err != nil {
		t.Fatal(err)
	}
	if attachments != 1 {
		t.Errorf("attachments left = %d, want 1 (the others were deleted with their messages)", attachments)
	}

	if n, err := s.DeleteMessages(ctx, mailboxID, nil); err != nil || n != 0 {
		t.Errorf("DeleteMessages(nil) = %d, %v, want 0 and no error", n, err)
	}
}

func TestGetRaw(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	mailboxID := newTestMailbox(t, s)
	raw := []byte("Subject: raw\r\n\r\nexact bytes \x00\xff\r\n")
	if _, err := s.SaveMessage(ctx, mailboxID, 1, raw, nil, &mail.Message{}, ServerFacts{}); err != nil {
		t.Fatal(err)
	}
	list, err := s.ListMessages(ctx, mailboxID, 1, Cursor{})
	if err != nil || len(list) != 1 {
		t.Fatalf("ListMessages = %v, %v", list, err)
	}

	got, err := s.GetRaw(ctx, list[0].ID)
	if err != nil {
		t.Fatal(err)
	}

	if string(got) != string(raw) {
		t.Errorf("GetRaw = %q, want the exact original bytes %q", got, raw)
	}
	if _, err := s.GetRaw(ctx, 999999); !errors.Is(err, ErrNotFound) {
		t.Errorf("GetRaw of unknown id: error = %v, want ErrNotFound", err)
	}
}

func TestGetMessageRef(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	mailboxID := newTestMailbox(t, s)
	if err := s.UpdateMailboxState(ctx, mailboxID, 77, 5); err != nil {
		t.Fatal(err)
	}
	if _, err := s.SaveMessage(ctx, mailboxID, 5, []byte("x"), []string{`\Seen`}, &mail.Message{}, ServerFacts{}); err != nil {
		t.Fatal(err)
	}
	list, err := s.ListMessages(ctx, mailboxID, 1, Cursor{})
	if err != nil || len(list) != 1 {
		t.Fatalf("ListMessages = %v, %v", list, err)
	}

	ref, err := s.GetMessageRef(ctx, list[0].ID)
	if err != nil {
		t.Fatal(err)
	}

	if ref.Mailbox != "INBOX" || ref.MailboxID != mailboxID || ref.UID != 5 || ref.UIDValidity != 77 {
		t.Errorf("ref = %+v, want INBOX, uid 5, uidvalidity 77", ref)
	}
	mb, err := s.GetMailboxByID(ctx, ref.AccountID, mailboxID)
	if err != nil || mb.ID != mailboxID {
		t.Errorf("ref.AccountID = %d is not the account of the mailbox: %v", ref.AccountID, err)
	}
	if len(ref.Flags) != 1 || ref.Flags[0] != `\Seen` {
		t.Errorf("ref.Flags = %q", ref.Flags)
	}

	if _, err := s.GetMessageRef(ctx, 999999); !errors.Is(err, ErrNotFound) {
		t.Errorf("GetMessageRef of unknown id: error = %v, want ErrNotFound", err)
	}
}

func TestResetMailbox(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	mailboxID := newTestMailbox(t, s)

	accountID, err := s.UpsertAccount(ctx, "me@example.com", "imap.example.com")
	if err != nil {
		t.Fatal(err)
	}
	other, err := s.UpsertMailbox(ctx, accountID, "Sent")
	if err != nil {
		t.Fatal(err)
	}

	withAttachment := &mail.Message{Attachments: []mail.Attachment{{Filename: "a.pdf", ContentType: "application/pdf"}}}
	for _, target := range []int64{mailboxID, other.ID} {
		if _, err := s.SaveMessage(ctx, target, 1, []byte("x"), nil, withAttachment, ServerFacts{}); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.UpdateMailboxState(ctx, mailboxID, 77, 1); err != nil {
		t.Fatal(err)
	}
	// What the server said at the start of a sync, kept until the next.
	// HIGHESTMODSEQ values are large: Gmail's have 7 digits and more.
	seen := ServerState{UIDNext: 2, Messages: 1, ModSeq: 1 << 40}
	if err := s.SetServerState(ctx, mailboxID, seen); err != nil {
		t.Fatal(err)
	}
	if mb, err := s.GetMailbox(ctx, accountID, "INBOX"); err != nil || mb.Seen != seen {
		t.Errorf("Seen = %+v, %v; want %+v", mb.Seen, err, seen)
	}

	if err := s.ResetMailbox(ctx, mailboxID, 99); err != nil {
		t.Fatal(err)
	}

	mb, err := s.GetMailbox(ctx, accountID, "INBOX")
	if err != nil {
		t.Fatal(err)
	}
	if mb.UIDValidity != 99 || mb.LastUID != 0 || !mb.LastSyncedAt.IsZero() || mb.Seen != (ServerState{}) {
		t.Errorf("mailbox after reset = %+v, want uidvalidity 99, last_uid 0, never synced, nothing seen", mb)
	}

	// The reset mailbox lost its messages and attachments; the other one did not.
	count := func(query string, args ...any) int {
		t.Helper()
		var n int
		if err := s.pool.QueryRow(ctx, query, args...).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	if n := count(`SELECT count(*) FROM messages WHERE mailbox_id = $1`, mailboxID); n != 0 {
		t.Errorf("messages left in reset mailbox = %d, want 0", n)
	}
	if n := count(`SELECT count(*) FROM messages WHERE mailbox_id = $1`, other.ID); n != 1 {
		t.Errorf("messages in other mailbox = %d, want 1", n)
	}
	if n := count(`SELECT count(*) FROM attachments`); n != 1 {
		t.Errorf("attachments left = %d, want 1 (only the other mailbox's)", n)
	}

	if err := s.ResetMailbox(ctx, 999999, 1); !errors.Is(err, ErrNotFound) {
		t.Errorf("ResetMailbox of unknown mailbox: error = %v, want ErrNotFound", err)
	}
}

func TestListMessages(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	mailboxID := newTestMailbox(t, s)

	day := func(d int) time.Time { return time.Date(2026, 10, d, 12, 0, 0, 0, time.UTC) }
	save := func(uid uint32, date time.Time, attachments ...mail.Attachment) {
		t.Helper()
		msg := &mail.Message{Subject: "uid", Date: date, Attachments: attachments}
		if _, err := s.SaveMessage(ctx, mailboxID, uid, []byte("x"), nil, msg, ServerFacts{}); err != nil {
			t.Fatal(err)
		}
	}
	// Saved out of order on purpose, so ids (1..6, in saving order) differ from
	// the date order. uid 3 and 6 share a date; uid 4 and 5 have none.
	save(1, day(10), mail.Attachment{Filename: "a.pdf"})
	save(2, day(30), mail.Attachment{Filename: "logo.png", Inline: true})
	save(3, day(20))
	save(4, time.Time{})
	save(5, time.Time{})
	save(6, day(20))

	uids := func(list []MessageSummary) []uint32 {
		var out []uint32
		for _, ms := range list {
			out = append(out, ms.UID)
		}
		return out
	}
	page := func(limit int, after Cursor, want ...uint32) []MessageSummary {
		t.Helper()
		list, err := s.ListMessages(ctx, mailboxID, limit, after)
		if err != nil {
			t.Fatal(err)
		}
		if got := uids(list); !slices.Equal(got, want) {
			t.Fatalf("ListMessages(limit %d, after %+v) uids = %v, want %v", limit, after, got, want)
		}
		return list
	}

	// Newest first; the same date sorted by id, newest id first; undated last.
	all := page(10, Cursor{}, 2, 6, 3, 1, 5, 4)

	// Only real attachments count, not inline parts such as a logo.
	for _, m := range all {
		if want := m.UID == 1; m.HasAttachments != want {
			t.Errorf("uid %d HasAttachments = %t, want %t", m.UID, m.HasAttachments, want)
		}
	}

	// Page by page, each continuing after the last message of the one before.
	// The cut between page 1 and 2 falls between two messages of the same
	// date, and the one between 2 and 3 between dated and undated mail.
	p1 := page(2, Cursor{}, 2, 6)
	save(7, day(31)) // new mail arrives while the user reads page 1
	p2 := page(2, p1[len(p1)-1].Cursor(), 3, 1)
	p3 := page(2, p2[len(p2)-1].Cursor(), 5, 4)
	page(2, p3[len(p3)-1].Cursor()) // nothing after the last message

	if list, err := s.ListMessages(ctx, mailboxID+1, 10, Cursor{}); err != nil || len(list) != 0 {
		t.Errorf("ListMessages of another mailbox = %v, %v, want none", list, err)
	}
	if _, err := s.ListMessages(ctx, mailboxID, 0, Cursor{}); err == nil {
		t.Error("ListMessages with limit 0: error = nil, want an error")
	}
}

func TestGetMailboxByID(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	inboxID := newTestMailbox(t, s)
	accountID, err := s.UpsertAccount(ctx, "me@example.com", "imap.example.com")
	if err != nil {
		t.Fatal(err)
	}
	otherAccount, err := s.UpsertAccount(ctx, "other@example.com", "imap.example.com")
	if err != nil {
		t.Fatal(err)
	}

	mb, err := s.GetMailboxByID(ctx, accountID, inboxID)
	if err != nil || mb.Name != "INBOX" {
		t.Errorf("GetMailboxByID(own INBOX) = %+v, %v, want INBOX", mb, err)
	}
	if _, err := s.GetMailboxByID(ctx, otherAccount, inboxID); !errors.Is(err, ErrNotFound) {
		t.Errorf("GetMailboxByID(other account) error = %v, want ErrNotFound", err)
	}
	if _, err := s.GetMailboxByID(ctx, accountID, inboxID+100); !errors.Is(err, ErrNotFound) {
		t.Errorf("GetMailboxByID(unknown id) error = %v, want ErrNotFound", err)
	}
}

func TestListMailboxes(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	inboxID := newTestMailbox(t, s)

	// Same email as in newTestMailbox, so this returns the existing account.
	accountID, err := s.UpsertAccount(ctx, "me@example.com", "imap.example.com")
	if err != nil {
		t.Fatal(err)
	}

	// Created out of order, to check that INBOX comes first and the rest by name.
	for _, name := range []string{"Work", "Archive"} {
		if _, err := s.UpsertMailbox(ctx, accountID, name); err != nil {
			t.Fatal(err)
		}
	}
	// A mailbox of another account must not show up.
	otherAccount, err := s.UpsertAccount(ctx, "other@example.com", "imap.example.com")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.UpsertMailbox(ctx, otherAccount, "Other"); err != nil {
		t.Fatal(err)
	}

	// INBOX: three messages, one of them read.
	for uid, flags := range map[uint32][]string{1: {`\Seen`}, 2: nil, 3: {`\Flagged`}} {
		if _, err := s.SaveMessage(ctx, inboxID, uid, []byte("x"), flags, &mail.Message{}, ServerFacts{}); err != nil {
			t.Fatal(err)
		}
	}

	list, err := s.ListMailboxes(ctx, accountID)
	if err != nil {
		t.Fatal(err)
	}

	type row struct {
		name          string
		total, unread int
	}
	var got []row
	for _, m := range list {
		got = append(got, row{m.Name, m.Total, m.Unread})
	}
	want := []row{{"INBOX", 3, 2}, {"Archive", 0, 0}, {"Work", 0, 0}}
	if !slices.Equal(got, want) {
		t.Errorf("ListMailboxes = %+v, want %+v", got, want)
	}

	none, err := s.ListMailboxes(ctx, accountID+100)
	if err != nil || len(none) != 0 {
		t.Errorf("ListMailboxes of an unknown account = %v, %v, want none", none, err)
	}
}

func TestParseAddrStringReversesString(t *testing.T) {
	tests := []mail.Address{
		{Email: "me@example.com"},
		{Name: "Jane Smith", Email: "jane@example.com"},
		{Name: "Doe, John", Email: "john@example.com"}, // a comma would confuse a real parser
		{Name: "Team <Support>", Email: "help@example.com"},
		{Name: "No Address"},
	}
	for _, want := range tests {
		if got := parseAddrString(want.String()); got != want {
			t.Errorf("parseAddrString(%q) = %+v, want %+v", want.String(), got, want)
		}
	}
}

func TestLockSync(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()

	unlock, err := s.LockSync(ctx, 1)
	if err != nil {
		t.Fatal(err)
	}

	// The same account cannot be locked twice...
	if _, err := s.LockSync(ctx, 1); !errors.Is(err, ErrLocked) {
		t.Errorf("second LockSync of account 1: error = %v, want ErrLocked", err)
	}
	// ...another account can.
	unlock2, err := s.LockSync(ctx, 2)
	if err != nil {
		t.Errorf("LockSync of account 2 while 1 is locked: %v", err)
	} else {
		unlock2()
	}

	// After unlock the lock can be taken again.
	unlock()
	unlock3, err := s.LockSync(ctx, 1)
	if err != nil {
		t.Fatalf("LockSync after unlock: %v", err)
	}
	unlock3()
}

// TestLockSyncManyAccounts syncs more accounts at once than the pool has
// connections: the locks must leave the queries theirs, those of the syncs
// themselves and of the web interface.
func TestLockSyncManyAccounts(t *testing.T) {
	s := newTestStore(t)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	for id := range int64(3 * maxConns) {
		unlock, err := s.LockSync(ctx, id+1)
		if err != nil {
			t.Fatalf("LockSync of account %d with %d others locked: %v", id+1, id, err)
		}
		defer unlock()
		if _, err := s.ListAccounts(ctx); err != nil {
			t.Fatalf("query with %d accounts locked: %v", id+1, err)
		}
	}
}

// newOtherProcess opens a second store on the same database. Its locks are
// on another session, as those of another process are.
func newOtherProcess(t *testing.T, s *Store) *Store {
	t.Helper()
	other, err := New(context.Background(), s.pool.Config().ConnString())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(other.Close)
	return other
}

func TestLockSyncOtherProcess(t *testing.T) {
	s := newTestStore(t)
	other := newOtherProcess(t, s)
	ctx := context.Background()

	unlock1, err := s.LockSync(ctx, 1)
	if err != nil {
		t.Fatal(err)
	}
	unlock2, err := s.LockSync(ctx, 2)
	if err != nil {
		t.Fatal(err)
	}
	for id := range int64(2) {
		if _, err := other.LockSync(ctx, id+1); !errors.Is(err, ErrLocked) {
			t.Errorf("account %d locked by another process: error = %v, want ErrLocked", id+1, err)
		}
	}

	// Both locks are on one connection; giving one back keeps the other.
	unlock2()
	if unlock, err := other.LockSync(ctx, 2); err != nil {
		t.Errorf("account 2 after the other process unlocked it: %v", err)
	} else {
		unlock()
	}
	if _, err := other.LockSync(ctx, 1); !errors.Is(err, ErrLocked) {
		t.Errorf("account 1 after the other process unlocked 2: error = %v, want ErrLocked", err)
	}

	unlock1()
	if unlock, err := other.LockSync(ctx, 1); err != nil {
		t.Errorf("account 1 after the other process unlocked it: %v", err)
	} else {
		unlock()
	}
	if s.locks.conn != nil || other.locks.conn != nil {
		t.Error("a connection for locks is open with no lock held")
	}
}

// TestLockSyncLostConnection cuts the connection of the locks, as the system
// does when a program dies.
func TestLockSyncLostConnection(t *testing.T) {
	s := newTestStore(t)
	other := newOtherProcess(t, s)
	ctx := context.Background()

	unlock, err := s.LockSync(ctx, 1)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.locks.conn.PgConn().Conn().Close(); err != nil {
		t.Fatal(err)
	}

	// No lock is left behind, once Postgres has noticed.
	deadline := time.Now().Add(5 * time.Second)
	for {
		unlock, err := other.LockSync(ctx, 1)
		if err == nil {
			unlock()
			break
		}
		if !errors.Is(err, ErrLocked) || time.Now().After(deadline) {
			t.Fatalf("account 1 after the process that locked it died: %v", err)
		}
		time.Sleep(10 * time.Millisecond)
	}

	// Should the program live on, its own second sync is still kept out, and
	// after the sync that lost its lock everything is as before.
	if _, err := s.LockSync(ctx, 1); !errors.Is(err, ErrLocked) {
		t.Errorf("second LockSync after losing the connection: error = %v, want ErrLocked", err)
	}
	unlock()
	unlock, err = s.LockSync(ctx, 1)
	if err != nil {
		t.Fatalf("LockSync after losing the connection and unlocking: %v", err)
	}
	defer unlock()
	if _, err := other.LockSync(ctx, 1); !errors.Is(err, ErrLocked) {
		t.Errorf("account locked anew by another process: error = %v, want ErrLocked", err)
	}
}

// TestLockSyncAtOnce has two processes sync the same few accounts from many
// goroutines, and checks that no account is ever synced twice at a time.
func TestLockSyncAtOnce(t *testing.T) {
	s := newTestStore(t)
	stores := []*Store{s, newOtherProcess(t, s)}
	ctx := context.Background()

	const accounts = 3
	var syncing [accounts]atomic.Int32
	var locked atomic.Int32
	var wg sync.WaitGroup
	for i := range 24 {
		wg.Go(func() {
			for n := range 20 {
				id := (i + n) % accounts
				unlock, err := stores[i%2].LockSync(ctx, int64(id+1))
				if errors.Is(err, ErrLocked) {
					continue
				}
				if err != nil {
					t.Errorf("LockSync: %v", err)
					return
				}
				locked.Add(1)
				if syncing[id].Add(1) != 1 {
					t.Errorf("account %d is synced twice at a time", id+1)
				}
				time.Sleep(time.Millisecond)
				syncing[id].Add(-1)
				unlock()
			}
		})
	}
	wg.Wait()
	if locked.Load() == 0 {
		t.Error("no sync got a lock")
	}
}

func TestUsers(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()

	if n, err := s.CountUsers(ctx); err != nil || n != 0 {
		t.Fatalf("CountUsers on an empty database = %d, %v", n, err)
	}

	created, err := s.SetPassword(ctx, "  Jane ", "hash-1")
	if err != nil || !created {
		t.Fatalf("first SetPassword = %t, %v; want the user created", created, err)
	}
	created, err = s.SetPassword(ctx, "JANE", "hash-2") // same user, other spelling
	if err != nil || created {
		t.Fatalf("second SetPassword = %t, %v; want the password changed, no new user", created, err)
	}

	u, err := s.GetUser(ctx, "jane")
	if err != nil {
		t.Fatal(err)
	}
	if u.Username != "jane" || u.PasswordHash != "hash-2" {
		t.Errorf("GetUser = %+v, want jane with the new hash", u)
	}
	if n, _ := s.CountUsers(ctx); n != 1 {
		t.Errorf("CountUsers = %d, want 1", n)
	}
	if _, err := s.GetUser(ctx, "john"); !errors.Is(err, ErrNotFound) {
		t.Errorf("GetUser of a stranger: error = %v, want ErrNotFound", err)
	}
}

func TestCreateFirstUser(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()

	u, err := s.CreateFirstUser(ctx, " Jane ", "hash-1")
	if err != nil {
		t.Fatal(err)
	}
	if u.ID == 0 || u.Username != "jane" || u.PasswordHash != "hash-1" {
		t.Errorf("CreateFirstUser = %+v, want jane with an id", u)
	}

	// A second one is refused, under another name and under the same.
	for _, name := range []string{"john", "jane"} {
		if _, err := s.CreateFirstUser(ctx, name, "hash-2"); !errors.Is(err, ErrUsersExist) {
			t.Errorf("CreateFirstUser(%q) with a user already: error = %v, want ErrUsersExist", name, err)
		}
	}
	if got, _ := s.GetUser(ctx, "jane"); got.PasswordHash != "hash-1" {
		t.Errorf("jane's hash = %q, the refused call changed it", got.PasswordHash)
	}
	if n, _ := s.CountUsers(ctx); n != 1 {
		t.Errorf("CountUsers = %d, want 1", n)
	}
}

// TestCreateFirstUserAtOnce starts many setups at the same moment: the lock
// lets exactly one through.
func TestCreateFirstUserAtOnce(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()

	// The pool opens connections when they are needed, and opening one takes
	// milliseconds: the setups would come one after the other and never
	// meet. So first every connection is opened, by queries that wait
	// together, and then all setups start on one signal.
	const n = maxConns
	var warm sync.WaitGroup
	for range n {
		warm.Go(func() { _, _ = s.pool.Exec(ctx, `SELECT pg_sleep(0.05)`) })
	}
	warm.Wait()

	start := make(chan struct{})
	errs := make(chan error, n)
	for i := range n {
		go func() {
			<-start
			_, err := s.CreateFirstUser(ctx, fmt.Sprintf("user%d", i), "hash")
			errs <- err
		}()
	}
	close(start)
	created := 0
	for range n {
		switch err := <-errs; {
		case err == nil:
			created++
		case !errors.Is(err, ErrUsersExist):
			t.Errorf("unexpected error: %v", err)
		}
	}
	if created != 1 {
		t.Errorf("%d setups succeeded, want exactly 1", created)
	}
	if c, _ := s.CountUsers(ctx); c != 1 {
		t.Errorf("CountUsers = %d, want 1", c)
	}
}

func TestSessions(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	if _, err := s.SetPassword(ctx, "jane", "hash"); err != nil {
		t.Fatal(err)
	}
	jane, err := s.GetUser(ctx, "jane")
	if err != nil {
		t.Fatal(err)
	}

	live, expired := []byte("live-token-hash"), []byte("expired-token-hash")
	if err := s.CreateSession(ctx, live, jane.ID, time.Now().Add(time.Hour), "Firefox"); err != nil {
		t.Fatal(err)
	}
	if err := s.CreateSession(ctx, expired, jane.ID, time.Now().Add(-time.Minute), "old phone"); err != nil {
		t.Fatal(err)
	}

	got, err := s.GetSession(ctx, live)
	if err != nil || got.Username != "jane" || got.UserID != jane.ID {
		t.Errorf("GetSession(live) = %+v, %v", got, err)
	}
	if _, err := s.GetSession(ctx, expired); !errors.Is(err, ErrNotFound) {
		t.Errorf("GetSession(expired) error = %v, want ErrNotFound", err)
	}
	if _, err := s.GetSession(ctx, []byte("unknown")); !errors.Is(err, ErrNotFound) {
		t.Errorf("GetSession(unknown) error = %v, want ErrNotFound", err)
	}

	later := time.Now().Add(48 * time.Hour).Truncate(time.Microsecond)
	if err := s.ExtendSession(ctx, live, later); err != nil {
		t.Fatal(err)
	}
	if got, _ := s.GetSession(ctx, live); !got.ExpiresAt.Equal(later) {
		t.Errorf("ExpiresAt after extending = %v, want %v", got.ExpiresAt, later)
	}

	if n, err := s.DeleteExpiredSessions(ctx); err != nil || n != 1 {
		t.Errorf("DeleteExpiredSessions = %d, %v; want the one expired", n, err)
	}
	if err := s.DeleteSession(ctx, live); err != nil {
		t.Fatal(err)
	}
	if _, err := s.GetSession(ctx, live); !errors.Is(err, ErrNotFound) {
		t.Errorf("GetSession after logout: error = %v, want ErrNotFound", err)
	}

	// A password change logs out every device.
	for _, h := range [][]byte{[]byte("phone"), []byte("laptop")} {
		if err := s.CreateSession(ctx, h, jane.ID, time.Now().Add(time.Hour), ""); err != nil {
			t.Fatal(err)
		}
	}
	if n, err := s.DeleteUserSessions(ctx, "JANE"); err != nil || n != 2 {
		t.Errorf("DeleteUserSessions = %d, %v; want 2", n, err)
	}
}

func TestMailboxRole(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	accountID, err := s.UpsertAccount(ctx, "me@example.com", "imap.example.com")
	if err != nil {
		t.Fatal(err)
	}
	mb, err := s.UpsertMailbox(ctx, accountID, "[Gmail]/Spam")
	if err != nil {
		t.Fatal(err)
	}
	if mb.Role != "" {
		t.Errorf("new mailbox role = %q, want empty", mb.Role)
	}
	if err := s.SetMailboxRole(ctx, accountID, "[Gmail]/Spam", "junk"); err != nil {
		t.Fatal(err)
	}
	got, err := s.GetMailbox(ctx, accountID, "[Gmail]/Spam")
	if err != nil || got.Role != "junk" {
		t.Errorf("GetMailbox after SetMailboxRole = %+v, %v; want role junk", got, err)
	}
	list, err := s.ListMailboxes(ctx, accountID)
	if err != nil || len(list) != 1 || list[0].Role != "junk" {
		t.Errorf("ListMailboxes = %+v, %v; want the role", list, err)
	}
}

func TestHistoryAndOldestUID(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	mailboxID := newTestMailbox(t, s)

	if uid, err := s.OldestUID(ctx, mailboxID); err != nil || uid != 0 {
		t.Errorf("OldestUID of an empty mailbox = %d, %v; want 0", uid, err)
	}
	for _, uid := range []uint32{700, 512, 640} {
		if _, err := s.SaveMessage(ctx, mailboxID, uid, []byte("x"), nil, &mail.Message{}, ServerFacts{}); err != nil {
			t.Fatal(err)
		}
	}
	if uid, err := s.OldestUID(ctx, mailboxID); err != nil || uid != 512 {
		t.Errorf("OldestUID = %d, %v; want 512", uid, err)
	}

	accountID, _ := s.UpsertAccount(ctx, "me@example.com", "imap.example.com")
	if mb, _ := s.GetMailbox(ctx, accountID, "INBOX"); mb.HistoryComplete {
		t.Error("a new mailbox is already complete")
	}
	if err := s.SetHistoryComplete(ctx, mailboxID); err != nil {
		t.Fatal(err)
	}
	if mb, _ := s.GetMailbox(ctx, accountID, "INBOX"); !mb.HistoryComplete {
		t.Error("HistoryComplete not stored")
	}
	// A renumbered mailbox starts over, so its history is no longer complete.
	if err := s.ResetMailbox(ctx, mailboxID, 99); err != nil {
		t.Fatal(err)
	}
	if mb, _ := s.GetMailbox(ctx, accountID, "INBOX"); mb.HistoryComplete {
		t.Error("HistoryComplete survived ResetMailbox")
	}
}

func TestAttachmentOnServer(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	mailboxID := newTestMailbox(t, s)
	msg := &mail.Message{Attachments: []mail.Attachment{
		{Filename: "logo.png", ContentType: "image/png", Size: 70, Inline: true},
		{Filename: "video.mp4", ContentType: "video/mp4", Size: 17_000_000,
			OnServer: &mail.ServerPart{Part: "2", Encoding: "base64"}},
	}}
	if _, err := s.SaveMessage(ctx, mailboxID, 1, []byte("raw"), nil, msg, ServerFacts{}); err != nil {
		t.Fatal(err)
	}
	list, err := s.ListMessages(ctx, mailboxID, 1, Cursor{})
	if err != nil || len(list) != 1 {
		t.Fatalf("ListMessages = %v, %v", list, err)
	}
	id := list[0].ID

	got, err := s.GetMessage(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	if got.Attachments[0].OnServer != nil {
		t.Errorf("logo: on server %+v, want nil", got.Attachments[0].OnServer)
	}
	if got.Size != 3+17_000_000 {
		t.Errorf("size = %d, want the 3 raw bytes plus the video left on the server", got.Size)
	}
	want := mail.ServerPart{Part: "2", Encoding: "base64"}
	if sp := got.Attachments[1].OnServer; sp == nil || *sp != want {
		t.Errorf("video: on server %+v, want %+v", sp, want)
	}

	// Not fetched yet.
	if content, err := s.AttachmentContent(ctx, id, 1); err != nil || content != nil {
		t.Errorf("AttachmentContent before fetching = %q, %v; want nil, nil", content, err)
	}

	video := []byte("the video, 26 bytes long..")
	if err := s.SetAttachmentContent(ctx, id, 1, video); err != nil {
		t.Fatal(err)
	}
	if content, err := s.AttachmentContent(ctx, id, 1); err != nil || string(content) != string(video) {
		t.Errorf("AttachmentContent = %q, %v; want the video", content, err)
	}
	got, _ = s.GetMessage(ctx, id)
	if a := got.Attachments[1]; !a.OnServer.Fetched || a.Size != int64(len(video)) {
		t.Errorf("after fetching: %+v (on server %+v); want Fetched and the real size", a, a.OnServer)
	}

	if _, err := s.AttachmentContent(ctx, id, 7); !errors.Is(err, ErrNotFound) {
		t.Errorf("AttachmentContent of a missing attachment: error = %v, want ErrNotFound", err)
	}
	if err := s.SetAttachmentContent(ctx, id, 7, video); !errors.Is(err, ErrNotFound) {
		t.Errorf("SetAttachmentContent of a missing attachment: error = %v, want ErrNotFound", err)
	}
}
