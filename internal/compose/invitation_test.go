package compose

import (
	"bytes"
	"strings"
	"testing"

	"github.com/vedranw/homemail/internal/mail"
)

func TestBuildAnswer(t *testing.T) {
	reply := []byte("BEGIN:VCALENDAR\r\nMETHOD:REPLY\r\nBEGIN:VEVENT\r\nUID:4vq2@google.com\r\nEND:VEVENT\r\nEND:VCALENDAR\r\n")
	d := AnswerDraft{
		From:      mail.Address{Name: "John Doe", Email: "john@example.org"},
		To:        mail.Address{Name: "Ana", Email: "ana@example.com"},
		Answer:    "tentative",
		Title:     "Team lunch",
		Calendar:  reply,
		InReplyTo: "<invite-1@google.com>",
	}
	raw, err := BuildAnswer(d, now)
	if err != nil {
		t.Fatal(err)
	}
	got := parse(t, raw)
	if got.Subject != "Tentatively accepted: Team lunch" || len(got.To) != 1 || got.To[0].Email != "ana@example.com" ||
		len(got.From) != 1 || got.From[0].Email != "john@example.org" || got.InReplyTo != "invite-1@google.com" {
		t.Errorf("Subject %q, From %v, To %v, InReplyTo %q", got.Subject, got.From, got.To, got.InReplyTo)
	}
	if !strings.Contains(got.TextBody, `John Doe has tentatively accepted this invitation: "Team lunch".`) {
		t.Errorf("text = %q", got.TextBody)
	}
	// Calendars find the answer by its type and method.
	if len(got.Attachments) != 1 || got.Attachments[0].ContentType != "text/calendar" {
		t.Fatalf("attachments = %+v, want the calendar part", got.Attachments)
	}
	if !bytes.Contains(raw, []byte(`text/calendar; charset=utf-8; method=REPLY`)) {
		t.Errorf("no method=REPLY in\n%s", raw)
	}
	_, data, err := mail.AttachmentContent(bytes.NewReader(raw), 0)
	if err != nil || !bytes.Equal(data, reply) {
		t.Errorf("calendar part = %q, %v; want the reply as it is", data, err)
	}

	for _, bad := range []AnswerDraft{
		{From: d.From, To: d.To, Answer: "maybe", Calendar: reply},
		{From: d.From, Answer: "accepted", Calendar: reply},
		{From: d.From, To: d.To, Answer: "accepted"},
	} {
		if _, err := BuildAnswer(bad, now); err == nil {
			t.Errorf("BuildAnswer(%+v) made a message", bad)
		}
	}
}
