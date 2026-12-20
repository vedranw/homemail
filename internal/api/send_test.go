package api

import (
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/vedranw/homemail/internal/compose"
	"github.com/vedranw/homemail/internal/sender"
	"github.com/vedranw/homemail/internal/store"
)

func TestSend(t *testing.T) {
	m := &fakeMailer{}
	body := `{"to":"Jane <jane@example.org>, bob@example.net","cc":"carl@example.com","subject":"Hello","body":"See you on Friday."}`

	rec := doWithMailer(t, &fakeStore{}, nil, m, newRequest(http.MethodPost, "/api/send", body))

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d; body %s", rec.Code, rec.Body)
	}
	if m.from != testSelf.Email {
		t.Errorf("sent from %q, want %q", m.from, testSelf.Email)
	}
	if want := []string{"jane@example.org", "bob@example.net", "carl@example.com"}; !slices.Equal(m.to, want) {
		t.Errorf("sent to %q, want %q", m.to, want)
	}
	for _, want := range []string{"Subject: Hello", "From: <me@example.com>", "See you on Friday."} {
		if !strings.Contains(m.raw, want) {
			t.Errorf("message does not contain %q:\n%s", want, m.raw)
		}
	}
	want := `{"to":[{"name":"Jane","email":"jane@example.org"},{"name":"","email":"bob@example.net"}],` +
		`"cc":[{"name":"","email":"carl@example.com"}],"subject":"Hello","dry_run":false}`
	if got := rec.Body.String(); got != want {
		t.Errorf("body =\n%s\nwant\n%s", got, want)
	}
}

func TestSendDryRun(t *testing.T) {
	m := &fakeMailer{}
	body := `{"to":"jane@example.org","subject":"Hello","body":"Just a test.","dry_run":true}`

	rec := doWithMailer(t, &fakeStore{}, nil, m, newRequest(http.MethodPost, "/api/send", body))

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d; body %s", rec.Code, rec.Body)
	}
	if m.calls != 0 {
		t.Fatal("a dry run sent the message")
	}
	resp := decodeJSON[sentResponse](t, rec.Body.String())
	if !resp.DryRun || !strings.Contains(resp.Message, "Subject: Hello") || !strings.Contains(resp.Message, "Just a test.") {
		t.Errorf("answer = %+v, want the finished message", resp)
	}
}

func TestSendErrors(t *testing.T) {
	tests := []struct {
		name       string
		body       string
		mailer     *fakeMailer
		header     map[string]string
		wantStatus int
		wantError  string
	}{
		{name: "no recipient", body: `{"subject":"Hello"}`,
			wantStatus: 400, wantError: `to is required, e.g. "john.doe@example.com"`},
		{name: "bad recipient", body: `{"to":"not an address","subject":"Hello"}`,
			wantStatus: 400, wantError: "to: "},
		{name: "bad cc", body: `{"to":"jane@example.org","cc":"bob@","subject":"Hello"}`,
			wantStatus: 400, wantError: "cc: "},
		{name: "bad bcc", body: `{"to":"jane@example.org","bcc":"bob@","subject":"Hello"}`,
			wantStatus: 400, wantError: "bcc: "},
		{name: "file not in base64", body: `{"to":"jane@example.org","subject":"Hello","attachments":[{"filename":"a.txt","data":"not base64!"}]}`,
			wantStatus: 400, wantError: "invalid JSON: "},
		// "AAAA" is base64 for 3 bytes: just over 25 MiB of files.
		{name: "files too large", body: `{"to":"jane@example.org","subject":"Hello","attachments":[{"filename":"big.bin","data":"` +
			strings.Repeat("AAAA", compose.MaxAttachments/3+1) + `"}]}`,
			wantStatus: 413, wantError: "the files are too large together: at most 25 MB"},
		{name: "SMTP server: too large", body: `{"to":"jane@example.org","subject":"Hello"}`,
			mailer:     &fakeMailer{err: fmt.Errorf("%w: 552 5.3.4 size limit", sender.ErrTooLarge)},
			wantStatus: 413, wantError: "the message is too large for the mail server"},
		{name: "SMTP server: blocked file", body: `{"to":"jane@example.org","subject":"Hello"}`,
			mailer:     &fakeMailer{err: fmt.Errorf("%w: 552 5.7.0 blocked", sender.ErrRefused)},
			wantStatus: 422, wantError: "the mail server refused the message; it may block one of the files"},
		{name: "no subject", body: `{"to":"jane@example.org","subject":"  "}`,
			wantStatus: 400, wantError: "subject is required"},
		{name: "SMTP server refuses", body: `{"to":"jane@example.org","subject":"Hello"}`,
			mailer:     &fakeMailer{err: errors.New("smtp: 535 5.7.8 Username and Password not accepted")},
			wantStatus: 502, wantError: "the mail server did not take the message"},
		{name: "from another site", body: `{"to":"jane@example.org","subject":"Hello"}`,
			header:     map[string]string{"Sec-Fetch-Site": "cross-site"},
			wantStatus: 403, wantError: "cross-origin request refused"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			m := tt.mailer
			if m == nil {
				m = &fakeMailer{}
			}
			req := newRequest(http.MethodPost, "/api/send", tt.body)
			for k, v := range tt.header {
				req.Header.Set(k, v)
			}

			rec := doWithMailer(t, &fakeStore{}, nil, m, req)

			if rec.Code != tt.wantStatus {
				t.Errorf("status = %d, want %d", rec.Code, tt.wantStatus)
			}
			if got := decodeJSON[errorResponse](t, rec.Body.String()).Error; !strings.HasPrefix(got, tt.wantError) {
				t.Errorf("error = %q, want it to start with %q", got, tt.wantError)
			}
			if tt.mailer == nil && m.calls != 0 {
				t.Error("a refused request still sent mail")
			}
		})
	}
}

