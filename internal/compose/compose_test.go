package compose

import (
	"bytes"
	"strings"
	"testing"
	"time"

	gomail "github.com/emersion/go-message/mail"

	"github.com/vedranw/homemail/internal/mail"
)

var now = time.Date(2026, 10, 22, 21, 0, 0, 0, time.FixedZone("", 2*3600))

func baseDraft() Draft {
	return Draft{
		From:    mail.Address{Name: "Jane Doe", Email: "me@example.com"},
		To:      []mail.Address{{Email: "you@example.org"}},
		Subject: "Hello",
		Body:    "Just text.\n",
	}
}

// parse reads a built message back with the project's own parser, which is
// the best proof that other programs can read it too.
func parse(t *testing.T, raw []byte) *mail.Message {
	t.Helper()
	msg, err := mail.Parse(bytes.NewReader(raw))
	if err != nil {
		t.Fatalf("Parse() error: %v\n%s", err, raw)
	}
	return msg
}

func TestBuildRoundTrip(t *testing.T) {
	d := baseDraft()
	d.To = []mail.Address{{Name: "Renée Müller", Email: "renee@example.org"}, {Email: "other@example.org"}}
	d.Cc = []mail.Address{{Name: "Last, First", Email: "cc@example.org"}}
	d.Subject = "Meeting at the café on Thursday 🙂"
	d.Body = "Hi,\nsee you on Thursday: crème brûlée, naïve, Zoë.\n\nBest\n"

	raw, err := Build(d, now)
	if err != nil {
		t.Fatal(err)
	}
	got := parse(t, raw)

	if got.Subject != d.Subject {
		t.Errorf("Subject = %q, want %q", got.Subject, d.Subject)
	}
	if len(got.From) != 1 || got.From[0] != d.From {
		t.Errorf("From = %v, want %v", got.From, d.From)
	}
	if len(got.To) != 2 || got.To[0] != d.To[0] || got.To[1] != d.To[1] {
		t.Errorf("To = %v, want %v", got.To, d.To)
	}
	if len(got.Cc) != 1 || got.Cc[0] != d.Cc[0] {
		t.Errorf("Cc = %v, want %v", got.Cc, d.Cc)
	}
	if !got.Date.Equal(now) {
		t.Errorf("Date = %v, want %v", got.Date, now)
	}
	if strings.ReplaceAll(got.TextBody, "\r\n", "\n") != d.Body {
		t.Errorf("TextBody = %q, want %q", got.TextBody, d.Body)
	}
	if !strings.HasSuffix(got.MessageID, "@example.com") || len(got.MessageID) < 10 {
		t.Errorf("MessageID = %q, want a generated id at the sender's domain", got.MessageID)
	}
}

func TestBuildReplyHeaders(t *testing.T) {
	d := baseDraft()
	d.InReplyTo = "orig@example.org"
	d.References = []string{"first@example.org", "orig@example.org"}

	raw, err := Build(d, now)
	if err != nil {
		t.Fatal(err)
	}

	text := string(raw)
	if !strings.Contains(text, "In-Reply-To: <orig@example.org>") {
		t.Errorf("missing In-Reply-To header:\n%s", text)
	}
	if !strings.Contains(text, "References: <first@example.org> <orig@example.org>") {
		t.Errorf("missing References header:\n%s", text)
	}
}

func TestBuildHasNoReplyHeadersByDefault(t *testing.T) {
	raw, err := Build(baseDraft(), now)
	if err != nil {
		t.Fatal(err)
	}

	if text := string(raw); strings.Contains(text, "In-Reply-To") || strings.Contains(text, "References") {
		t.Errorf("a new message must not look like a reply:\n%s", text)
	}
}

func TestBuildRejectsHeaderInjection(t *testing.T) {
	d := baseDraft()
	d.Subject = "Hi\r\nBcc: evil@example.org"
	d.To = []mail.Address{{Name: "Eve\r\nBcc: evil2@example.org", Email: "you@example.org"}}
	d.InReplyTo = "x@example.org>\r\nBcc: evil3@example.org"

	raw, err := Build(d, now)
	if err != nil {
		t.Fatal(err)
	}

	// Split headers from body; no header line may start with Bcc.
	headers, _, _ := strings.Cut(string(raw), "\r\n\r\n")
	for _, line := range strings.Split(headers, "\r\n") {
		if strings.HasPrefix(strings.ToLower(line), "bcc:") {
			t.Errorf("an injected header got through: %q\n%s", line, headers)
		}
	}
}

