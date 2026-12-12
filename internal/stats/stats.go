// Package stats counts the mail of the last days for the start page: how
// much arrived, what kind of mail it was and who sent it.
//
// Counting needs only a few header fields of each message, not the message.
// Those come straight from the mail server, a few hundred bytes per message,
// so counting a month takes seconds, while the sync downloads only the
// newest messages whole. What is counted is kept in the database, and the
// next count asks only for what arrived since.
package stats

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"time"

	"github.com/vedranw/homemail/internal/imap"
	"github.com/vedranw/homemail/internal/store"
)

const (
	// batchSize is how many headers are fetched with one command.
	batchSize = 500
	// top is how long the lists of senders and newsletters are.
	top = 8
)

// ErrNothingToCount is returned by Count before the first sync has found the
// account's mailboxes.
var ErrNothingToCount = errors.New("no mailbox to count yet; the first sync has not finished")

// Source is the part of an IMAP connection a count needs. It is an
// interface so tests can use a fake instead of a real server.
type Source interface {
	// Select opens a mailbox; the other methods work on the selected one.
	Select(ctx context.Context, mailbox string) (imap.MailboxState, error)
	// UIDsSince returns the UIDs of what arrived on the day of since or later.
	UIDsSince(ctx context.Context, since time.Time) ([]uint32, error)
	// Headers returns the named header fields of the messages.
	Headers(ctx context.Context, uids []uint32, fields []string) ([]imap.MessageHeader, error)
	// Flags returns the flags of every message with a UID of from or higher.
	Flags(ctx context.Context, from uint32) (map[uint32][]string, error)
}

// Store is the part of the database counting needs.
type Store interface {
	ListMailboxes(ctx context.Context, accountID int64) ([]store.MailboxStats, error)
	StatsState(ctx context.Context, mailboxID int64) (store.StatsState, error)
	ResetStats(ctx context.Context, mailboxID int64, uidValidity uint32) error
	CountedUIDs(ctx context.Context, mailboxID int64, uids []uint32) (map[uint32]bool, error)
	SaveStats(ctx context.Context, mailboxID int64, msgs []store.StatsMessage) error
	SetStatsSeen(ctx context.Context, mailboxID int64, seen map[uint32]bool) error
	SetStatsCounted(ctx context.Context, mailboxID int64, since time.Time) error
	MailStats(ctx context.Context, accountID int64, since time.Time, tz string, top int) (store.MailStats, error)
}

// Connect opens a connection to the mail server for one count. The returned
// function closes it, or gives it back to a pool.
type Connect func(ctx context.Context) (Source, func(), error)

// The real types must satisfy the interfaces; this fails to compile if not.
var (
	_ Source = (*imap.Client)(nil)
	_ Store  = (*store.Store)(nil)
)

// Counter counts the mail of one account.
type Counter struct {
	db        Store
	connect   Connect
	accountID int64
	self      string // the user's own address, lower case: mail from it is sent mail
	log       *slog.Logger
}

// New returns a Counter for the account with the given id. self is the
// user's own address.
func New(db Store, connect Connect, accountID int64, self string, log *slog.Logger) *Counter {
	if log == nil {
		log = slog.Default()
	}
	return &Counter{db: db, connect: connect, accountID: accountID, self: strings.ToLower(self), log: log}
}

// PeriodStart returns when a period of the given number of days begins that
// ends today: midnight in loc, days-1 days before today. A week is today and
// the six days before.
func PeriodStart(now time.Time, days int, loc *time.Location) time.Time {
	y, m, d := now.In(loc).Date()
	return time.Date(y, m, d-days+1, 0, 0, 0, 0, loc)
}

// mailboxes picks what to count. On Gmail that is All Mail, which holds
// every message but spam and trash, and Spam. Elsewhere it is INBOX, Sent,
// Archive and Junk. Mail that the user moves into folders of their own after
// it was counted stays counted.
func mailboxes(list []store.MailboxStats) []store.Mailbox {
	byRole := map[string]store.Mailbox{}
	for _, mb := range list {
		if _, seen := byRole[mb.Role]; mb.Role != "" && !seen {
			byRole[mb.Role] = mb.Mailbox
		}
	}
	roles := []string{"inbox", "sent", "archive", "junk"}
	if _, ok := byRole["all"]; ok {
		roles = []string{"all", "junk"}
	}
	var out []store.Mailbox
	for _, r := range roles {
		if mb, ok := byRole[r]; ok {
			out = append(out, mb)
		}
	}
	return out
}

// Count asks the mail server about every message that arrived since the
// given time and stores what it learns: the header fields of messages not
// counted yet, and which counted ones have been read since.
func (c *Counter) Count(ctx context.Context, since time.Time) error {
	list, err := c.db.ListMailboxes(ctx, c.accountID)
	if err != nil {
		return err
	}
	boxes := mailboxes(list)
	if len(boxes) == 0 {
		return ErrNothingToCount
	}

	src, done, err := c.connect(ctx)
	if err != nil {
		return err
	}
	defer done()

	start := time.Now()
	for _, mb := range boxes {
		n, err := c.countMailbox(ctx, src, mb, since)
		if err != nil {
			return fmt.Errorf("count %s: %w", mb.Name, err)
		}
		c.log.Info("counted mail", "mailbox", mb.Name, "new", n)
	}
	c.log.Info("count done", "since", since, "duration", time.Since(start).Round(time.Millisecond))
	return nil
}