func TestSendWithBccAndFiles(t *testing.T) {
	m := &fakeMailer{}
	// "aGVsbG8=" is "hello" in base64.
	body := `{"to":"jane@example.org","bcc":"Secret <hidden@example.net>","subject":"Hello","body":"See the file.",` +
		`"attachments":[{"filename":"plan.txt","content_type":"text/plain","data":"aGVsbG8="}]}`

	rec := doWithMailer(t, &fakeStore{}, nil, m, newRequest(http.MethodPost, "/api/send", body))

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d; body %s", rec.Code, rec.Body)
	}
	if want := []string{"jane@example.org", "hidden@example.net"}; !slices.Equal(m.to, want) {
		t.Errorf("sent to %q, want %q", m.to, want)
	}
	if strings.Contains(m.raw, "hidden@example.net") {
		t.Errorf("the message names the Bcc recipient:\n%s", m.raw)
	}
	for _, want := range []string{"Content-Type: multipart/mixed", `filename=plan.txt`, "aGVsbG8="} {
		if !strings.Contains(m.raw, want) {
			t.Errorf("message does not contain %q:\n%s", want, m.raw)
		}
	}
	resp := decodeJSON[sentResponse](t, rec.Body.String())
	if len(resp.Bcc) != 1 || resp.Bcc[0].Email != "hidden@example.net" {
		t.Errorf("answer bcc = %+v, want the hidden recipient", resp.Bcc)
	}
	if len(resp.Attachments) != 1 || resp.Attachments[0] != (sentFileDTO{Filename: "plan.txt", Size: 5}) {
		t.Errorf("answer attachments = %+v, want plan.txt, 5 bytes", resp.Attachments)
	}
}

// replyOriginal is the stored raw message the reply tests answer.
const replyOriginal = `From: Jane <jane@example.org>
To: me@example.com
Cc: Bob <bob@example.net>, me@example.com
Subject: Plan
Message-ID: <plan-1@example.org>
Date: Thu, 05 Nov 2026 21:30:00 +0100
Content-Type: text/plain; charset=utf-8

Shall we meet on Friday?
`

// replyStore returns a fake store holding replyOriginal as message 5.
func replyStore(raw string) *fakeStore {
	return &fakeStore{message: testMessage(), raw: []byte(strings.ReplaceAll(raw, "\n", "\r\n"))}
}