func TestBuildValidation(t *testing.T) {
	tests := []struct {
		name   string
		change func(*Draft)
	}{
		{name: "no sender", change: func(d *Draft) { d.From = mail.Address{} }},
		{name: "sender is not an address", change: func(d *Draft) { d.From = mail.Address{Email: "nobody"} }},
		{name: "sender without domain", change: func(d *Draft) { d.From = mail.Address{Email: "me@"} }},
		{name: "no recipient", change: func(d *Draft) { d.To = nil }},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			d := baseDraft()
			tt.change(&d)

			if _, err := Build(d, now); err == nil {
				t.Error("Build() error = nil, want one")
			}
		})
	}
}

func TestRecipients(t *testing.T) {
	d := baseDraft()
	d.Cc = []mail.Address{{Email: "cc@example.org"}}

	got := d.Recipients()

	if len(got) != 2 || got[0] != "you@example.org" || got[1] != "cc@example.org" {
		t.Errorf("Recipients() = %v, want To then Cc", got)
	}

	d.Bcc = []mail.Address{{Email: "hidden@example.org"}}
	if got := d.Recipients(); len(got) != 3 || got[2] != "hidden@example.org" {
		t.Errorf("Recipients() with Bcc = %v, want it last", got)
	}
}

func TestBuildBccIsNotInTheMessage(t *testing.T) {
	d := baseDraft()
	d.Bcc = []mail.Address{{Name: "Secret", Email: "hidden@example.org"}}
	raw, err := Build(d, now)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(raw, []byte("hidden@example.org")) || bytes.Contains(bytes.ToLower(raw), []byte("bcc")) {
		t.Errorf("the message names the Bcc recipient:\n%s", raw)
	}
}

func TestBuildWithAttachments(t *testing.T) {
	d := baseDraft()
	d.Body = "The invoice is attached.\n"
	pdf := bytes.Repeat([]byte{0, 1, 2, 250, 251}, 2000) // not text
	d.Attachments = []Attachment{
		{Filename: "C:\\Users\\jane\\café invoice.pdf", ContentType: "application/pdf", Data: pdf},
		{Filename: "", ContentType: "text/plain; charset=utf-8\r\nBcc: x@evil.example", Data: []byte("notes")},
		{Filename: "résumé notes.txt", ContentType: "text/plain; charset=utf-8", Data: []byte("Zoë")},
	}
	raw, err := Build(d, now)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(raw, []byte("evil.example")) {
		t.Fatalf("a header was injected through the content type:\n%s", raw)
	}

	msg := parse(t, raw)
	if strings.ReplaceAll(msg.TextBody, "\r\n", "\n") != d.Body {
		t.Errorf("body = %q, want %q", msg.TextBody, d.Body)
	}
	if len(msg.Attachments) != 3 {
		t.Fatalf("attachments = %+v, want 3", msg.Attachments)
	}
	a := msg.Attachments[0]
	if a.Filename != "café invoice.pdf" || a.ContentType != "application/pdf" || a.Size != int64(len(pdf)) || a.Inline {
		t.Errorf("first attachment = %+v, want café invoice.pdf, application/pdf, %d bytes", a, len(pdf))
	}
	if b := msg.Attachments[1]; b.Filename != "attachment" || b.ContentType != "application/octet-stream" {
		t.Errorf("second attachment = %+v, want the default name and type", b)
	}
	if c := msg.Attachments[2]; c.Filename != "résumé notes.txt" || c.ContentType != "text/plain" || c.Size != int64(len("Zoë")) {
		t.Errorf("third attachment = %+v, want résumé notes.txt, text/plain", c)
	}

	// The content comes back the same.
	_, data, err := mail.AttachmentContent(bytes.NewReader(raw), 0)
	if err != nil || !bytes.Equal(data, pdf) {
		t.Errorf("content of the first attachment differs: %v", err)
	}
}

func TestWithBcc(t *testing.T) {
	msg := []byte("From: <me@example.com>\r\nSubject: Hi\r\n\r\nHello\r\n")
	if got := WithBcc(msg, nil); string(got) != string(msg) {
		t.Errorf("without Bcc: %q, want the message as it is", got)
	}
	got := WithBcc(msg, []mail.Address{{Name: "Ana Šimić", Email: "ana@example.com"}, {Email: "bob@example.net"}})
	parsed, err := gomail.CreateReader(bytes.NewReader(got))
	if err != nil {
		t.Fatal(err)
	}
	bcc, err := parsed.Header.AddressList("Bcc")
	if err != nil || len(bcc) != 2 || bcc[0].Name != "Ana Šimić" || bcc[1].Address != "bob@example.net" {
		t.Errorf("Bcc = %v, %v; want both, the name decoded", bcc, err)
	}
	if s, _ := parsed.Header.Subject(); s != "Hi" || !bytes.HasSuffix(got, msg[len("From: <me@example.com>\r\n"):]) {
		t.Errorf("the rest of the message changed:\n%s", got)
	}
}
