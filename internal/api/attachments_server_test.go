package api

import (
	"errors"
	"fmt"
	"net/http"
	"slices"
	"testing"

	"github.com/vedranw/homemail/internal/imap"
	"github.com/vedranw/homemail/internal/mail"
)

// onServerStore holds a message whose attachment 1 the sync left on the
// mail server as part 2.
func onServerStore(fetched bool) *fakeStore {
	msg := testMessage()
	msg.Attachments = []mail.Attachment{
		{Filename: "logo.png", ContentType: "image/png", Size: 4, Inline: true},
		{Filename: "film.mp4", ContentType: "video/mp4", Size: 17_000_000,
			OnServer: &mail.ServerPart{Part: "2", Encoding: "base64", Fetched: fetched}},
	}
	return &fakeStore{message: msg}
}

const filmPath = "/api/messages/5/attachments/1"

func TestAttachmentFromServer(t *testing.T) {
	db := onServerStore(false)
	act := &fakeActions{parts: map[string]string{"2": "the film"}}
	rec := testEnv{db: db, act: act}.do(t, newRequest(http.MethodGet, filmPath, ""))

	if rec.Code != http.StatusOK || rec.Body.String() != "the film" {
		t.Fatalf("answer = %d %q, want 200 and the decoded content", rec.Code, rec.Body)
	}
	if got := rec.Header().Get("Content-Type"); got != "video/mp4" {
		t.Errorf("Content-Type = %q", got)
	}
	if got := rec.Header().Get("Content-Disposition"); got != "attachment; filename=film.mp4" {
		t.Errorf("Content-Disposition = %q", got)
	}
	if rec.Header().Get("Content-Security-Policy") == "" || rec.Header().Get("X-Content-Type-Options") != "nosniff" {
		t.Error("the protective headers are missing")
	}
	if !slices.Equal(act.calls, []string{"ReadPart 5 2"}) || !act.closed {
		t.Errorf("calls %v, closed %t; want one ReadPart and the connection given back", act.calls, act.closed)
	}
	if string(db.kept[1]) != "the film" {
		t.Errorf("kept %q, want the content for next time", db.kept[1])
	}
}

func TestFetchedAttachmentComesFromTheDatabase(t *testing.T) {
	db := onServerStore(true)
	db.kept = map[int][]byte{1: []byte("kept film")}
	act := &fakeActions{}
	rec := testEnv{db: db, act: act}.do(t, newRequest(http.MethodGet, filmPath, ""))

	if rec.Code != http.StatusOK || rec.Body.String() != "kept film" {
		t.Errorf("answer = %d %q, want the kept content", rec.Code, rec.Body)
	}
	if len(act.calls) != 0 {
		t.Errorf("the mail server was asked: %v", act.calls)
	}
}

func TestAttachmentFromServerErrors(t *testing.T) {
	tests := []struct {
		name string
		act  *fakeActions
		want int
	}{
		{"mail server unreachable", &fakeActions{connectErr: errors.New("dial tcp: timeout")}, http.StatusBadGateway},
		{"message gone", &fakeActions{readErr: fmt.Errorf("message 5: %w", imap.ErrMessageGone)}, http.StatusConflict},
		{"mailbox renumbered", &fakeActions{readErr: imap.ErrUIDValidityChanged}, http.StatusConflict},
		{"connection lost", &fakeActions{readErr: errors.New("imap fetch part: connection reset")}, http.StatusBadGateway},
	}
	for _, tt := range tests {
		db := onServerStore(false)
		rec := testEnv{db: db, act: tt.act}.do(t, newRequest(http.MethodGet, filmPath, ""))
		if rec.Code != tt.want {
			t.Errorf("%s: status = %d, want %d; body %s", tt.name, rec.Code, tt.want, rec.Body)
		}
		if rec.Header().Get("Content-Disposition") != "" {
			t.Errorf("%s: an error answer has the attachment's headers", tt.name)
		}
		if len(db.kept) != 0 {
			t.Errorf("%s: something was kept", tt.name)
		}
	}
}

func TestAttachmentFromServerBreaksOff(t *testing.T) {
	// The first bytes went out, then the connection to the mail server
	// broke: the status cannot change any more, and nothing is kept.
	db := onServerStore(false)
	act := &fakeActions{parts: map[string]string{"2": "the whole film"}, readErr: errors.New("connection reset"), failAfter: 8}
	rec := testEnv{db: db, act: act}.do(t, newRequest(http.MethodGet, filmPath, ""))

	// 8 characters of base64 are 6 bytes.
	if rec.Code != http.StatusOK || rec.Body.String() != "the wh" {
		t.Errorf("answer = %d %q, want 200 and what had arrived", rec.Code, rec.Body)
	}
	if len(db.kept) != 0 {
		t.Errorf("a part of the film was kept: %q", db.kept[1])
	}
}

func TestAttachmentOnServerInMessageJSON(t *testing.T) {
	for _, fetched := range []bool{false, true} {
		rec := serve(t, onServerStore(fetched), http.MethodGet, "/api/messages/5")
		resp := decodeJSON[messageDTO](t, rec.Body.String())
		if len(resp.Attachments) != 2 || resp.Attachments[0].OnServer || resp.Attachments[1].OnServer == fetched {
			t.Errorf("fetched %t: attachments %+v; want only the film on the server, until fetched", fetched, resp.Attachments)
		}
	}
}

func TestUpToKeepsAtMostMax(t *testing.T) {
	u := &upTo{max: 5}
	for _, s := range []string{"ab", "cd", "ef"} {
		if n, err := u.Write([]byte(s)); n != 2 || err != nil {
			t.Fatalf("Write = %d, %v; it must never fail", n, err)
		}
	}
	if !u.full || u.buf.Len() != 0 {
		t.Errorf("full %t, kept %q; want full and nothing kept", u.full, u.buf.String())
	}
}
