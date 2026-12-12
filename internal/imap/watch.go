package imap

import (
	"context"
	"errors"
	"time"

	goimap "github.com/emersion/go-imap/v2"
	"github.com/emersion/go-imap/v2/imapclient"

	"github.com/vedranw/homemail/internal/config"
)

// ErrNoIdle means the server does not support IDLE, so it cannot report
// changes as they happen.
var ErrNoIdle = errors.New("the mail server does not support IDLE")

// DialWatching connects like Dial, for a connection that waits for the server
// to report changes (see WaitForChange). Such a connection should be used for
// nothing else.
func DialWatching(ctx context.Context, cfg config.IMAP) (*Client, error) {
	changes := make(chan struct{}, 1)
	// notify never blocks: one waiting signal is enough to say "something
	// changed", however many reports came. go-imap calls the handlers from
	// its own goroutine, which must not wait for us.
	notify := func() {
		select {
		case changes <- struct{}{}:
		default:
		}
	}
	opts := &imapclient.Options{
		UnilateralDataHandler: &imapclient.UnilateralDataHandler{
			// EXISTS: the number of messages changed, usually new mail.
			Mailbox: func(data *imapclient.UnilateralDataMailbox) {
				if data.NumMessages != nil {
					notify()
				}
			},
			// EXPUNGE: a message was deleted or moved away.
			Expunge: func(uint32) { notify() },
			// FETCH: flags changed, e.g. mail read in another client. The
			// data must be read, or go-imap would wait for it.
			Fetch: func(msg *imapclient.FetchMessageData) {
				_, _ = msg.Collect()
				notify()
			},
		},
	}

	c, err := dial(ctx, cfg, opts)
	if err != nil {
		return nil, err
	}
	c.changes = changes
	return c, nil
}

// WaitForChange waits until the server reports a change in mailbox (new mail,
// a deletion, changed flags), maxWait passes, or ctx ends. It reports whether
// something changed. The connection must come from DialWatching.
//
// It uses IMAP IDLE: the client tells the server it is listening, and the
// server sends news as it happens, without being asked. The mailbox is
// selected only the first time; selecting again would hide a change, as the
// server's report then becomes part of the SELECT answer. A change that
// arrived between two calls is fetched with NOOP first and returned at once.
func (c *Client) WaitForChange(ctx context.Context, mailbox string, maxWait time.Duration) (changed bool, err error) {
	if c.changes == nil {
		return false, errors.New("imap: WaitForChange needs a connection from DialWatching")
	}
	caps := c.c.Caps()
	if !caps.Has(goimap.CapIdle) && !caps.Has(goimap.CapIMAP4rev2) {
		return false, ErrNoIdle
	}

	if c.watching != mailbox {
		if _, err := c.Select(ctx, mailbox); err != nil {
			return false, err
		}
		c.watching = mailbox
		// The SELECT answer itself is no change.
		select {
		case <-c.changes:
		default:
		}
	}

	stop := c.watch(ctx)
	defer stop()

	// Ask for news that came since the last wait, e.g. while the sync it
	// started ran. A server may hold such news back until the next command,
	// and starting IDLE does not count as one everywhere. NOOP does.
	if err := c.c.Noop().Wait(); err != nil {
		return false, c.fail(ctx, "imap noop", err)
	}
	select {
	case <-c.changes:
		return true, nil
	default:
	}

	idle, err := c.c.Idle()
	if err != nil {
		return false, c.fail(ctx, "imap idle", err)
	}
	// Wait returns when the IDLE ends: after Close below, or when the
	// connection is lost while waiting.
	ended := make(chan error, 1)
	go func() { ended <- idle.Wait() }()

	timer := time.NewTimer(maxWait)
	defer timer.Stop()
	select {
	case <-c.changes:
		changed = true
	case <-timer.C:
	case <-ctx.Done():
	case err := <-ended:
		if err == nil {
			err = errors.New("the server ended IDLE")
		}
		return false, c.fail(ctx, "imap idle", err)
	}

	// Leave IDLE (the client sends DONE) and wait for the server's answer, so
	// the connection is ready for the next call.
	if err := idle.Close(); err != nil {
		return changed, c.fail(ctx, "imap idle", err)
	}
	if err := <-ended; err != nil {
		return changed, c.fail(ctx, "imap idle", err)
	}
	if ctx.Err() != nil {
		return changed, ctx.Err()
	}
	return changed, nil
}
