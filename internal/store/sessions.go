package store

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
)

// Session is a login in progress.
type Session struct {
	TokenHash []byte // what the login is known by, see CreateSession
	UserID    int64
	Username  string
	ExpiresAt time.Time
	IsAdmin   bool // the user may add and remove users
	// MustChangePassword: the user logged in with a password an admin made,
	// and may do nothing but choose their own.
	MustChangePassword bool
}

// CreateSession stores a new login. tokenHash is auth.HashToken of the
// cookie's token; the token itself is never stored.
func (s *Store) CreateSession(ctx context.Context, tokenHash []byte, userID int64, expires time.Time, userAgent string) error {
	_, err := s.pool.Exec(ctx, `
		INSERT INTO sessions (token_hash, user_id, expires_at, user_agent)
		VALUES ($1, $2, $3, $4)`,
		tokenHash, userID, expires, clean(userAgent))
	if err != nil {
		return fmt.Errorf("create session: %w", err)
	}
	return nil
}

// GetSession returns the login with this token hash, or ErrNotFound if there
// is none or it has expired.
func (s *Store) GetSession(ctx context.Context, tokenHash []byte) (Session, error) {
	sess := Session{TokenHash: tokenHash}
	err := s.pool.QueryRow(ctx, `
		SELECT s.user_id, u.username, s.expires_at, u.is_admin, u.must_change_password
		FROM sessions s JOIN users u ON u.id = s.user_id
		WHERE s.token_hash = $1 AND s.expires_at > now()`,
		tokenHash).Scan(&sess.UserID, &sess.Username, &sess.ExpiresAt, &sess.IsAdmin, &sess.MustChangePassword)
	if errors.Is(err, pgx.ErrNoRows) {
		return Session{}, fmt.Errorf("session: %w", ErrNotFound)
	}
	if err != nil {
		return Session{}, fmt.Errorf("get session: %w", err)
	}
	return sess, nil
}

// ExtendSession moves the login's expiry to expires.
func (s *Store) ExtendSession(ctx context.Context, tokenHash []byte, expires time.Time) error {
	_, err := s.pool.Exec(ctx, `UPDATE sessions SET expires_at = $2 WHERE token_hash = $1`, tokenHash, expires)
	if err != nil {
		return fmt.Errorf("extend session: %w", err)
	}
	return nil
}

// DeleteSession ends one login. Ending one that does not exist is no error.
func (s *Store) DeleteSession(ctx context.Context, tokenHash []byte) error {
	if _, err := s.pool.Exec(ctx, `DELETE FROM sessions WHERE token_hash = $1`, tokenHash); err != nil {
		return fmt.Errorf("delete session: %w", err)
	}
	return nil
}

// DeleteUserSessions ends every login of the user, on every device; used
// when the password changes. It returns how many there were.
func (s *Store) DeleteUserSessions(ctx context.Context, username string) (int, error) {
	tag, err := s.pool.Exec(ctx, `
		DELETE FROM sessions WHERE user_id = (SELECT id FROM users WHERE username = $1)`,
		NormalizeUsername(username))
	if err != nil {
		return 0, fmt.Errorf("delete sessions: %w", err)
	}
	return int(tag.RowsAffected()), nil
}

// DeleteExpiredSessions removes logins that have run out; they no longer
// work anyway, this only keeps the table small.
func (s *Store) DeleteExpiredSessions(ctx context.Context) (int, error) {
	tag, err := s.pool.Exec(ctx, `DELETE FROM sessions WHERE expires_at <= now()`)
	if err != nil {
		return 0, fmt.Errorf("delete expired sessions: %w", err)
	}
	return int(tag.RowsAffected()), nil
}
