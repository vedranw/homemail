package store

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5/pgxpool"
)

// maxConns caps the connection pool. Every Postgres connection costs memory
// on the server, and this program never needs more than a few at once: no
// query takes long, and nothing may keep a connection for longer than that.
// The sync locks, which are held for minutes, have one of their own (see
// LockSync).
const maxConns = 5

// ErrNotFound is returned when a requested row does not exist.
var ErrNotFound = errors.New("not found")

// Store keeps accounts, mailboxes and messages in Postgres. It is safe for
// concurrent use: the pool hands each call its own connection.
type Store struct {
	pool  *pgxpool.Pool
	locks syncLocks
}

// New connects to the database. It checks the connection right away, so a
// wrong URL or a stopped database fails here and not at the first query.
// The caller must call Close.
func New(ctx context.Context, databaseURL string) (*Store, error) {
	cfg, err := pgxpool.ParseConfig(databaseURL)
	if err != nil {
		// The parse error can quote the URL, which contains the password.
		return nil, errors.New("parse database url: invalid format")
	}
	cfg.MaxConns = maxConns

	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		return nil, fmt.Errorf("create connection pool: %w", err)
	}
	if err := pool.Ping(ctx); err != nil {
		pool.Close()
		return nil, fmt.Errorf("connect to database: %w", err)
	}
	return &Store{
		pool:  pool,
		locks: syncLocks{turn: make(chan struct{}, 1), held: make(map[int64]bool)},
	}, nil
}

// Close releases all connections of the pool. The one of the sync locks
// closes when the last sync unlocks.
func (s *Store) Close() {
	s.pool.Close()
}

// Ping checks that the database still answers.
func (s *Store) Ping(ctx context.Context) error {
	return s.pool.Ping(ctx)
}