func TestReply(t *testing.T) {
	m := &fakeMailer{}

	rec := doWithMailer(t, replyStore(replyOriginal), nil, m,
		newRequest(http.MethodPost, "/api/messages/5/reply", `{"body":"Friday works."}`))

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d; body %s", rec.Code, rec.Body)
	}
	if want := []string{"jane@example.org"}; !slices.Equal(m.to, want) {
		t.Errorf("sent to %q, want %q", m.to, want)
	}
	// Same thread, original quoted below the answer.
	for _, want := range []string{"Subject: Re: Plan", "In-Reply-To: <plan-1@example.org>", "Friday works.", "> Shall we meet on Friday?"} {
		if !strings.Contains(m.raw, want) {
			t.Errorf("reply does not contain %q:\n%s", want, m.raw)
		}
	}
	want := `{"to":[{"name":"Jane","email":"jane@example.org"}],"cc":[],"subject":"Re: Plan","dry_run":false}`
	if got := rec.Body.String(); got != want {
		t.Errorf("body =\n%s\nwant\n%s", got, want)
	}
}

func TestReplyWithOnlyAFile(t *testing.T) {
	m := &fakeMailer{}

	rec := doWithMailer(t, replyStore(replyOriginal), nil, m, newRequest(http.MethodPost, "/api/messages/5/reply",
		`{"attachments":[{"filename":"plan.txt","data":"aGVsbG8="}]}`))

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d; body %s", rec.Code, rec.Body)
	}
	for _, want := range []string{"Subject: Re: Plan", "filename=plan.txt", "> Shall we meet on Friday?"} {
		if !strings.Contains(m.raw, want) {
			t.Errorf("reply does not contain %q:\n%s", want, m.raw)
		}
	}
}

func TestReplyAll(t *testing.T) {
	m := &fakeMailer{}

	rec := doWithMailer(t, replyStore(replyOriginal), nil, m,
		newRequest(http.MethodPost, "/api/messages/5/reply", `{"body":"Friday works.","all":true}`))

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d; body %s", rec.Code, rec.Body)
	}
	// Bob is added; our own address, also on the original, is not.
	if want := []string{"jane@example.org", "bob@example.net"}; !slices.Equal(m.to, want) {
		t.Errorf("sent to %q, want %q", m.to, want)
	}
}

func TestReplyDryRun(t *testing.T) {
	m := &fakeMailer{}

	rec := doWithMailer(t, replyStore(replyOriginal), nil, m,
		newRequest(http.MethodPost, "/api/messages/5/reply", `{"body":"Friday works.","dry_run":true}`))

	resp := decodeJSON[sentResponse](t, rec.Body.String())
	if m.calls != 0 || !resp.DryRun || !strings.Contains(resp.Message, "Subject: Re: Plan") {
		t.Errorf("calls = %d, answer = %+v, want the reply shown and not sent", m.calls, resp)
	}
}

func TestReplyErrors(t *testing.T) {
	noSender := strings.Replace(replyOriginal, "From: Jane <jane@example.org>\n", "", 1)
	brokenRaw := replyStore(replyOriginal)
	brokenRaw.rawErr = errors.New("connection reset")
	otherAccount := replyStore(replyOriginal)
	otherAccount.mailboxErr = store.ErrNotFound

	tests := []struct {
		name       string
		path       string
		body       string
		db         *fakeStore
		mailer     *fakeMailer
		wantStatus int
		wantError  string
	}{
		{name: "empty answer", path: "/api/messages/5/reply", body: `{"body":"  "}`, db: replyStore(replyOriginal),
			wantStatus: 400, wantError: "body is required: write the answer"},
		{name: "unknown message", path: "/api/messages/6/reply", body: `{"body":"Hi"}`, db: replyStore(replyOriginal),
			wantStatus: 404, wantError: "message not found"},
		{name: "message of another account", path: "/api/messages/5/reply", body: `{"body":"Hi"}`, db: otherAccount,
			wantStatus: 404, wantError: "message not found"},
		{name: "raw message cannot be read", path: "/api/messages/5/reply", body: `{"body":"Hi"}`, db: brokenRaw,
			wantStatus: 500, wantError: "internal error"},
		{name: "nobody to reply to", path: "/api/messages/5/reply", body: `{"body":"Hi"}`, db: replyStore(noSender),
			wantStatus: 409, wantError: "the message names nobody to reply to"},
		{name: "SMTP server refuses", path: "/api/messages/5/reply", body: `{"body":"Hi"}`, db: replyStore(replyOriginal),
			mailer:     &fakeMailer{err: errors.New("smtp: connection refused")},
			wantStatus: 502, wantError: "the mail server did not take the message"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			m := tt.mailer
			if m == nil {
				m = &fakeMailer{}
			}

			rec := doWithMailer(t, tt.db, nil, m, newRequest(http.MethodPost, tt.path, tt.body))

			if rec.Code != tt.wantStatus {
				t.Errorf("status = %d, want %d", rec.Code, tt.wantStatus)
			}
			if got := decodeJSON[errorResponse](t, rec.Body.String()).Error; got != tt.wantError {
				t.Errorf("error = %q, want %q", got, tt.wantError)
			}
			if tt.wantStatus != 502 && m.calls != 0 {
				t.Error("a refused request still sent mail")
			}
		})
	}
}

