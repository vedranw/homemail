package mail

import (
	"strings"
	"testing"
	"time"
)

func TestParse(t *testing.T) {
	tests := []struct {
		name string
		raw  string
		want Message
	}{
		{
			name: "plain text",
			raw: "From: Test User <test@example.com>\r\n" +
				"To: jane@example.com\r\n" +
				"Subject: Hello\r\n" +
				"Date: Tue, 20 Oct 2026 14:03:00 +0200\r\n" +
				"Message-ID: <abc@example.com>\r\n" +
				"\r\n" +
				"Just text.\r\n",
			want: Message{
				MessageID: "abc@example.com",
				Date:      time.Date(2026, 10, 20, 12, 3, 0, 0, time.UTC),
				From:      []Address{{Name: "Test User", Email: "test@example.com"}},
				To:        []Address{{Email: "jane@example.com"}},
				Subject:   "Hello",
				TextBody:  "Just text.\r\n",
			},
		},
		{
			name: "encoded subject and name",
			raw: "From: =?UTF-8?Q?Ren=C3=A9e_M=C3=BCller?= <c@example.com>\r\n" +
				"Subject: =?UTF-8?Q?Meeting_at_the_caf=C3=A9?=\r\n" +
				"\r\n" +
				"x\r\n",
			want: Message{
				From:     []Address{{Name: "Renée Müller", Email: "c@example.com"}},
				Subject:  "Meeting at the café",
				TextBody: "x\r\n",
			},
		},
		{
			name: "no date header",
			raw:  "From: a@example.com\r\nSubject: No date\r\n\r\nbody\r\n",
			want: Message{
				From:     []Address{{Email: "a@example.com"}},
				Subject:  "No date",
				TextBody: "body\r\n",
			},
		},
		{
			name: "multipart alternative",
			raw: "From: a@example.com\r\n" +
				"Content-Type: multipart/alternative; boundary=B\r\n" +
				"\r\n" +
				"--B\r\nContent-Type: text/plain; charset=utf-8\r\n\r\nplain\r\n" +
				"--B\r\nContent-Type: text/html; charset=utf-8\r\n\r\n<p>html</p>\r\n" +
				"--B--\r\n",
			want: Message{
				From:     []Address{{Email: "a@example.com"}},
				TextBody: "plain",
				HTMLBody: "<p>html</p>",
			},
		},
		{
			name: "attachment",
			raw: "From: a@example.com\r\n" +
				"Content-Type: multipart/mixed; boundary=B\r\n" +
				"\r\n" +
				"--B\r\nContent-Type: text/plain\r\n\r\nsee file\r\n" +
				"--B\r\nContent-Type: application/pdf; name=\"a.pdf\"\r\n" +
				"Content-Disposition: attachment; filename=\"a.pdf\"\r\n" +
				"Content-Transfer-Encoding: base64\r\n\r\nSGVsbG8=\r\n" +
				"--B--\r\n",
			want: Message{
				From:        []Address{{Email: "a@example.com"}},
				TextBody:    "see file",
				Attachments: []Attachment{{Filename: "a.pdf", ContentType: "application/pdf", Size: 5}},
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := Parse(strings.NewReader(tt.raw))
			if err != nil {
				t.Fatalf("Parse() error: %v", err)
			}
			checkMessage(t, got, &tt.want)
		})
	}
}

// checkMessage compares the fields the test cases set; Message has slices, so
// it cannot be compared with ==.
func checkMessage(t *testing.T, got, want *Message) {
	t.Helper()

	if got.MessageID != want.MessageID {
		t.Errorf("MessageID = %q, want %q", got.MessageID, want.MessageID)
	}
	// Equal compares the instant, so +0200 and UTC spellings of it match.
	if !got.Date.Equal(want.Date) {
		t.Errorf("Date = %v, want %v", got.Date, want.Date)
	}
	if got.Subject != want.Subject {
		t.Errorf("Subject = %q, want %q", got.Subject, want.Subject)
	}
	if got.TextBody != want.TextBody {
		t.Errorf("TextBody = %q, want %q", got.TextBody, want.TextBody)
	}
	if got.HTMLBody != want.HTMLBody {
		t.Errorf("HTMLBody = %q, want %q", got.HTMLBody, want.HTMLBody)
	}
	if !equalSlice(got.From, want.From) {
		t.Errorf("From = %v, want %v", got.From, want.From)
	}
	if !equalSlice(got.To, want.To) {
		t.Errorf("To = %v, want %v", got.To, want.To)
	}
	if !equalSlice(got.Attachments, want.Attachments) {
		t.Errorf("Attachments = %+v, want %+v", got.Attachments, want.Attachments)
	}
}

func equalSlice[T comparable](a, b []T) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}
