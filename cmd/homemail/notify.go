package main

import (
	"context"
	"errors"
	"log/slog"
	"net/url"

	"github.com/vedranw/homemail/internal/config"
	"github.com/vedranw/homemail/internal/notify"
	"github.com/vedranw/homemail/internal/push"
	"github.com/vedranw/homemail/internal/store"
)

// newNotifier returns what announces new mail to the browsers that asked,
// signing with the server's push key.
func newNotifier(ctx context.Context, st *store.Store, cfg config.Config, logger *slog.Logger) (*notify.Notifier, error) {
	key, err := pushKey(ctx, st)
	if err != nil {
		return nil, err
	}
	sender := push.New(key, pushContact(cfg.HTTP.PublicURLs))
	return notify.New(st, sender, key.Public(), logger), nil
}

// keyStore is where the push key is kept: the database, or a fake in tests.
type keyStore interface {
	PushKey(ctx context.Context) ([]byte, error)
	AddPushKey(ctx context.Context, key []byte) error
}

// pushKey returns the server's push key, made on the first start and kept
// in the database: every browser's subscription is bound to it.
func pushKey(ctx context.Context, st keyStore) (*push.Key, error) {
	raw, err := st.PushKey(ctx)
	if errors.Is(err, store.ErrNotFound) {
		raw, err = addPushKey(ctx, st)
	}
	if err != nil {
		return nil, err
	}
	return push.ParseKey(raw)
}

// addPushKey makes a new key, keeps it and returns the one kept: ours, or
// that of a server that started at the same moment and came first.
//
// A function of its own and not inside pushKey's if: there, "key, err :=
// push.NewKey()" would declare a second err that hides pushKey's, and the
// ErrNotFound from before would survive the if.
func addPushKey(ctx context.Context, st keyStore) ([]byte, error) {
	key, err := push.NewKey()
	if err != nil {
		return nil, err
	}
	if err := st.AddPushKey(ctx, key.Bytes()); err != nil {
		return nil, err
	}
	return st.PushKey(ctx)
}

// pushContact is the address that goes to the push services with every
// push, for them to reach whoever runs the server: the first https address
// of PUBLIC_URL, or none. Apple's service wants one; the others do not.
func pushContact(public []*url.URL) string {
	for _, u := range public {
		if u.Scheme == "https" {
			return "https://" + u.Host
		}
	}
	return ""
}