// countMailbox counts one mailbox and returns how many messages were new to
// the count.
func (c *Counter) countMailbox(ctx context.Context, src Source, mb store.Mailbox, since time.Time) (int, error) {
	remote, err := src.Select(ctx, mb.Name)
	if err != nil {
		return 0, err
	}
	state, err := c.db.StatsState(ctx, mb.ID)
	if err != nil {
		return 0, err
	}
	if state.UIDValidity != remote.UIDValidity {
		// The first count, or the server renumbered the mailbox: the
		// stored UIDs mean nothing, start over.
		if err := c.db.ResetStats(ctx, mb.ID, remote.UIDValidity); err != nil {
			return 0, err
		}
	}

	// IMAP searches by day, in the server's time zone. A day early is
	// early enough in any time zone; the extra messages do no harm.
	uids, err := src.UIDsSince(ctx, since.Add(-24*time.Hour))
	if err != nil {
		return 0, err
	}
	counted, err := c.db.CountedUIDs(ctx, mb.ID, uids)
	if err != nil {
		return 0, err
	}

	var missing []uint32
	for _, uid := range uids {
		if !counted[uid] {
			missing = append(missing, uid)
		}
	}
	for batch := range slices.Chunk(missing, batchSize) {
		headers, err := src.Headers(ctx, batch, headerFields)
		if err != nil {
			return 0, err
		}
		msgs := make([]store.StatsMessage, len(headers))
		for i, h := range headers {
			msgs[i] = read(h, mb.Role, c.self)
		}
		if err := c.db.SaveStats(ctx, mb.ID, msgs); err != nil {
			return 0, err
		}
	}

	// Messages counted before may have been read since. Their flags are a
	// few bytes each, for the whole period in one command.
	if len(counted) > 0 {
		flags, err := src.Flags(ctx, uids[0])
		if err != nil {
			return 0, err
		}
		seen := make(map[uint32]bool, len(counted))
		for uid := range counted {
			if f, ok := flags[uid]; ok {
				seen[uid] = slices.Contains(f, `\Seen`)
			}
		}
		if err := c.db.SetStatsSeen(ctx, mb.ID, seen); err != nil {
			return 0, err
		}
	}

	if err := c.db.SetStatsCounted(ctx, mb.ID, since); err != nil {
		return 0, err
	}
	return len(missing), nil
}

// Report is the stats of a period, as the start page shows them.
type Report struct {
	Since time.Time // the period starts here and ends now
	// Complete is true when every message since Since has been counted.
	// Until a count has reached that far, the numbers are too low.
	Complete bool
	// CountedAt is when the mail server was last asked; zero if never.
	CountedAt   time.Time
	Kinds       map[string]int // messages by kind (Person, Newsletter, ...)
	Days        []Day          // every day of the period, oldest first
	Senders     []store.DomainCount
	SpamSenders []store.DomainCount
	Newsletters []store.NewsletterCount
}

// Day is what arrived on one day.
type Day struct {
	Date  string         // "2006-01-02"
	Kinds map[string]int // messages by kind
}

// Report returns the stats of what arrived since the given time, from what
// has been counted so far; it does not ask the mail server. Days begin at
// midnight in loc, which must be a location loaded by name (such as
// "Europe/Zagreb"): its name goes to the database.
func (c *Counter) Report(ctx context.Context, since time.Time, loc *time.Location) (Report, error) {
	list, err := c.db.ListMailboxes(ctx, c.accountID)
	if err != nil {
		return Report{}, err
	}
	r := Report{Since: since}

	// Complete if every mailbox counted reaches back to since. The oldest
	// count says how fresh the numbers are.
	boxes := mailboxes(list)
	r.Complete = len(boxes) > 0
	for i, mb := range boxes {
		state, err := c.db.StatsState(ctx, mb.ID)
		if err != nil {
			return Report{}, err
		}
		if state.Since.IsZero() || state.Since.After(since) {
			r.Complete = false
		}
		if i == 0 || state.CountedAt.Before(r.CountedAt) {
			r.CountedAt = state.CountedAt
		}
	}

	ms, err := c.db.MailStats(ctx, c.accountID, since, loc.String(), top)
	if err != nil {
		return Report{}, err
	}
	r.Kinds = ms.Kinds
	r.Senders = ms.Senders
	r.SpamSenders = ms.SpamSenders
	r.Newsletters = ms.Newsletters

	// Every day from since to today, the empty ones too: a chart needs them.
	byDate := map[string]map[string]int{}
	for _, d := range ms.Days {
		date := d.Day.Format(time.DateOnly)
		if byDate[date] == nil {
			byDate[date] = map[string]int{}
		}
		byDate[date][d.Kind] = d.Count
	}
	today := time.Now().In(loc).Format(time.DateOnly)
	for day := since.In(loc); ; day = day.AddDate(0, 0, 1) {
		date := day.Format(time.DateOnly)
		kinds := byDate[date]
		if kinds == nil {
			kinds = map[string]int{}
		}
		r.Days = append(r.Days, Day{Date: date, Kinds: kinds})
		if date >= today {
			break
		}
	}
	return r, nil
}
