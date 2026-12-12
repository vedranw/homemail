package api

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"testing"

	"github.com/vedranw/homemail/internal/imap"
	"github.com/vedranw/homemail/internal/store"
	"github.com/vedranw/homemail/internal/syncer"
)

// fakeOlder records what fetchOlder asked for and answers as told.
type fakeOlder struct {
	calls    int
	mailbox  string
	n        int
	stored   int
	complete bool
	err      error
}

func (f *fakeOlder) fetch(_ context.Context, mailbox string, n int) (int, bool, error) {
	f.calls++
	f.mailbox, f.n = mailbox, n
	return f.stored, f.complete, f.err
}

func TestFetchOlder(t *testing.T) {
	older := &fakeOlder{stored: 50}
	rec := testEnv{older: older.fetch}.do(t, newRequest(http.MethodPost, "/api/mailboxes/3/older", ""))

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d; body %s", rec.Code, rec.Body)
	}
	if got, want := rec.Body.String(), `{"stored":50,"complete":false}`; got != want {
		t.Errorf("body = %s, want %s", got, want)
	}
	// The fake store calls every mailbox INBOX.
	if older.mailbox != "INBOX" || older.n != olderPageSize {
		t.Errorf("asked for %d messages of %q, want %d of INBOX", older.n, older.mailbox, olderPageSize)
	}
}

func TestFetchOlderOfACompleteMailboxAsksNoServer(t *testing.T) {
	older := &fakeOlder{}
	env := testEnv{db: &fakeStore{mailboxComplete: true}, older: older.fetch}
	rec := env.do(t, newRequest(http.MethodPost, "/api/mailboxes/3/older", ""))

	if rec.Code != http.StatusOK || rec.Body.String() != `{"stored":0,"complete":true}` {
		t.Errorf("answer = %d %s, want 200 with complete true", rec.Code, rec.Body)
	}
	if older.calls != 0 {
		t.Errorf("the mail server was asked %d times, want 0", older.calls)
	}
}

func TestFetchOlderErrors(t *testing.T) {
	tests := []struct {
		name       string
		mailboxErr error
		olderErr   error
		anonymous  bool
		want       int
	}{
		{name: "not logged in", anonymous: true, want: http.StatusUnauthorized},
		{name: "no such mailbox", mailboxErr: store.ErrNotFound, want: http.StatusNotFound},
		{name: "renumbered", olderErr: fmt.Errorf("INBOX: %w", imap.ErrUIDValidityChanged), want: http.StatusConflict},
		{name: "never synced", olderErr: fmt.Errorf("INBOX: %w", syncer.ErrNotSynced), want: http.StatusConflict},
		{name: "mail server down", olderErr: errors.New("dial tcp: connection refused"), want: http.StatusBadGateway},
	}
	for _, tt := range tests {
		older := &fakeOlder{err: tt.olderErr}
		env := testEnv{db: &fakeStore{mailboxErr: tt.mailboxErr}, older: older.fetch}
		req := newRequest(http.MethodPost, "/api/mailboxes/3/older", "")
		if tt.anonymous {
			req = newAnonymousRequest(http.MethodPost, "/api/mailboxes/3/older", "")
		}
		if rec := env.do(t, req); rec.Code != tt.want {
			t.Errorf("%s: status = %d, want %d; body %s", tt.name, rec.Code, tt.want, rec.Body)
		}
	}
}
