package main

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"slices"
	"testing"

	"github.com/vedranw/homemail/internal/actions"
	"github.com/vedranw/homemail/internal/api"
	"github.com/vedranw/homemail/internal/store"
)

type fakeBlocked struct {
	ids []int64
	err error
}

func (f fakeBlocked) BlockedInInbox(context.Context, int64) ([]int64, error) { return f.ids, f.err }

// spamActions only knows SpamOf; any other action panics.
type spamActions struct {
	api.Actions
	asked []int64
	fail  int64
}

func (f *spamActions) SpamOf(_ context.Context, ids []int64) ([]int64, actions.Failures, string) {
	f.asked = ids
	var done []int64
	failed := actions.Failures{}
	for _, id := range ids {
		if id == f.fail {
			failed[id] = errors.New("refused")
			continue
		}
		done = append(done, id)
	}
	return done, failed, "Spam"
}

func TestSweepBlocked(t *testing.T) {
	refused := errors.New("refused")
	for _, tc := range []struct {
		name       string
		db         fakeBlocked
		connectErr error
		want       int  // moved
		connects   bool // asks for the connection
	}{
		{"nothing from blocked senders", fakeBlocked{}, nil, 0, false},
		{"the database fails", fakeBlocked{err: refused}, nil, 0, false},
		{"all but one move", fakeBlocked{ids: []int64{5, 6, 7}}, nil, 2, true},
		{"no connection", fakeBlocked{ids: []int64{5}}, refused, 0, true},
	} {
		act := &spamActions{fail: 6}
		connected, released := false, false
		connect := func(context.Context) (api.Actions, func(), error) {
			connected = true
			if tc.connectErr != nil {
				return nil, nil, tc.connectErr
			}
			return act, func() { released = true }, nil
		}
		got := sweepBlocked(context.Background(), tc.db, 1, connect, slog.New(slog.NewTextHandler(io.Discard, nil)))
		if got != tc.want || connected != tc.connects {
			t.Errorf("%s: moved %d (connected: %v), want %d (%v)", tc.name, got, connected, tc.want, tc.connects)
		}
		if connected && tc.connectErr == nil && (!released || !slices.Equal(act.asked, tc.db.ids)) {
			t.Errorf("%s: asked to move %v, released %v", tc.name, act.asked, released)
		}
	}
}

func TestServerSearchMailboxes(t *testing.T) {
	box := func(name, role string) store.MailboxStats {
		return store.MailboxStats{Mailbox: store.Mailbox{Name: name, Role: role}}
	}
	gmail := []store.MailboxStats{
		box("INBOX", "inbox"), box("[Gmail]/All Mail", "all"), box("[Gmail]/Sent Mail", "sent"),
		box("[Gmail]/Spam", "junk"), box("[Gmail]/Trash", "trash"), box("Work", ""),
	}
	other := []store.MailboxStats{
		box("INBOX", "inbox"), box("Sent", "sent"), box("Junk", "junk"), box("Trash", "trash"),
		box("Drafts", "drafts"), box("Projects", ""),
	}
	tests := []struct {
		name string
		list []store.MailboxStats
		in   string
		want []string
	}{
		{"gmail: all mail holds the rest", gmail, "", []string{"[Gmail]/All Mail"}},
		{"others: all but trash, spam and drafts", other, "", []string{"INBOX", "Sent", "Projects"}},
		{"in: by role", gmail, "spam", []string{"[Gmail]/Spam"}},
		{"in: by name", gmail, "work", []string{"Work"}},
		{"in: gmail name without [Gmail]/", gmail, "sent mail", []string{"[Gmail]/Sent Mail"}},
		{"in: nothing like it", other, "nowhere", nil},
	}
	for _, tt := range tests {
		if got := serverSearchMailboxes(tt.list, tt.in); !slices.Equal(got, tt.want) {
			t.Errorf("%s: %q, want %q", tt.name, got, tt.want)
		}
	}
}
