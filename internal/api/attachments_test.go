package api

import (
	"bytes"
	"errors"
	"net/http"
	"strings"
	"testing"

	"github.com/vedranw/homemail/internal/mail"
	"github.com/vedranw/homemail/internal/store"
)

// attachmentMail is a raw message with one attachment of each kind the route
// must treat differently. Index: 0 pdf, 1 inline png, 2 html, 3 svg,
// 4 Croatian name, 5 no name.
const attachmentMail = `From: jane@example.com
To: me@example.com
Subject: Files
MIME-Version: 1.0
Content-Type: multipart/mixed; boundary="B"

--B
Content-Type: text/plain; charset=utf-8

See attached.
--B
Content-Type: application/pdf
Content-Disposition: attachment; filename="plan.pdf"
Content-Transfer-Encoding: base64

JVBERi0xLjQK
--B
Content-Type: image/png
Content-Disposition: inline; filename="logo.png"
Content-ID: <logo1>
Content-Transfer-Encoding: base64

iVBORw0KGgo=
--B
Content-Type: text/html
Content-Disposition: attachment; filename="invoice.html"

<script>alert(1)</script>
--B
Content-Type: image/svg+xml
Content-Disposition: attachment; filename="chart.svg"

<svg xmlns="http://www.w3.org/2000/svg" onload="alert(1)"/>
--B
Content-Type: text/plain
Content-Disposition: attachment; filename*=UTF-8''ra%C4%8Dun%20br.%201.txt

invoice
--B
Content-Type: application/pdf
Content-Disposition: attachment
Content-Transfer-Encoding: base64

JVBERi0xLjQK
--B--
`

// attachmentStore returns a fake store holding attachmentMail as message 5.
func attachmentStore(t *testing.T) *fakeStore {
	t.Helper()
	raw := []byte(strings.ReplaceAll(attachmentMail, "\n", "\r\n"))
	parsed, err := mail.Parse(bytes.NewReader(raw))
	if err != nil {
		t.Fatal(err)
	}
	msg := testMessage()
	msg.Attachments = parsed.Attachments
	return &fakeStore{message: msg, raw: raw}
}

func TestMessageAttachment(t *testing.T) {
	tests := []struct {
		name            string
		index           string
		wantType        string
		wantDisposition string
		wantBody        string
	}{
		{"pdf is downloaded", "0", "application/pdf", `attachment; filename=plan.pdf`, "%PDF-1.4\n"},
		{"inline picture is shown", "1", "image/png", `inline; filename=logo.png`, "\x89PNG\r\n\x1a\n"},
		{"html is downloaded, never shown", "2", "text/html", `attachment; filename=invoice.html`, "<script>alert(1)</script>"},
		{"svg is downloaded, never shown", "3", "image/svg+xml", `attachment; filename=chart.svg`, ""},
		{"non-ASCII name is encoded", "4", "text/plain", `attachment; filename*=utf-8''ra%C4%8Dun%20br.%201.txt`, "invoice"},
		{"part without a name gets one", "5", "application/pdf", `attachment; filename=attachment-5.pdf`, "%PDF-1.4\n"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rec := serve(t, attachmentStore(t), http.MethodGet, "/api/messages/5/attachments/"+tt.index)

			if rec.Code != http.StatusOK {
				t.Fatalf("status = %d; body %s", rec.Code, rec.Body)
			}
			if got := rec.Header().Get("Content-Type"); got != tt.wantType {
				t.Errorf("Content-Type = %q, want %q", got, tt.wantType)
			}
			if got := rec.Header().Get("Content-Disposition"); got != tt.wantDisposition {
				t.Errorf("Content-Disposition = %q, want %q", got, tt.wantDisposition)
			}
			if got := rec.Header().Get("X-Content-Type-Options"); got != "nosniff" {
				t.Errorf("X-Content-Type-Options = %q, want nosniff", got)
			}
			if csp := rec.Header().Get("Content-Security-Policy"); !strings.Contains(csp, "sandbox") {
				t.Errorf("Content-Security-Policy = %q, want a sandbox", csp)
			}
			if tt.wantBody != "" && !strings.HasPrefix(rec.Body.String(), tt.wantBody) {
				t.Errorf("body = %q, want it to start with %q", rec.Body, tt.wantBody)
			}
		})
	}
}

func TestMessageAttachmentErrors(t *testing.T) {
	brokenRaw := attachmentStore(t)
	brokenRaw.rawErr = errors.New("connection reset")
	otherAccount := attachmentStore(t)
	otherAccount.mailboxErr = store.ErrNotFound

	tests := []struct {
		name       string
		path       string
		db         *fakeStore
		wantStatus int
		wantError  string
	}{
		{name: "index not a number", path: "/api/messages/5/attachments/x", db: attachmentStore(t),
			wantStatus: 400, wantError: "invalid attachment index"},
		{name: "negative index", path: "/api/messages/5/attachments/-1", db: attachmentStore(t),
			wantStatus: 400, wantError: "invalid attachment index"},
		{name: "index past the end", path: "/api/messages/5/attachments/6", db: attachmentStore(t),
			wantStatus: 404, wantError: "attachment not found"},
		{name: "unknown message", path: "/api/messages/9/attachments/0", db: attachmentStore(t),
			wantStatus: 404, wantError: "message not found"},
		{name: "other account", path: "/api/messages/5/attachments/0", db: otherAccount,
			wantStatus: 404, wantError: "message not found"},
		{name: "raw message cannot be read", path: "/api/messages/5/attachments/0", db: brokenRaw,
			wantStatus: 500, wantError: "internal error"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rec := serve(t, tt.db, http.MethodGet, tt.path)

			if rec.Code != tt.wantStatus {
				t.Errorf("status = %d, want %d", rec.Code, tt.wantStatus)
			}
			if got := decodeJSON[errorResponse](t, rec.Body.String()).Error; got != tt.wantError {
				t.Errorf("error = %q, want %q", got, tt.wantError)
			}
		})
	}
}

func TestAttachmentType(t *testing.T) {
	tests := map[string]string{
		"application/pdf":         "application/pdf",
		"IMAGE/PNG":               "image/png",
		"":                        "application/octet-stream",
		"nonsense":                "application/octet-stream",
		"text/html; charset=utf8": "text/html",
	}
	for in, want := range tests {
		if got := attachmentType(in); got != want {
			t.Errorf("attachmentType(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestAttachmentName(t *testing.T) {
	tests := []struct {
		att  mail.Attachment
		want string
	}{
		{mail.Attachment{Filename: "plan.pdf"}, "plan.pdf"},
		{mail.Attachment{Filename: "../../.bashrc"}, ".._.._.bashrc"},
		{mail.Attachment{Filename: `C:\Windows\evil.exe`}, "C:_Windows_evil.exe"},
		{mail.Attachment{Filename: "..", ContentType: "application/pdf"}, "attachment-3.pdf"},
		{mail.Attachment{ContentType: "application/x-unknown-type"}, "attachment-3"},
	}
	for _, tt := range tests {
		if got := attachmentName(tt.att, 3); got != tt.want {
			t.Errorf("attachmentName(%q) = %q, want %q", tt.att.Filename, got, tt.want)
		}
	}
}

func TestContentDispositionCannotBreakTheHeader(t *testing.T) {
	got := contentDisposition("attachment", "a\"b\r\nSet-Cookie: x=1")
	if strings.ContainsAny(got, "\r\n") {
		t.Errorf("header value contains a line break: %q", got)
	}
}
