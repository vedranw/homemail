package imap

import (
	"bytes"
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	goimap "github.com/emersion/go-imap/v2"
	"github.com/emersion/go-imap/v2/imapserver/imapmemserver"

	"github.com/vedranw/homemail/internal/config"
)

// deliver puts a new message into INBOX on the server's side, as if it had
// just arrived.
func deliver(t *testing.T, user *imapmemserver.User) {
	t.Helper()
	msg := "From: carol@example.com\r\nSubject: New\r\n\r\nJust arrived\r\n"
	if _, err := user.Append("INBOX", bytes.NewReader([]byte(msg)), &goimap.AppendOptions{}); err != nil {
		t.Fatal(err)
	}
}

func dialWatching(t *testing.T, cfg config.IMAP) *Client {
	t.Helper()
	w, err := DialWatching(context.Background(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { w.Close() })
	return w
}

func TestWaitForChangeSeesNewMail(t *testing.T) {
	cfg, _, user := startServerUser(t)
	w := dialWatching(t, cfg)

	go func() {
		time.Sleep(100 * time.Millisecond) // let the watcher start waiting
		deliver(t, user)
	}()

	start := time.Now()
	changed, err := w.WaitForChange(context.Background(), "INBOX", 10*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if !changed {
		t.Fatal("changed = false, want true after new mail arrived")
	}
	if waited := time.Since(start); waited > 5*time.Second {
		t.Errorf("noticed the new mail after %v; IDLE should report it at once", waited)
	}
}

func TestWaitForChangeSeesFlagsChangedElsewhere(t *testing.T) {
	cfg, _, _ := startServerUser(t)
	w := dialWatching(t, cfg)
	other, uidValidity := dialTest(t, cfg) // e.g. the phone's mail app

	go func() {
		time.Sleep(100 * time.Millisecond)
		if _, err := other.UpdateFlags(context.Background(), "INBOX", uidValidity, 1, AddFlags, `\Seen`); err != nil {
			t.Error(err)
		}
	}()

	changed, err := w.WaitForChange(context.Background(), "INBOX", 10*time.Second)
	if err != nil || !changed {
		t.Errorf("WaitForChange = %t, %v; want a change after another client read the mail", changed, err)
	}
}

func TestWaitForChangeTimesOut(t *testing.T) {
	cfg, _, _ := startServerUser(t)
	w := dialWatching(t, cfg)

	changed, err := w.WaitForChange(context.Background(), "INBOX", 100*time.Millisecond)
	if err != nil || changed {
		t.Errorf("WaitForChange with nothing happening = %t, %v; want false, nil", changed, err)
	}
	if !w.Usable() {
		t.Error("the connection is not usable after a quiet wait; the next wait needs it")
	}
}

func TestChangeBetweenWaitsIsNotLost(t *testing.T) {
	cfg, _, user := startServerUser(t)
	w := dialWatching(t, cfg)
	ctx := context.Background()

	// A first, quiet wait selects INBOX.
	if _, err := w.WaitForChange(ctx, "INBOX", 50*time.Millisecond); err != nil {
		t.Fatal(err)
	}
	// Mail arrives while nobody waits, e.g. during the sync that the last
	// change started.
	deliver(t, user)

	changed, err := w.WaitForChange(ctx, "INBOX", 5*time.Second)
	if err != nil || !changed {
		t.Errorf("WaitForChange after mail arrived in between = %t, %v; want true", changed, err)
	}
}

func TestWaitForChangeStopsWithTheContext(t *testing.T) {
	cfg, _, _ := startServerUser(t)
	w := dialWatching(t, cfg)

	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	_, err := w.WaitForChange(ctx, "INBOX", time.Hour)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("error = %v, want the context's", err)
	}
}

func TestWaitForChangeNeedsAWatchingConnection(t *testing.T) {
	cfg, _, _ := startServerUser(t)
	c, _ := dialTest(t, cfg)

	if _, err := c.WaitForChange(context.Background(), "INBOX", time.Second); err == nil {
		t.Error("WaitForChange on a plain connection: error = nil")
	}
}

func TestUIDsBefore(t *testing.T) {
	cfg, _, user := startServerUser(t)
	for range 9 { // INBOX now holds UIDs 1..10
		deliver(t, user)
	}
	c, _ := dialTest(t, cfg) // selects INBOX
	ctx := context.Background()

	tests := []struct {
		before uint32
		n      int
		want   []uint32
	}{
		{before: 8, n: 3, want: []uint32{5, 6, 7}},  // the 3 just below 8
		{before: 4, n: 10, want: []uint32{1, 2, 3}}, // fewer than asked: all there are
		{before: 1, n: 5, want: nil},                // nothing is older than the first
		{before: 99, n: 2, want: []uint32{9, 10}},   // an unknown UID: asked by range
	}
	for _, tt := range tests {
		got, err := c.UIDsBefore(ctx, tt.before, tt.n)
		if err != nil {
			t.Fatal(err)
		}
		if !slices.Equal(got, tt.want) {
			t.Errorf("UIDsBefore(%d, %d) = %v, want %v", tt.before, tt.n, got, tt.want)
		}
	}
}
