package pool

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// fakeConn is a connection the test controls.
type fakeConn struct {
	id       int
	broken   atomic.Bool
	noopErr  error
	noops    atomic.Int32
	closed   atomic.Bool
	closedCh chan struct{}
}

func (f *fakeConn) Usable() bool { return !f.broken.Load() }

func (f *fakeConn) Noop(context.Context) error {
	f.noops.Add(1)
	return f.noopErr
}

func (f *fakeConn) Close() error {
	if f.closed.CompareAndSwap(false, true) {
		close(f.closedCh)
	}
	return nil
}

// dialer hands out numbered fake connections and counts them.
type dialer struct {
	mu    sync.Mutex
	conns []*fakeConn
	err   error
}

func (d *dialer) dial(context.Context) (*fakeConn, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.err != nil {
		return nil, d.err
	}
	c := &fakeConn{id: len(d.conns) + 1, closedCh: make(chan struct{})}
	d.conns = append(d.conns, c)
	return c, nil
}

func (d *dialer) count() int {
	d.mu.Lock()
	defer d.mu.Unlock()
	return len(d.conns)
}

// use gets the connection, and releases it at once.
func use(t *testing.T, p *Single[*fakeConn]) *fakeConn {
	t.Helper()
	c, release, err := p.Get(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	release()
	return c
}

func TestConnectionIsReused(t *testing.T) {
	d := &dialer{}
	p := New(d.dial)

	first := use(t, p)
	second := use(t, p)
	third := use(t, p)

	if d.count() != 1 || first != second || second != third {
		t.Errorf("dialled %d times for three uses, want 1", d.count())
	}
}

func TestBrokenConnectionIsReplaced(t *testing.T) {
	d := &dialer{}
	p := New(d.dial)

	first := use(t, p)
	first.broken.Store(true) // e.g. an interrupted command
	second := use(t, p)

	if d.count() != 2 || second == first {
		t.Errorf("dialled %d times, want a new connection after the old one broke", d.count())
	}
	select {
	case <-first.closedCh:
	case <-time.After(time.Second):
		t.Error("the broken connection was never closed")
	}
}

func TestIdleConnectionIsChecked(t *testing.T) {
	d := &dialer{}
	p := New(d.dial)
	clock := time.Date(2026, 11, 16, 10, 0, 0, 0, time.UTC)
	p.now = func() time.Time { return clock }

	conn := use(t, p)

	clock = clock.Add(10 * time.Second) // used again soon: no check needed
	use(t, p)
	if conn.noops.Load() != 0 {
		t.Errorf("NOOPs after 10 s idle = %d, want 0", conn.noops.Load())
	}

	clock = clock.Add(5 * time.Minute) // idle for long: check first
	if again := use(t, p); again != conn {
		t.Error("a connection that answered the check was replaced")
	}
	if conn.noops.Load() != 1 || d.count() != 1 {
		t.Errorf("NOOPs = %d, dials = %d, want 1 check and no new connection", conn.noops.Load(), d.count())
	}
}

func TestDeadIdleConnectionIsReplaced(t *testing.T) {
	d := &dialer{}
	p := New(d.dial)
	clock := time.Date(2026, 11, 16, 10, 0, 0, 0, time.UTC)
	p.now = func() time.Time { return clock }

	first := use(t, p)
	first.noopErr = errors.New("connection reset by peer") // the server hung up meanwhile
	clock = clock.Add(30 * time.Minute)

	if second := use(t, p); second == first || d.count() != 2 {
		t.Errorf("dials = %d, want a new connection after the check failed", d.count())
	}
}

func TestDialFailureIsReportedAndRetried(t *testing.T) {
	d := &dialer{err: errors.New("dial tcp: no route to host")}
	p := New(d.dial)

	if _, _, err := p.Get(context.Background()); err == nil {
		t.Fatal("Get with a failing dial: error = nil")
	}
	// The turn was given back, and the next Get tries again.
	d.err = nil
	if c := use(t, p); c == nil || d.count() != 1 {
		t.Errorf("after the server came back: dials = %d, want 1", d.count())
	}
}

func TestOneUserAtATime(t *testing.T) {
	d := &dialer{}
	p := New(d.dial)

	_, release, err := p.Get(context.Background())
	if err != nil {
		t.Fatal(err)
	}

	// A second user waits while the first has the connection...
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	if _, _, err := p.Get(ctx); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("Get while lent out: error = %v, want it to wait until its context ends", err)
	}

	// ...and gets it once it is given back.
	got := make(chan struct{})
	go func() {
		_, release2, err := p.Get(context.Background())
		if err == nil {
			release2()
		}
		close(got)
	}()
	release()
	select {
	case <-got:
	case <-time.After(time.Second):
		t.Fatal("the waiting user never got the connection")
	}
}

func TestManyUsersAtOnce(t *testing.T) {
	d := &dialer{}
	p := New(d.dial)

	// Run with -race: every user writes lastUsed through release.
	var inUse atomic.Int32
	var wg sync.WaitGroup
	for range 50 {
		wg.Go(func() {
			_, release, err := p.Get(context.Background())
			if err != nil {
				t.Error(err)
				return
			}
			if inUse.Add(1) != 1 {
				t.Error("two users had the connection at the same time")
			}
			inUse.Add(-1)
			release()
		})
	}
	wg.Wait()
	if d.count() != 1 {
		t.Errorf("dials = %d, want 1", d.count())
	}
}

func TestClose(t *testing.T) {
	d := &dialer{}
	p := New(d.dial)
	conn := use(t, p)

	if err := p.Close(); err != nil {
		t.Fatal(err)
	}
	if !conn.closed.Load() {
		t.Error("Close did not close the connection")
	}
	// Afterwards nothing new is opened.
	if _, _, err := p.Get(context.Background()); !errors.Is(err, ErrClosed) {
		t.Errorf("Get after Close: err = %v, want ErrClosed", err)
	}
}