// An account whose server does not keep what is sent gets a copy in Sent,
// with the Bcc recipients, and a sync brings it into the list.
func TestSendSavesACopy(t *testing.T) {
	act, m, run := &fakeActions{}, &fakeMailer{}, &fakeRunner{}
	env := testEnv{act: act, mailer: m, sync: run}
	acct := env.account()
	acct.SaveSent.Store(true)
	env.accounts = &fakeAccounts{list: []*Account{acct}}
	body := `{"to":"jane@example.org","bcc":"Secret <hidden@example.net>","subject":"Hello","body":"Hi."}`

	rec := env.do(t, newRequest(http.MethodPost, "/api/send", body))

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d; body %s", rec.Code, rec.Body)
	}
	if len(act.saved) != 1 || !strings.HasPrefix(act.saved[0], `Bcc: "Secret" <hidden@example.net>`+"\r\n") || !strings.HasSuffix(act.saved[0], m.raw) {
		t.Errorf("copy in Sent = %q, want the message sent with a Bcc header first", act.saved)
	}
	if strings.Contains(m.raw, "hidden@example.net") {
		t.Errorf("the message sent names the Bcc recipient")
	}
	if resp := decodeJSON[sentResponse](t, rec.Body.String()); resp.SavedIn != "Sent" || resp.NotSaved {
		t.Errorf("answer = %+v, want saved_in Sent", resp)
	}
	if run.starts != 1 {
		t.Errorf("%d syncs started, want 1", run.starts)
	}
}

// Gmail keeps the copy itself: no second one. A copy that cannot be made is
// a warning; the message is out.
func TestSendCopyNotWantedOrFailed(t *testing.T) {
	act := &fakeActions{}
	rec := doWithMailer(t, &fakeStore{}, act, &fakeMailer{}, newRequest(http.MethodPost, "/api/send", `{"to":"jane@example.org","subject":"Hello"}`))
	if rec.Code != http.StatusOK || len(act.saved) != 0 || strings.Contains(rec.Body.String(), "saved") {
		t.Errorf("without SaveSent: status %d, copies %d, body %s; want 200 and no copy", rec.Code, len(act.saved), rec.Body)
	}

	act = &fakeActions{saveErr: errors.New("NO over quota")}
	env := testEnv{act: act, mailer: &fakeMailer{}, sync: &fakeRunner{}}
	acct := env.account()
	acct.SaveSent.Store(true)
	env.accounts = &fakeAccounts{list: []*Account{acct}}
	rec = env.do(t, newRequest(http.MethodPost, "/api/send", `{"to":"jane@example.org","subject":"Hello"}`))
	if resp := decodeJSON[sentResponse](t, rec.Body.String()); rec.Code != http.StatusOK || !resp.NotSaved || resp.SavedIn != "" {
		t.Errorf("copy failed: status %d, answer %+v; want 200 with not_saved", rec.Code, resp)
	}
}
