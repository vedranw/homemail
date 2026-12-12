// Package imap wraps the IMAP library behind a small, program-specific API.
package imap

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"net"
	"strconv"
	"sync/atomic"
	"time"

	goimap "github.com/emersion/go-imap/v2"
	"github.com/emersion/go-imap/v2/imapclient"

	"github.com/vedranw/homemail/internal/config"
)

const (
	// connectTimeout bounds Dial as a whole (TCP, TLS, greeting, login),
	// however long the caller's own deadline is. A long sync must not mean a
	// long wait for a server that does not answer.
	connectTimeout = 30 * time.Second

	// closeTimeout bounds how long Close waits for the server to answer LOGOUT.
	closeTimeout = 5 * time.Second
)

// ErrLoginRefused means the server answered the login with NO: the user
// name or password is wrong, or, at Gmail and others, an app password is
// needed instead of the account's own.
var ErrLoginRefused = errors.New("the IMAP server refused the login")

// Client is a logged-in IMAP connection.
type Client struct {
	c    *imapclient.Client
	conn net.Conn

	// broken is set once the connection can no longer be trusted: an
	// operation was interrupted, or failed for another reason than a plain
	// NO or BAD answer from the server. Then it is unknown what the server
	// received, and a pool should open a new connection. It is atomic because
	// watch sets it from another goroutine.
	broken atomic.Bool

	// writable is the mailbox selected read-write on this connection, and
	// writableUIDValidity its UIDVALIDITY; "" if none is. A second change in
	// the same mailbox then needs no new SELECT, which costs a round trip.
	writable            string
	writableUIDValidity uint32

	// selected is the mailbox the last SELECT opened, read-only or not, and
	// selectedCount how many messages it held then; "" if none. Not go-imap's
	// Mailbox(): its SELECT returns before Mailbox() names the new mailbox,
	// so right after one it may still describe the one before.
	selected      string
	selectedCount uint32

	// For a connection made with DialWatching: changes receives a signal
	// whenever the server reports one, and watching is the mailbox selected
	// for it ("" if none).
	changes  chan struct{}
	watching string
}

// Dial connects to the server and logs in. If ctx ends first, Dial gives up
// and returns an error. The caller must call Close on the returned Client.
func Dial(ctx context.Context, cfg config.IMAP) (*Client, error) {
	return dial(ctx, cfg, nil)
}

// dial is Dial with go-imap options, such as a handler for updates the server
// sends on its own (see DialWatching).
func dial(ctx context.Context, cfg config.IMAP, opts *imapclient.Options) (*Client, error) {
	ctx, cancel := context.WithTimeout(ctx, connectTimeout)
	defer cancel()

	addr := net.JoinHostPort(cfg.Host, strconv.Itoa(cfg.Port))

	var (
		conn net.Conn
		err  error
	)
	if cfg.TLS {
		d := tls.Dialer{Config: &tls.Config{NextProtos: []string{"imap"}}}
		conn, err = d.DialContext(ctx, "tcp", addr)
	} else {
		// Plain text: only for local test servers, the password is not encrypted.
		var d net.Dialer
		conn, err = d.DialContext(ctx, "tcp", addr)
	}
	if err != nil {
		return nil, fmt.Errorf("imap dial %s: %w", addr, err)
	}

	client := &Client{c: imapclient.New(conn, opts), conn: conn}

	stop := client.watch(ctx)
	defer stop()

	if err := client.c.WaitGreeting(); err != nil {
		conn.Close()
		return nil, client.fail(ctx, "imap greeting", err)
	}
	if err := client.c.Login(cfg.Username, cfg.Password).Wait(); err != nil {
		conn.Close()
		err = client.fail(ctx, "imap login", err)
		var answer *goimap.Error
		if errors.As(err, &answer) {
			err = fmt.Errorf("%w: %w", ErrLoginRefused, err)
		}
		return nil, err
	}
	return client, nil
}

// selectReadOnly opens mailbox read-only, so that looking at it can never
// change anything on the server.
func (c *Client) selectReadOnly(ctx context.Context, mailbox string) (*goimap.SelectData, error) {
	c.writable, c.watching = "", "" // a SELECT replaces whatever was selected
	c.selected = ""
	sel, err := c.c.Select(mailbox, &goimap.SelectOptions{ReadOnly: true}).Wait()
	if err != nil {
		return nil, c.fail(ctx, "imap select "+mailbox, err)
	}
	c.selected, c.selectedCount = mailbox, sel.NumMessages
	return sel, nil
}

// Close logs out and closes the connection.
func (c *Client) Close() error {
	// Do not hang forever on an unresponsive server.
	_ = c.conn.SetDeadline(time.Now().Add(closeTimeout))

	logoutErr := c.c.Logout().Wait()
	closeErr := c.c.Close()
	return errors.Join(logoutErr, closeErr)
}

// Usable reports whether the connection can still be used: false after an
// operation on it was interrupted or the connection failed.
func (c *Client) Usable() bool {
	return !c.broken.Load()
}

// Noop sends the IMAP NOOP command, which does nothing: a cheap way to find
// out whether the server still answers on this connection.
func (c *Client) Noop(ctx context.Context) error {
	stop := c.watch(ctx)
	defer stop()

	if err := c.c.Noop().Wait(); err != nil {
		return c.fail(ctx, "imap noop", err)
	}
	return nil
}

// watch interrupts the connection when ctx is done. The IMAP library does not
// take a context, so a connection deadline in the past makes a blocked read
// or write fail. That is best effort: the library sets deadlines of its own
// for every command and may replace ours. What is certain is that the
// connection is marked broken, so it is never used again: whatever the
// interrupted command did on the server is unknown.
// The caller must call the returned stop function when the operation ends.
func (c *Client) watch(ctx context.Context) (stop func() bool) {
	interrupt := func() {
		c.broken.Store(true)
		_ = c.conn.SetDeadline(time.Now())
	}
	if ctx.Err() != nil {
		// Already over. AfterFunc would run interrupt in a goroutine of its
		// own, possibly after the first command got through; do it now.
		interrupt()
		return func() bool { return false }
	}
	return context.AfterFunc(ctx, interrupt)
}

// fail adds context to err and reports the real reason (cancelled or timed
// out) instead of a generic network "i/o timeout" if ctx is done. Unless err
// is the server's own NO or BAD answer, the connection is marked broken.
func (c *Client) fail(ctx context.Context, op string, err error) error {
	var answer *goimap.Error
	if !errors.As(err, &answer) {
		c.broken.Store(true)
	}
	if ctxErr := ctx.Err(); ctxErr != nil {
		return fmt.Errorf("%s: %w", op, ctxErr)
	}
	return fmt.Errorf("%s: %w", op, err)
}
