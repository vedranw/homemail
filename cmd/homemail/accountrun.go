package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/vedranw/homemail/internal/accounts"
	"github.com/vedranw/homemail/internal/actions"
	"github.com/vedranw/homemail/internal/api"
	"github.com/vedranw/homemail/internal/calendar"
	"github.com/vedranw/homemail/internal/config"
	"github.com/vedranw/homemail/internal/events"
	"github.com/vedranw/homemail/internal/imap"
	"github.com/vedranw/homemail/internal/mail"
	"github.com/vedranw/homemail/internal/notify"
	"github.com/vedranw/homemail/internal/pool"
	"github.com/vedranw/homemail/internal/search"
	"github.com/vedranw/homemail/internal/sender"
	"github.com/vedranw/homemail/internal/stats"
	"github.com/vedranw/homemail/internal/store"
	"github.com/vedranw/homemail/internal/syncer"
)

// accountRun is the work the server does for one mail account: syncing it
// on a timer and when asked, watching its INBOX for new mail, and keeping
// the IMAP connections that requests borrow. Every account has its own, so
// a slow server or a long sync of one account never holds up another.
type accountRun struct {
	acct   accounts.Account
	api    *api.Account // what the API works with it through
	runner *syncer.Runner
	// calendars syncs the account's calendars after each sync of its mail;
	// nil if its provider has none we know of.
	calendars *syncer.Runner
	counter   *stats.Counter
	older     api.FetchOlder

	// One connection for changes (mark as read, move, delete): each is one
	// command on a connection kept open. A second one for attachments left
	// on the server, since passing on a 20 MB file takes half a minute and
	// a click on "mark as read" meanwhile should not wait for it. A third
	// one for counting the start page's numbers, for the same reason.
	actions  *pool.Single[*imap.Client]
	download *pool.Single[*imap.Client]
	stats    *pool.Single[*imap.Client]
	// And one kept for the syncs, every few minutes: logging in costs a
	// second, and when Gmail is asked to often, several. Its extra
	// connections for a first sync (syncer.Options.Connect) log in anew.
	syncs *pool.Single[*imap.Client]

	cancel    context.CancelFunc // stops the syncs and the watcher
	watchDone chan struct{}      // closed when the watcher has stopped
	stopOnce  sync.Once
	log       *slog.Logger
}

