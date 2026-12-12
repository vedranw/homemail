package compose

import (
	"strings"
	"testing"
	"time"

	"github.com/vedranw/homemail/internal/mail"
)

func TestBuildAsksForReceipt(t *testing.T) {
	d := baseDraft()
	if got := parse(t, mustBuild(t, d)); got.ReceiptTo != "" {
		t.Errorf("ReceiptTo = %q without asking, want none", got.ReceiptTo)
	}

	d.ReadReceipt = true
	if got := parse(t, mustBuild(t, d)); got.ReceiptTo != d.From.Email {
		t.Errorf("ReceiptTo = %q, want the sender %q", got.ReceiptTo, d.From.Email)
	}
}

func mustBuild(t *testing.T, d Draft) []byte {
	t.Helper()
	raw, err := Build(d, now)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func TestBuildReceipt(t *testing.T) {
	r := ReceiptDraft{
		From:              mail.Address{Name: "John Doe", Email: "john@example.org"},
		To:                "jane@example.com",
		OriginalMessageID: "lunch-1@example.com",
		OriginalSubject:   "Lunch at the café?",
		OriginalDate:      time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC),
		Program:           "HomeMail 0.3.0",
	}
	raw, err := BuildReceipt(r, now)
	if err != nil {
		t.Fatal(err)
	}
	got := parse(t, raw)

	if got.Receipt == nil {
		t.Fatalf("no receipt in the message:\n%s", raw)
	}
	want := mail.Receipt{OriginalMessageID: "lunch-1@example.com", Disposition: "displayed", Recipient: "john@example.org"}
	if *got.Receipt != want {
		t.Errorf("Receipt = %+v, want %+v", *got.Receipt, want)
	}
	if got.Subject != "Read: Lunch at the café?" || len(got.To) != 1 || got.To[0].Email != "jane@example.com" {
		t.Errorf("Subject %q, To %v; want Read: and the asker", got.Subject, got.To)
	}
	if got.InReplyTo != "lunch-1@example.com" {
		t.Errorf("InReplyTo = %q, want the original", got.InReplyTo)
	}
	if !strings.Contains(got.TextBody, "read receipt") || !strings.Contains(got.TextBody, "Lunch at the café?") {
		t.Errorf("TextBody = %q, want a sentence about the message", got.TextBody)
	}
	if !strings.Contains(string(raw), "report-type=disposition-notification") {
		t.Errorf("not a disposition report:\n%s", raw)
	}
}

func TestBuildReceiptRejectsInjection(t *testing.T) {
	raw, err := BuildReceipt(ReceiptDraft{
		From:              mail.Address{Email: "john@example.org"},
		To:                "jane@example.com",
		OriginalMessageID: "x@example.com>\r\nBcc: evil@example.org",
		OriginalSubject:   "Hi\r\nBcc: evil@example.org",
		Program:           "HomeMail",
	}, now)
	if err != nil {
		t.Fatal(err)
	}
	for _, line := range strings.Split(string(raw), "\r\n") {
		if strings.HasPrefix(strings.ToLower(line), "bcc:") {
			t.Errorf("an injected header got through: %q", line)
		}
	}
}

func TestBuildReceiptNeedsTheMessage(t *testing.T) {
	if _, err := BuildReceipt(ReceiptDraft{From: mail.Address{Email: "john@example.org"}, To: "jane@example.com"}, now); err == nil {
		t.Error("BuildReceipt() without the original's id: error = nil, want one")
	}
}
