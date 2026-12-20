package store

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
)

// syncLockClass is the first half of this program's advisory lock keys. The
// keys are shared by everything that uses the database, so a fixed number of
// our own keeps them apart from other programs' ("mail" in ASCII).
const syncLockClass = 0x6d61696c

// lockTimeout bounds one step on the connection of the sync locks. Taking a
// lock never waits for another, so only a database that stopped answering
// comes near it.
const lockTimeout = 30 * time.Second

// ErrLocked is returned by LockSync when another sync of the account holds
// the lock.
var ErrLocked = errors.New("another sync of this account is running")

// syncLocks are the sync locks this process holds, all on one connection.
type syncLocks struct {
	// turn guards the fields below: whoever put the value in has them. A
	// channel and not a sync.Mutex, so that waiting can end with a context.
	turn chan struct{}
	held map[int64]bool // by account id
	conn *pgx.Conn      // nil while no lock is held
}

// LockSync takes the account's sync lock, so that no second sync of the same
// account runs at the same time, also not in another process: the sync
// command next to the server, or a second server. It returns ErrLocked at
// once if the lock is taken; it does not wait for it. unlock must be called
// once, when the sync is done.
//
// It is a Postgres advisory lock: a lock on a number of our choosing, held by
// one database session. The session is a connection outside the pool, which
// all locks of this process share: a sync can take minutes, and if each kept
// a connection of the pool, a few accounts would leave none for the queries.
// It opens with the first lock and closes after the last. If the program
// dies, Postgres ends the session and the locks go with it, so a crash never
// leaves an account locked.
//
// To its own session Postgres gives the same lock again and again, so within
// this process held is what keeps a second sync out. It still does if the
// connection breaks during a sync; other processes can take the lock then.
func (s *Store) LockSync(ctx context.Context, accountID int64) (unlock func(), err error) {
	l := &s.locks
	select {
	case l.turn <- struct{}{}:
	case <-ctx.Done():
		return nil, fmt.Errorf("lock sync: %w", ctx.Err())
	}
	defer func() { <-l.turn }()

	if l.held[accountID] {
		return nil, ErrLocked
	}
	defer l.closeUnused() // which it is if this lock would be the first, but fails

	if l.conn == nil || l.conn.IsClosed() {
		conn, err := pgx.ConnectConfig(ctx, s.pool.Config().ConnConfig)
		if err != nil {
			return nil, fmt.Errorf("lock sync: %w", err)
		}
		l.conn = conn
	}

	// Not on ctx: pgx closes a connection whose context ends during a query,
	// and the locks of all other accounts would go with it.
	lockCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), lockTimeout)
	defer cancel()
	var ok bool
	err = l.conn.QueryRow(lockCtx, `SELECT pg_try_advisory_lock($1, $2)`, syncLockClass, int32(accountID)).Scan(&ok)
	if err != nil {
		return nil, fmt.Errorf("lock sync: %w", err)
	}
	if !ok {
		return nil, ErrLocked
	}
	l.held[accountID] = true
	return func() { l.unlock(accountID) }, nil
}

// unlock gives the account's lock back, even if the sync's context has ended
// meanwhile.
func (l *syncLocks) unlock(accountID int64) {
	l.turn <- struct{}{}
	defer func() { <-l.turn }()
	delete(l.held, accountID)

	// Also before closing the connection, which would free the lock too, but
	// only once Postgres notices: the next sync may start right away. An
	// error means that the connection broke, and the lock went with it.
	ctx, cancel := context.WithTimeout(context.Background(), lockTimeout)
	defer cancel()
	_, _ = l.conn.Exec(ctx, `SELECT pg_advisory_unlock($1, $2)`, syncLockClass, int32(accountID))
	l.closeUnused()
}

// closeUnused closes the connection if no lock is held. The caller has the
// turn.
func (l *syncLocks) closeUnused() {
	if l.conn == nil || len(l.held) > 0 {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), lockTimeout)
	defer cancel()
	_ = l.conn.Close(ctx)
	l.conn = nil
}