// startAccount starts the work for one account. It runs until ctx ends or
// stop is called.
func startAccount(ctx context.Context, acct accounts.Account, cfg config.Config, st *store.Store,
	broker *events.Broker, notes *notify.Notifier, logger *slog.Logger) *accountRun {
	logger = logger.With("account", acct.ID)
	ctx, cancel := context.WithCancel(ctx)
	r := &accountRun{acct: acct, cancel: cancel, watchDone: make(chan struct{}), log: logger}

	// Every new connection for changes selects INBOX at once, so the first
	// action on it does not wait for that.
	r.actions = pool.New(func(ctx context.Context) (*imap.Client, error) {
		c, err := imap.Dial(ctx, acct.IMAP)
		if err != nil {
			return nil, err
		}
		if err := c.SelectForChanges(ctx, mailbox); err != nil {
			c.Close()
			return nil, err
		}
		return c, nil
	})

	// Syncs run in the background, one at a time, on the account's context.
	// Mail of blocked senders leaves over the connection for changes: the
	// sync is still using its own.
	r.syncs = pool.New(func(ctx context.Context) (*imap.Client, error) { return imap.Dial(ctx, acct.IMAP) })
	sweep := func(ctx context.Context) int {
		return sweepBlocked(ctx, st, acct.ID, connectActions(r.actions, st, acct.ID), logger)
	}
	mailSync := apiSync(cfg, acct, st, broker, notes, pooled(r.syncs), sweep, logger)
	var calendarWriter api.Calendar // nil without calendars
	if cals := newCalendars(acct, st, logger); cals != nil {
		cals.changed = func(res calendar.Result) {
			broker.Publish(events.Event{Name: "calendar", Data: events.CalendarSynced{
				Account: acct.ID, Saved: res.Saved, Removed: res.Removed,
			}})
		}
		r.calendars = syncer.NewRunner(ctx, cals.syncInBackground, calendarTimeout)
		calendarWriter = &calendar.Writer{Server: cals.client, Copy: st, Log: logger, Changed: func() {
			cals.changed(calendar.Result{}) // for the other open pages
			r.calendars.Start()
		}, Self: calendar.Person{Email: strings.ToLower(acct.Address())}}
	}
	r.runner = syncer.NewRunner(ctx, func(ctx context.Context) (syncer.Result, error) {
		res, err := mailSync(ctx)
		// The calendars follow on a runner of their own: the mail is done
		// and says so, and the next sync of it does not wait for them.
		if r.calendars != nil {
			r.calendars.Start()
		}
		return res, err
	}, syncTimeout)
	// Watch INBOX over a connection of its own: the server reports new mail
	// as it arrives (IMAP IDLE), and a sync fetches it within seconds.
	go func() {
		defer close(r.watchDone)
		dial := func(ctx context.Context) (syncer.ChangeSource, error) {
			c, err := imap.DialWatching(ctx, acct.IMAP)
			if err != nil {
				// Not "return c, err": a nil *imap.Client in an interface
				// is not a nil interface, and the caller would use it.
				return nil, err
			}
			return c, nil
		}
		syncer.Watch(ctx, dial, mailbox, r.runner.Start, logger)
	}()
	if cfg.Sync.Interval > 0 {
		// Sync now, and then on a timer. The Sync button still works: it
		// starts one in between.
		r.runner.Every(cfg.Sync.Interval)
	}

	// These two connect when first needed.
	dial := func(ctx context.Context) (*imap.Client, error) { return imap.Dial(ctx, acct.IMAP) }
	r.download = pool.New(dial)
	r.stats = pool.New(dial)

	r.counter = stats.New(st, connectStats(r.stats), acct.ID, acct.Address(), logger)
	r.older = fetchOlder(acct.IMAP, st, acct.ID, logger)
	r.api = &api.Account{
		ID:         acct.ID,
		Email:      acct.Email,
		Name:       acct.Name,
		FromConfig: acct.FromConfig,
		Owner:      acct.Owner,
		Servers:    acct.Servers(),
		Self:       mail.Address{Email: acct.Address()},
		Connect:    connectActions(r.actions, st, acct.ID),
		Download:   connectActions(r.download, st, acct.ID),
		Mailer:     sender.New(acct.SMTP),
		Sync:       r.runner,
		Older:      r.older,
		Stats:      r.counter,
		Calendar:   calendarWriter,

		SearchServer: searchServer(acct.IMAP, st, acct.ID, logger),
	}
	r.api.SaveSent.Store(acct.SavesSent())

	// Log in right away, in the background, so the first action does not
	// wait a second for it.
	go func() {
		_, release, err := r.actions.Get(ctx)
		if err != nil {
			logger.Warn("connect to the mail server", "err", err)
			return
		}
		release()
	}()
	return r
}

// stop ends the account's work: a running sync stops after the batch it is
// on, the watcher hangs up and the connections close. Call it after the
// HTTP server has stopped taking requests, which borrow the connections.
// Calling it again does nothing.
func (r *accountRun) stop() {
	r.stopOnce.Do(func() {
		r.cancel()
		<-r.watchDone // the watcher may still ask for a sync; after this it cannot
		r.runner.Wait()
		if r.calendars != nil {
			r.calendars.Wait() // none begins any more: the context is over
		}
		for name, p := range map[string]*pool.Single[*imap.Client]{
			"changes": r.actions, "attachments": r.download, "stats": r.stats, "syncs": r.syncs,
		} {
			if err := p.Close(); err != nil {
				r.log.Warn("close imap connection", "for", name, "err", err)
			}
		}
	})
}

