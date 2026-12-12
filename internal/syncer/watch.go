package syncer

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"github.com/vedranw/homemail/internal/imap"
)

// ChangeSource waits for the mail server to report changes. A connection
// from imap.DialWatching is one.
type ChangeSource interface {
	WaitForChange(ctx context.Context, mailbox string, maxWait time.Duration) (bool, error)
	Close() error
}

var _ ChangeSource = (*imap.Client)(nil)

const (
	// idleRenew is how long one wait lasts before it is renewed. Servers may
	// end an IDLE after 30 minutes (RFC 9051), some much sooner, and a
	// connection can die without anyone noticing; renewing finds that out.
	idleRenew = 9 * time.Minute

	// After a failure, Watch waits before it connects again: minRetry at
	// first, twice as long after each further failure in a row, at most
	// maxRetry. A server that is down is not asked every second.
	minRetry = time.Second
	maxRetry = 5 * time.Minute
)

// Watch keeps a connection waiting for changes in mailbox, and calls start
// (a Runner's Start) for each one, until ctx ends. New mail is then in the
// database seconds after it arrived, instead of at the next timed sync.
//
// A lost connection is replaced. After each new connection but the first,
// start is called once as well: what changed while nobody was watching is
// only found by a sync. A server that does not support IDLE ends the watch;
// the timed sync still runs.
func Watch(ctx context.Context, dial func(context.Context) (ChangeSource, error), mailbox string, start func() bool, log *slog.Logger) {
	retry := minRetry
	first := true
	for {
		err := watchOnce(ctx, dial, mailbox, start, !first, &retry, log)
		first = false
		if ctx.Err() != nil {
			return
		}
		if errors.Is(err, imap.ErrNoIdle) {
			log.Info("the mail server cannot report new mail as it arrives; syncing on the timer only")
			return
		}
		log.Warn("watching for new mail stopped; trying again", "in", retry, "err", err)
		select {
		case <-ctx.Done():
			return
		case <-time.After(retry):
		}
		retry = min(2*retry, maxRetry)
	}
}

// watchOnce connects and waits for changes until something fails. Once a
// wait has worked, the retry pause starts small again.
func watchOnce(ctx context.Context, dial func(context.Context) (ChangeSource, error), mailbox string,
	start func() bool, syncFirst bool, retry *time.Duration, log *slog.Logger) error {
	src, err := dial(ctx)
	if err != nil {
		return err
	}
	// Closed in the background: closing a dead connection can take seconds.
	defer func() { go src.Close() }() //nolint:errcheck

	if syncFirst {
		start()
	}
	for {
		changed, err := src.WaitForChange(ctx, mailbox, idleRenew)
		if err != nil {
			return err
		}
		*retry = minRetry
		if changed {
			log.Info("the mail server reported a change; syncing", "mailbox", mailbox)
			start()
		}
	}
}
