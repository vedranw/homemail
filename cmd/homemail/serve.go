package main

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"net"
	"net/http"
	"os"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/vedranw/homemail/internal/accounts"
	"github.com/vedranw/homemail/internal/api"
	"github.com/vedranw/homemail/internal/auth"
	"github.com/vedranw/homemail/internal/config"
	"github.com/vedranw/homemail/internal/events"
	"github.com/vedranw/homemail/internal/update"
	"github.com/vedranw/homemail/internal/version"
	"github.com/vedranw/homemail/web"
)

const (
	// readHeaderTimeout stops a client that opens a connection and then sends
	// its request headers very slowly from holding the connection forever.
	readHeaderTimeout = 10 * time.Second

	// idleTimeout closes a kept-alive connection on which no request came
	// for this long. There is no write timeout: the event stream
	// (/api/events) stays open as long as the page does.
	idleTimeout = 2 * time.Minute

	// shutdownTimeout is how long requests that are still running get to
	// finish after Ctrl+C before the server closes their connections.
	shutdownTimeout = 10 * time.Second
)

// serve runs the HTTP API until ctx is cancelled (Ctrl+C), then shuts down
// gracefully: it stops accepting connections and lets running requests finish.
func serve(ctx context.Context, cfg config.Config) error {
	st, err := openStore(ctx, cfg)
	if err != nil {
		return err
	}
	defer st.Close()

	logger := slog.New(slog.NewTextHandler(os.Stderr, nil))
	gin.SetMode(gin.ReleaseMode) // no debug output about routes

	// Without a user nobody could log in to the web interface. A setup code
	// lets the first one be created there; it is written to the log below,
	// once the addresses are known.
	setupCode := ""
	if n, err := st.CountUsers(ctx); err != nil {
		return err
	} else if n == 0 {
		if setupCode, err = auth.NewSetupCode(); err != nil {
			return err
		}
	}
	if n, err := st.DeleteExpiredSessions(ctx); err == nil && n > 0 {
		logger.Info("removed expired logins", "count", n)
	}

	// The key that keeps the passwords of the accounts added here: without
	// SECRET_KEY, made the first time and kept in a file, so nobody has to
	// make one by hand. If that fails, the accounts that need no key still
	// run.
	made, keyErr := cfg.EnsureSecretKey()
	if made {
		logger.Warn("made a new secret key for the passwords of mail accounts; back it up with the database",
			"file", cfg.SecretKeyFile)
	}

	// Every account: the one in .env first, then those added with
	// add-account. One that cannot log in for want of the key is left
	// out; the others still run.
	list, skipped, err := accounts.All(ctx, st, cfg)
	if err != nil {
		return err
	}
	if skipped != nil {
		logger.Warn("some accounts are left out", "err", skipped)
	}
	if keyErr != nil {
		if len(list) == 0 {
			// Nothing could ever be added: no point in running.
			return fmt.Errorf("no mail account yet, and no secret key to add one with: %w", keyErr)
		}
		logger.Warn("no secret key, so no account can be added", "err", keyErr)
	}
	if len(list) == 0 {
		logger.Info("no mail account yet; add one in the web interface, under Accounts")
	}

	webFiles, err := interfaceFiles(cfg.HTTP.WebDir, logger)
	if err != nil {
		return err
	}

	// News for the browsers: each finished sync is published, and every open
	// /api/events stream passes it on.
	broker := &events.Broker{}
	// Notifications of new mail, for browsers that asked, also when no page
	// of the interface is open.
	notifier, err := newNotifier(ctx, st, cfg, logger)
	if err != nil {
		return err
	}

	// Each account syncs, watches for new mail and keeps its connections on
	// its own; accounts added while the server runs start at once.
	// stopAll ends that. The normal shutdown below calls it after the HTTP
	// server has stopped; the defer covers returning early with an error.
	// Defers run last first, so it runs before the earlier "defer
	// st.Close()": the syncs stop while the database is still open.
	accts, err := newFleet(ctx, list, cfg, st, broker, notifier, logger)
	if err != nil {
		return err
	}
	defer accts.stopAll()
	if cfg.Sync.Interval > 0 {
		logger.Info("syncing automatically", "every", cfg.Sync.Interval)
	}

	// The admin's Updates dialog: GitHub is asked only when they look.
	var releases *update.Checker
	if cfg.Update.Check {
		releases = update.NewChecker(update.ReleasesURL, version.String())
	}

	srv := &http.Server{
		Handler: api.NewRouter(api.Options{
			Store:    st,
			Accounts: accts,
			Web:      webFiles,
			Events:   broker,
			Log:      logger,

			Notifications: notifier,

			PublicURLs:     cfg.HTTP.PublicURLs,
			TrustedProxies: cfg.HTTP.TrustedProxies,
			SetupCode:      setupCode,

			Releases: releases,
			Updater:  update.Updater{Dir: cfg.Update.Dir},
		}),
		ReadHeaderTimeout: readHeaderTimeout,
		IdleTimeout:       idleTimeout,
	}
	// Shutdown waits for every running request to end, but an event stream
	// never ends by itself. Closing the broker ends them all.
	srv.RegisterOnShutdown(broker.Close)

	// Listen first, so a taken port is reported here, before we say we run.
	ln, err := net.Listen("tcp", cfg.HTTP.Addr)
	if err != nil {
		return fmt.Errorf("listen on %s: %w", cfg.HTTP.Addr, err)
	}

	// Serve blocks until the server stops, so it runs in its own goroutine.
	// The channel has room for one value, so the goroutine never blocks on
	// sending even when nobody reads any more.
	serveErr := make(chan error, 1)
	go func() {
		serveErr <- srv.Serve(ln)
	}()
	logger.Info("listening", "url", "http://"+ln.Addr().String(), "version", version.String())
	for _, u := range cfg.HTTP.PublicURLs {
		logger.Info("reachable at", "url", u.String())
	}
	if setupCode != "" {
		// Last, so it is easy to find. Whoever reads the log runs the
		// server, so may make the first user; the code works once.
		logger.Warn("no user yet: open the web interface and create the first one with this setup code "+
			"(or use: homemail passwd <username>)", "setup_code", setupCode)
	}

	select {
	case err := <-serveErr:
		// Serve stopped on its own, which only happens on an error.
		return fmt.Errorf("http server: %w", err)
	case <-ctx.Done():
	}

	logger.Info("shutting down")
	// ctx is already cancelled, so the shutdown needs a fresh deadline.
	shutdownCtx, cancel := context.WithTimeout(context.Background(), shutdownTimeout)
	defer cancel()
	if err := srv.Shutdown(shutdownCtx); err != nil {
		return fmt.Errorf("http shutdown: %w", err)
	}
	// After Shutdown, Serve returns http.ErrServerClosed; anything else is a
	// real error.
	if err := <-serveErr; !errors.Is(err, http.ErrServerClosed) {
		return fmt.Errorf("http server: %w", err)
	}
	// A sync may still be running; it stops after the batch it is on.
	accts.stopAll()
	logger.Info("stopped")
	return nil
}

// interfaceFiles returns the browser interface: the copy built into the
// program, or with WEB_DIR the files in that folder, read anew on every
// request, so a change to the CSS or JavaScript shows on the next reload.
func interfaceFiles(dir string, logger *slog.Logger) (fs.FS, error) {
	if dir == "" {
		return web.FS, nil
	}
	info, err := os.Stat(dir)
	if err != nil || !info.IsDir() {
		return nil, fmt.Errorf("WEB_DIR %q is not a folder", dir)
	}
	logger.Info("serving the interface from disk", "dir", dir)
	return os.DirFS(dir), nil
}