// apiSync is what a sync started from the API or the timer does: the same
// as the sync command, for one account. Nobody waits for its answer, so a
// failure is logged here. A sync already running elsewhere (the sync
// command) is not a failure: that one brings the mail.
//
// After INBOX, sweep takes the mail of blocked senders out of it and says
// how many messages left. Only then are the browsers that asked told about
// new mail, so not about those. Both also when this sync found nothing new:
// what the sync command brought in meanwhile is seen to then.
func apiSync(cfg config.Config, acct accounts.Account, st *store.Store, broker *events.Broker,
	notes *notify.Notifier, connect connector, sweep func(context.Context) int, logger *slog.Logger) syncer.RunFunc {
	return func(ctx context.Context) (syncer.Result, error) {
		onDone := func(mailbox string, res syncer.Result) {
			if strings.EqualFold(mailbox, "INBOX") {
				res.Removed += sweep(ctx)
			}
			if res.New+res.Updated+res.Removed > 0 {
				broker.Publish(events.Event{Name: "mailbox", Data: events.MailboxSynced{
					Account: acct.ID, Mailbox: mailbox, New: res.New, Updated: res.Updated, Removed: res.Removed,
				}})
			}
			if strings.EqualFold(mailbox, "INBOX") {
				notes.NewMail(ctx, acct.ID, mailbox)
			}
		}
		res, err := runSync(ctx, cfg, acct, st, logger, connect, onDone)
		if errors.Is(err, store.ErrLocked) {
			logger.Info("sync skipped: another sync of this account is running")
			return syncer.Result{}, nil
		}
		if err != nil {
			logger.Error("sync failed", "new_before_error", res.New, "err", err)
		}
		broker.Publish(events.Event{Name: "sync", Data: events.SyncDone{
			Account: acct.ID,
			New:     res.New,
			Updated: res.Updated,
			Removed: res.Removed,
			Failed:  err != nil,
		}})
		return res, err
	}
}

// sweepTimeout bounds moving the mail of blocked senders after a sync,
// which waits for it.
const sweepTimeout = time.Minute

// blockedStore finds the mail of blocked senders; see store.BlockedInInbox.
type blockedStore interface {
	BlockedInInbox(ctx context.Context, accountID int64) ([]int64, error)
}

// sweepBlocked moves the mail in the account's INBOX from senders its user
// blocked to Spam, and returns how many messages it moved. What fails is
// logged and stays in INBOX: the sweep after the next sync finds it again.
func sweepBlocked(ctx context.Context, db blockedStore, accountID int64, connect api.Connect, logger *slog.Logger) int {
	ctx, cancel := context.WithTimeout(ctx, sweepTimeout)
	defer cancel()
	ids, err := db.BlockedInInbox(ctx, accountID)
	if err != nil {
		logger.Error("look for mail of blocked senders", "err", err)
		return 0
	}
	if len(ids) == 0 {
		return 0 // nearly always, and without asking the mail server
	}
	act, release, err := connect(ctx)
	if err != nil {
		logger.Warn("connect to move mail of blocked senders", "messages", len(ids), "err", err)
		return 0
	}
	defer release()
	done, failed, _ := act.SpamOf(ctx, ids)
	for _, err := range failed { // one of the reasons: mostly they are the same
		logger.Warn("move mail of blocked senders to Spam", "failed", len(failed), "err", err)
		break
	}
	if len(done) > 0 {
		logger.Info("moved mail of blocked senders to Spam", "messages", len(done))
	}
	return len(done)
}

// pooled is the connector that borrows the pool's connection and gives it
// back after, logged in for the next sync. A connection that broke during a
// sync is replaced by the pool the next time.
func pooled(p *pool.Single[*imap.Client]) connector {
	return func(ctx context.Context) (*imap.Client, func(), error) {
		c, release, err := p.Get(ctx)
		if err != nil {
			return nil, nil, err
		}
		return c, release, nil
	}
}

// fetchOlder returns the api.FetchOlder for one account: syncer.Backfill
// over a connection of its own. Not the pool's: downloading a page of whole
// messages takes seconds, and meanwhile marking a mail as read would wait.
//
// One runs at a time. Two at once, say from two open tabs, would both ask
// for the same page; the second one waits and then gets the page after.
func fetchOlder(imapCfg config.IMAP, st *store.Store, accountID int64, logger *slog.Logger) api.FetchOlder {
	// A channel with room for one value works as a lock that, unlike
	// sync.Mutex, a waiting request can give up when its context ends.
	turn := make(chan struct{}, 1)
	return func(ctx context.Context, mailbox string, n int) (int, bool, error) {
		select {
		case turn <- struct{}{}: // our turn
		case <-ctx.Done():
			return 0, false, ctx.Err()
		}
		defer func() { <-turn }()

		client, closeIMAP, err := connectIMAP(ctx, imapCfg)
		if err != nil {
			return 0, false, err
		}
		defer closeIMAP()

		s := syncer.New(client, st, accountID, syncer.Options{Logger: logger})
		return s.Backfill(ctx, mailbox, n)
	}
}

