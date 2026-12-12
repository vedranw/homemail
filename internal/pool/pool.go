// Package pool keeps one long-lived connection to a server and lends it to one
// user at a time.
//
// Connecting and logging in to Gmail's IMAP server takes about a second, and
// every command on it a few hundred milliseconds. Reusing one logged-in
// connection makes a mail action cost one command instead of five.
package pool

import (
	"context"
	"errors"
	"time"
)

// ErrClosed is returned by Get after Close.
var ErrClosed = errors.New("the connection pool is closed")

// Conn is what the pool needs of a connection.
type Conn interface {
	// Usable reports whether the connection can still be used. The pool
	// opens a new one when it says no.
	Usable() bool
	// Noop does a cheap round trip, to find out whether a connection that
	// was idle for a while still works.
	Noop(ctx context.Context) error
	// Close ends the connection.
	Close() error
}

// defaultCheckAfter is how long a connection may be idle before it is checked
// with Noop before use. Servers drop idle connections after some minutes;
// checking costs one round trip, a new login several.
const defaultCheckAfter = time.Minute

// Single lends out one connection of type C. Get waits while another user
// has it: commands on one IMAP connection must not overlap anyway.
//
// C is a type parameter: the pool works with any connection type that has
// the methods of Conn, and Get returns that very type, *imap.Client in the
// program and a fake in the tests, without type assertions.
type Single[C Conn] struct {
	dial       func(ctx context.Context) (C, error)
	checkAfter time.Duration
	now        func() time.Time // the clock; tests replace it

	// turn holds a token while the connection is lent out. A channel rather
	// than a mutex, so that waiting for it can stop when ctx is done.
	turn chan struct{}

	// Guarded by turn: only the holder of the token touches these.
	conn     C
	has      bool
	lastUsed time.Time
	closed   bool // after Close: Get opens nothing new
}

// New returns a pool that opens connections with dial, the first time one is
// needed.
func New[C Conn](dial func(ctx context.Context) (C, error)) *Single[C] {
	return &Single[C]{
		dial:       dial,
		checkAfter: defaultCheckAfter,
		now:        time.Now,
		turn:       make(chan struct{}, 1),
	}
}

// Get returns the connection for the caller's use alone, connecting first if
// there is none or it is no longer usable. The caller must call release when
// done, exactly once; until then other callers wait.
func (p *Single[C]) Get(ctx context.Context) (conn C, release func(), err error) {
	select {
	case p.turn <- struct{}{}:
	case <-ctx.Done():
		var zero C
		return zero, nil, ctx.Err()
	}
	// Give the turn back on every early return below.
	ok := false
	defer func() {
		if !ok {
			<-p.turn
		}
	}()

	if p.closed {
		// A request that started before its account was removed: it must
		// not open a connection that nobody would close.
		var zero C
		return zero, nil, ErrClosed
	}
	if p.has && !p.conn.Usable() {
		p.drop()
	}
	if p.has && p.now().Sub(p.lastUsed) > p.checkAfter {
		if err := p.conn.Noop(ctx); err != nil {
			p.drop()
		}
	}
	if !p.has {
		c, err := p.dial(ctx)
		if err != nil {
			var zero C
			return zero, nil, err
		}
		p.conn, p.has = c, true
	}

	ok = true
	release = func() {
		p.lastUsed = p.now()
		<-p.turn
	}
	return p.conn, release, nil
}

// drop forgets the current connection. It is closed in the background: a
// broken connection may take seconds to give up, and nobody waits for that.
func (p *Single[C]) drop() {
	old := p.conn
	go old.Close() //nolint:errcheck // nothing to do about it
	var zero C
	p.conn, p.has = zero, false
}

// Close waits until the connection is not lent out, then closes it. Use it
// when the program stops or the account is removed; Get answers ErrClosed
// afterwards.
func (p *Single[C]) Close() error {
	p.turn <- struct{}{}
	defer func() { <-p.turn }()
	p.closed = true
	if !p.has {
		return nil
	}
	err := p.conn.Close()
	var zero C
	p.conn, p.has = zero, false
	return err
}
