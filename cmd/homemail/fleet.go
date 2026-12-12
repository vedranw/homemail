package main

import (
	"context"
	"log/slog"
	"net"
	"sync"

	"github.com/vedranw/homemail/internal/accounts"
	"github.com/vedranw/homemail/internal/api"
	"github.com/vedranw/homemail/internal/config"
	"github.com/vedranw/homemail/internal/events"
	"github.com/vedranw/homemail/internal/notify"
	"github.com/vedranw/homemail/internal/secret"
	"github.com/vedranw/homemail/internal/store"
)

// fleet is the accounts the server works for, with the work running for
// each. Requests read it while another request adds or removes an account,
// so a mutex guards the list. It is what the API knows as api.Accounts.
type fleet struct {
	ctx    context.Context // the server's: added accounts run until it ends
	cfg    config.Config
	st     *store.Store
	box    *secret.Box // nil without SECRET_KEY: nothing can be added
	broker *events.Broker
	notes  *notify.Notifier
	log    *slog.Logger

	mu   sync.Mutex
	runs []*accountRun // the .env account first
}

var _ api.Accounts = (*fleet)(nil)

// newFleet starts the given accounts.
func newFleet(ctx context.Context, list []accounts.Account, cfg config.Config, st *store.Store,
	broker *events.Broker, notes *notify.Notifier, logger *slog.Logger) (*fleet, error) {
	f := &fleet{ctx: ctx, cfg: cfg, st: st, broker: broker, notes: notes, log: logger}
	if cfg.SecretKey != nil {
		box, err := secret.New(cfg.SecretKey)
		if err != nil {
			return nil, err
		}
		f.box = box
	}
	for _, acct := range list {
		f.runs = append(f.runs, startAccount(ctx, acct, cfg, st, broker, notes, logger))
		logger.Info("serving account", "account", acct.ID, "from_config", acct.FromConfig)
	}
	return f, nil
}

func (f *fleet) List() []*api.Account {
	f.mu.Lock()
	defer f.mu.Unlock()
	list := make([]*api.Account, len(f.runs))
	for i, r := range f.runs {
		list[i] = r.api
	}
	return list
}

func (f *fleet) Get(id int64) (*api.Account, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, r := range f.runs {
		if r.acct.ID == id {
			return r.api, true
		}
	}
	return nil, false
}

func (f *fleet) Discover(ctx context.Context, email string) (accounts.Discovery, error) {
	return accounts.Discover(ctx, net.DefaultResolver, email)
}

// Add checks that the account can log in, stores it with its password
// encrypted and starts its work at once: it syncs right away, without a
// restart of the server.
func (f *fleet) Add(ctx context.Context, in accounts.Input) (*api.Account, error) {
	if f.box == nil {
		return nil, accounts.ErrNoKey
	}
	a, err := accounts.Prepare(ctx, net.DefaultResolver, in)
	if err != nil {
		return nil, err
	}
	// Before logging in, which takes seconds: is the address taken? A
	// former .env account with it is taken over, with its mail.
	place, err := accounts.Place(ctx, f.st, f.cfg, a.Email, a.Owner)
	if err != nil {
		return nil, err
	}
	if err := accounts.Check(ctx, a); err != nil {
		return nil, err
	}
	if a.ID, err = accounts.Save(ctx, f.st, f.box, place, a); err != nil {
		return nil, err
	}

	r := startAccount(f.ctx, a, f.cfg, f.st, f.broker, f.notes, f.log)
	f.mu.Lock()
	f.runs = append(f.runs, r)
	f.mu.Unlock()
	f.log.Info("serving account", "account", a.ID, "from_config", false)
	return r.api, nil
}

// Remove stops the account's work and deletes it with its local copy of the
// mail. An account that is stored but does not run, for want of the right
// SECRET_KEY, can be removed too.
func (f *fleet) Remove(ctx context.Context, id int64) error {
	f.mu.Lock()
	var run *accountRun
	for i, r := range f.runs {
		if r.acct.ID == id {
			if r.acct.FromConfig {
				f.mu.Unlock()
				return accounts.ErrFromConfig
			}
			run = r
			// Out of the list first: new requests no longer find it.
			f.runs = append(f.runs[:i:i], f.runs[i+1:]...)
			break
		}
	}
	f.mu.Unlock()

	if run != nil {
		// Waits for a running sync and for requests that hold one of its
		// connections; their mail is deleted only after.
		run.stop()
	}
	return f.st.DeleteAccount(ctx, id)
}

// Reorder puts the accounts in the order of ids, which must name each of
// them once, and keeps that order in the database for the next start.
func (f *fleet) Reorder(ctx context.Context, ids []int64) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	have := make([]int64, len(f.runs))
	byID := make(map[int64]*accountRun, len(f.runs))
	for i, r := range f.runs {
		have[i] = r.acct.ID
		byID[r.acct.ID] = r
	}
	if err := accounts.CheckOrder(have, ids); err != nil {
		return err
	}
	if err := f.st.SetAccountOrder(ctx, ids); err != nil {
		return err
	}
	for i, id := range ids {
		f.runs[i] = byID[id]
	}
	return nil
}

// stopAll ends the work of every account. Call it after the HTTP server
// has stopped taking requests.
func (f *fleet) stopAll() {
	f.mu.Lock()
	runs := f.runs
	f.mu.Unlock()
	for _, r := range runs {
		r.stop()
	}
}