// searchServer returns the api.SearchServer of one account: syncer's
// SearchServer, over a connection of its own, in the mailboxes worth
// searching (see serverSearchMailboxes). One runs at a time, like
// fetchOlder.
func searchServer(imapCfg config.IMAP, st *store.Store, accountID int64, logger *slog.Logger) api.SearchServer {
	turn := make(chan struct{}, 1)
	return func(ctx context.Context, q search.Query, max int) (int, bool, error) {
		select {
		case turn <- struct{}{}:
		case <-ctx.Done():
			return 0, false, ctx.Err()
		}
		defer func() { <-turn }()

		list, err := st.ListMailboxes(ctx, accountID)
		if err != nil {
			return 0, false, err
		}
		names := serverSearchMailboxes(list, q.In)
		if len(names) == 0 {
			return 0, false, nil
		}
		client, closeIMAP, err := connectIMAP(ctx, imapCfg)
		if err != nil {
			return 0, false, err
		}
		defer closeIMAP()

		s := syncer.New(client, st, accountID, syncer.Options{Logger: logger})
		cr := q.Server()
		stored, more := 0, false
		for _, name := range names {
			if stored >= max {
				return stored, true, nil
			}
			n, m, err := s.SearchServer(ctx, name, cr, max-stored)
			stored, more = stored+n, more || m
			switch {
			case errors.Is(err, syncer.ErrNotSynced), errors.Is(err, imap.ErrUIDValidityChanged):
				// Not ready yet, or renumbered: the next sync sorts it out.
				logger.Info("search on the server skips a mailbox", "mailbox", name, "err", err)
			case err != nil:
				return stored, more, fmt.Errorf("%s: %w", name, err)
			}
		}
		return stored, more, nil
	}
}

// serverSearchMailboxes picks where to search on the mail server: the
// mailbox in: names, or else Gmail's All Mail, which holds all the rest,
// or else every mailbox but trash, spam and drafts. Gmail's Starred and
// Important only repeat messages that are in All Mail.
func serverSearchMailboxes(list []store.MailboxStats, in string) []string {
	var names []string
	if in != "" {
		for _, mb := range list {
			if search.MailboxMatches(in, mb.Name, mb.Role) {
				names = append(names, mb.Name)
			}
		}
		return names
	}
	for _, mb := range list {
		if mb.Role == "all" {
			return []string{mb.Name}
		}
	}
	for _, mb := range list {
		switch mb.Role {
		case "trash", "junk", "drafts", "flagged", "important":
		default:
			names = append(names, mb.Name)
		}
	}
	return names
}

// connectActions returns the api.Connect the server uses: the pool's shared
// IMAP connection, lent to one request at a time. A new connection and login
// cost about a second with Gmail; on a kept connection a change is one
// command. "Closing" gives the connection back to the pool.
func connectActions(p *pool.Single[*imap.Client], st *store.Store, accountID int64) api.Connect {
	return func(ctx context.Context) (api.Actions, func(), error) {
		client, release, err := p.Get(ctx)
		if err != nil {
			return nil, nil, err
		}
		return actions.New(client, st, accountID), release, nil
	}
}

// connectStats returns the stats.Connect the server uses: the pool's
// connection, lent to one count at a time. A second count, from another tab,
// waits for the first and then finds little left to do.
func connectStats(p *pool.Single[*imap.Client]) stats.Connect {
	return func(ctx context.Context) (stats.Source, func(), error) {
		client, release, err := p.Get(ctx)
		if err != nil {
			return nil, nil, err
		}
		return client, release, nil
	}
}

// The IMAP client must have what the pool needs; this fails to compile if not.
var _ pool.Conn = (*imap.Client)(nil)
