package api

import (
	"bytes"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/vedranw/homemail/internal/mail"
	"github.com/vedranw/homemail/internal/store"
)

// askingMessage is a message whose sender asks for a read receipt.
func askingMessage() *store.StoredMessage {
	msg := testMessage()
	msg.ReceiptTo = "jane@example.com"
	return msg
}

func getReceipt(t *testing.T, db *fakeStore) *receiptDTO {
	t.Helper()
	rec := serve(t, db, http.MethodGet, "/api/messages/5")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d; body %s", rec.Code, rec.Body)
	}
	return decodeJSON[messageDTO](t, rec.Body.String()).Receipt
}

func TestGetMessageAsksForReceipt(t *testing.T) {
	if got := getReceipt(t, &fakeStore{message: testMessage()}); got != nil {
		t.Errorf("receipt = %+v for a message that does not ask, want none", got)
	}
	if got := getReceipt(t, &fakeStore{message: askingMessage()}); got == nil || got.Ask != "jane@example.com" {
		t.Errorf("receipt = %+v, want to ask about jane@example.com", got)
	}
	if got := getReceipt(t, &fakeStore{message: askingMessage(), answers: map[string]bool{"abc@example.com": false}}); got != nil {
		t.Errorf("receipt = %+v after an answer, want none", got)
	}
	for _, role := range []string{"junk", "trash"} {
		if got := getReceipt(t, &fakeStore{message: askingMessage(), mailRole: role}); got != nil {
			t.Errorf("receipt = %+v in %s, want none: spam uses it to check addresses", got, role)
		}
	}
}

func TestGetMessageReadBy(t *testing.T) {
	msg := testMessage()
	msg.From = testSelf
	msg.ReceiptTo = testSelf.Email
	at := time.Date(2026, 12, 6, 14, 32, 0, 0, time.UTC)
	db := &fakeStore{message: msg, readBy: []store.ReadReceipt{{Reader: "john@example.org", ReadAt: at}}}

	got := getReceipt(t, db)

	if got == nil || !got.Requested || got.Ask != "" || len(got.ReadBy) != 1 ||
		got.ReadBy[0].Reader != "john@example.org" || !got.ReadBy[0].ReadAt.Equal(at) {
		t.Errorf("receipt = %+v, want requested and read by john@example.org", got)
	}

	// Sent asking, nothing back yet.
	db.readBy = nil
	if got := getReceipt(t, db); got == nil || !got.Requested || got.ReadBy != nil {
		t.Errorf("receipt = %+v, want requested, not read", got)
	}
}

func postReceipt(t *testing.T, db *fakeStore, m *fakeMailer, body string) *httptest.ResponseRecorder {
	t.Helper()
	return doWithMailer(t, db, nil, m, newRequest(http.MethodPost, "/api/messages/5/receipt", body))
}

func TestSendReceipt(t *testing.T) {
	db := &fakeStore{message: askingMessage()}
	m := &fakeMailer{}

	rec := postReceipt(t, db, m, `{"send":true}`)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d; body %s", rec.Code, rec.Body)
	}
	if !m.sent || m.from != testSelf.Email || len(m.to) != 1 || m.to[0] != "jane@example.com" {
		t.Fatalf("sent %t from %q to %v, want from me to jane@example.com", m.sent, m.from, m.to)
	}
	sent, err := mail.Parse(bytes.NewReader([]byte(m.raw)))
	if err != nil || sent.Receipt == nil || sent.Receipt.OriginalMessageID != "abc@example.com" || sent.Receipt.Disposition != "displayed" {
		t.Errorf("the receipt does not name the message as displayed: %v\n%s", err, m.raw)
	}
	if sent, ok := db.answers["abc@example.com"]; !ok || !sent {
		t.Errorf("answers = %v, want abc@example.com sent", db.answers)
	}

	// Once only.
	rec = postReceipt(t, db, m, `{"send":true}`)
	if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "receipt_answered") || m.calls != 1 {
		t.Errorf("second answer: status %d, %d mails; want 409 receipt_answered and one mail\n%s", rec.Code, m.calls, rec.Body)
	}
}

func TestDeclineReceipt(t *testing.T) {
	db := &fakeStore{message: askingMessage()}
	m := &fakeMailer{}

	rec := postReceipt(t, db, m, `{"send":false}`)

	if rec.Code != http.StatusOK || m.calls != 0 {
		t.Errorf("status %d, %d mails; want 200 and nothing sent", rec.Code, m.calls)
	}
	if sent, ok := db.answers["abc@example.com"]; !ok || sent {
		t.Errorf("answers = %v, want abc@example.com declined", db.answers)
	}
}

func TestSendReceiptFails(t *testing.T) {
	db := &fakeStore{message: askingMessage()}
	m := &fakeMailer{err: errors.New("554 no")}

	rec := postReceipt(t, db, m, `{"send":true}`)

	if rec.Code != http.StatusBadGateway {
		t.Errorf("status = %d, want 502", rec.Code)
	}
	if _, ok := db.answers["abc@example.com"]; ok || len(db.forgot) != 1 {
		t.Errorf("answers %v, forgot %v; want the answer taken back, to try again", db.answers, db.forgot)
	}
}

func TestReceiptWithoutRequest(t *testing.T) {
	for name, db := range map[string]*fakeStore{
		"does not ask": {message: testMessage()},
		"in spam":      {message: askingMessage(), mailRole: "junk"},
	} {
		t.Run(name, func(t *testing.T) {
			m := &fakeMailer{}
			rec := postReceipt(t, db, m, `{"send":true}`)
			if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "no_receipt_request") || m.calls != 0 {
				t.Errorf("status %d, %d mails; want 409 no_receipt_request and nothing sent\n%s", rec.Code, m.calls, rec.Body)
			}
		})
	}
}

func TestSendAsksForReceipt(t *testing.T) {
	m := &fakeMailer{}
	rec := doWithMailer(t, &fakeStore{}, nil, m, newRequest(http.MethodPost, "/api/send",
		`{"to":"john@example.org","subject":"Lunch","body":"Tomorrow?","read_receipt":true}`))

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d; body %s", rec.Code, rec.Body)
	}
	if !strings.Contains(m.raw, "Disposition-Notification-To: <me@example.com>") {
		t.Errorf("the message does not ask for a receipt:\n%s", m.raw)
	}
}
