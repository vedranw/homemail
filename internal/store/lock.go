package store

import (
	"context"
	"errors"
	"fmt"
)

// syncLockClass is the first half of this program's advisory lock keys. The
// keys are shared by everything that uses the database, so a fixed number of
// our own keeps them apart from other programs' ("mail" in ASCII).
const syncLockClass = 0x6d61696c

// ErrLocked is returned by LockSync when another sync of the account holds
// the lock.
var ErrLocked = errors.New("another sync of this account is running")

// LockSync takes the account's sync lock, so that no second sync of the same
// account runs at the same time, also not in another process: the sync
// command next to the server, or a second server. It returns ErrLocked at
// once if the lock is taken; it never waits. unlock must be called when the
// sync is done.
//
// It is a Postgres advisory lock: a lock on a number of our choosing, held by
// one database session. The session is one connection of the pool, kept
// aside until unlock. If the program dies, Postgres ends the session and the
// lock goes with it, so a crash never leaves the account locked.
func (s *Store) LockSync(ctx context.Context, accountID int64) (unlock func(), err error) {
	conn, err := s.pool.Acquire(ctx)
	if err != nil {
		return nil, fmt.Errorf("lock sync: %w", err)
	}

	var ok bool
	err = conn.QueryRow(ctx, `SELECT pg_try_advisory_lock($1, $2)`, syncLockClass, int32(accountID)).Scan(&ok)
	if err != nil {
		conn.Release()
		return nil, fmt.Errorf("lock sync: %w", err)
	}
	if !ok {
		conn.Release()
		return nil, ErrLocked
	}

	return func() {
		// Unlock on the same session, even if ctx has ended meanwhile.
		_, _ = conn.Exec(context.Background(), `SELECT pg_advisory_unlock($1, $2)`, syncLockClass, int32(accountID))
		conn.Release()
	}, nil
}
