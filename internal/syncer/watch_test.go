package syncer

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/vedranw/homemail/internal/imap"
)

// result is one answer of a fake WaitForChange.
type result struct {
	changed bool
	err     error
}

// fakeWatch answers WaitForChange from a channel the test feeds; with
// nothing to say it waits like a quiet server.
type fakeWatch struct {
	answers chan result
	closed  atomic.Bool
}

func (f *fakeWatch) WaitForChange(ctx context.Context, _ string, maxWait time.Duration) (bool, error) {
	select {
	case r := <-f.answers:
		return r.changed, r.err
	case <-time.After(maxWait):
		return false, nil
	case <-ctx.Done():
		return false, ctx.Err()
	}
}

func (f *fakeWatch) Close() error {
	f.closed.Store(true)
	return nil
}

// watchHarness runs Watch with fake connections and counts what it does.
type watchHarness struct {
	mu      sync.Mutex
	sources []*fakeWatch
	dialErr error // returned by the next dials while set
	dials   atomic.Int32
	starts  atomic.Int32
}

func (h *watchHarness) dial(context.Context) (ChangeSource, error) {
	h.dials.Add(1)
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.dialErr != nil {
		return nil, h.dialErr
	}
	s := &fakeWatch{answers: make(chan result)}
	h.sources = append(h.sources, s)
	return s, nil
}

func (h *watchHarness) current() *fakeWatch {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.sources[len(h.sources)-1]
}

func (h *watchHarness) start() bool {
	h.starts.Add(1)
	return true
}

func (h *watchHarness) run(ctx context.Context) chan struct{} {
	done := make(chan struct{})
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	go func() {
		Watch(ctx, h.dial, "INBOX", h.start, log)
		close(done)
	}()
	return done
}

func TestWatchStartsASyncForEveryChange(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		h := &watchHarness{}
		done := h.run(ctx)
		synctest.Wait()

		if got := h.starts.Load(); got != 0 {
			t.Errorf("syncs on the first connection = %d, want 0 (the server's own start sync covers it)", got)
		}

		h.current().answers <- result{changed: true} // new mail
		synctest.Wait()
		h.current().answers <- result{changed: true} // and more
		synctest.Wait()
		time.Sleep(idleRenew + time.Second) // a quiet renewal: no sync
		synctest.Wait()

		if got := h.starts.Load(); got != 2 {
			t.Errorf("syncs = %d, want 2, one per reported change", got)
		}
		if h.dials.Load() != 1 {
			t.Errorf("dials = %d, want 1: a quiet renewal keeps the connection", h.dials.Load())
		}

		cancel()
		<-done
	})
}

func TestWatchReconnectsWithGrowingPauses(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		h := &watchHarness{}
		done := h.run(ctx)
		synctest.Wait()

		// The connection breaks, and the server stays down for a while.
		h.mu.Lock()
		h.dialErr = errors.New("dial tcp: connection refused")
		h.mu.Unlock()
		lost := time.Now()
		h.current().answers <- result{err: errors.New("connection reset by peer")}

		// Tries after 1 s, then 2 s and 4 s more: 4 dials within 7 s.
		time.Sleep(7*time.Second + 500*time.Millisecond)
		synctest.Wait()
		if got := h.dials.Load(); got != 4 {
			t.Errorf("dials within %v of the failure = %d, want 4 (1 + retries after 1 s, 2 s, 4 s)", time.Since(lost), got)
		}

		// The server is back: the next try works, and the mail that came
		// meanwhile is fetched with a sync right away.
		h.mu.Lock()
		h.dialErr = nil
		h.mu.Unlock()
		time.Sleep(9 * time.Second)
		synctest.Wait()
		if got := h.starts.Load(); got != 1 {
			t.Errorf("syncs after reconnecting = %d, want 1", got)
		}

		cancel()
		<-done
	})
}

func TestWatchGivesUpWithoutIdle(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := &watchHarness{}
		done := h.run(context.Background())
		synctest.Wait()

		h.current().answers <- result{err: imap.ErrNoIdle}
		<-done // Watch returned by itself

		if h.dials.Load() != 1 {
			t.Errorf("dials = %d, want 1: no point trying again", h.dials.Load())
		}
	})
}

func TestWatchStopsWithTheContext(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		h := &watchHarness{}
		done := h.run(ctx)
		synctest.Wait()

		cancel()
		<-done
		synctest.Wait() // let the background Close run
		if !h.current().closed.Load() {
			t.Error("the connection was not closed")
		}
	})
}
