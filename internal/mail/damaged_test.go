package mail

import (
	"strings"
	"testing"
)

// TestParseDamaged checks that bad mail never panics and that as much as
// possible is still returned.
func TestParseDamaged(t *testing.T) {
	tests := []struct {
		name            string
		raw             string
		wantNil         bool // no message at all
		wantErr         bool // a problem is reported, but the message is still usable
		wantSubject     string
		wantText        string
		wantAttachments int
	}{
		{
			name:    "garbage is not a message",
			raw:     "hello this is not an email",
			wantNil: true,
			wantErr: true,
		},
		{
			name: "empty input",
			raw:  "",
		},
		{
			name:        "headers only",
			raw:         "Subject: Hi\r\n",
			wantSubject: "Hi",
		},
		{
			name:        "invalid date is ignored",
			raw:         "Date: not a date\r\nSubject: S\r\n\r\nbody\r\n",
			wantSubject: "S",
			wantText:    "body\r\n",
		},
		{
			name:        "invalid from is ignored",
			raw:         "From: <<<broken\r\nSubject: S\r\n\r\nbody\r\n",
			wantSubject: "S",
			wantText:    "body\r\n",
		},
		{
			name: "truncated multipart keeps the text read so far",
			raw: "Content-Type: multipart/mixed; boundary=B\r\n\r\n" +
				"--B\r\nContent-Type: text/plain\r\n\r\ntext\r\n",
			wantErr:  true,
			wantText: "text",
		},
		{
			name:     "unknown charset still gives the text",
			raw:      "Content-Type: text/plain; charset=x-nonsense\r\n\r\nhello\r\n",
			wantErr:  true,
			wantText: "hello\r\n",
		},
		{
			name:     "unknown transfer encoding still gives the text",
			raw:      "Content-Type: text/plain\r\nContent-Transfer-Encoding: x-weird\r\n\r\nhello\r\n",
			wantErr:  true,
			wantText: "hello\r\n",
		},
		{
			name:    "invalid base64 body is reported",
			raw:     "Content-Type: text/plain\r\nContent-Transfer-Encoding: base64\r\n\r\n!!!notbase64!!!\r\n",
			wantErr: true,
		},
		{
			name:    "multipart without boundary is reported",
			raw:     "Content-Type: multipart/mixed\r\n\r\nbody\r\n",
			wantErr: true,
		},
		{
			name: "part with unknown encoding does not hide the next part",
			raw: "Content-Type: multipart/mixed; boundary=B\r\n\r\n" +
				"--B\r\nContent-Type: application/x-thing\r\nContent-Transfer-Encoding: x-weird\r\n\r\ndata\r\n" +
				"--B\r\nContent-Type: text/plain\r\n\r\ngood text\r\n" +
				"--B--\r\n",
			wantErr:  true,
			wantText: "good text",
		},
		{
			name: "damaged attachment keeps text and is still listed",
			raw: "Content-Type: multipart/mixed; boundary=B\r\n\r\n" +
				"--B\r\nContent-Type: text/plain\r\n\r\nhello\r\n" +
				"--B\r\nContent-Type: application/pdf\r\nContent-Disposition: attachment; filename=a.pdf\r\n" +
				"Content-Transfer-Encoding: base64\r\n\r\n!!!notbase64!!!\r\n" +
				"--B--\r\n",
			wantErr:         true,
			wantText:        "hello",
			wantAttachments: 1,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			msg, err := Parse(strings.NewReader(tt.raw))

			if (err != nil) != tt.wantErr {
				t.Errorf("Parse() error = %v, wantErr %v", err, tt.wantErr)
			}
			if tt.wantNil {
				if msg != nil {
					t.Errorf("Parse() message = %+v, want nil", msg)
				}
				return
			}
			if msg == nil {
				t.Fatal("Parse() message = nil, want a partial result")
			}
			if msg.Subject != tt.wantSubject {
				t.Errorf("Subject = %q, want %q", msg.Subject, tt.wantSubject)
			}
			if msg.TextBody != tt.wantText {
				t.Errorf("TextBody = %q, want %q", msg.TextBody, tt.wantText)
			}
			if len(msg.Attachments) != tt.wantAttachments {
				t.Errorf("got %d attachments, want %d", len(msg.Attachments), tt.wantAttachments)
			}
		})
	}
}
