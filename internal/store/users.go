package store

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

// User is someone who may log in to the web interface. Each user has mail
// accounts of their own; an admin also adds and removes users.
type User struct {
	ID           int64
	Username     string
	PasswordHash string // argon2id, from auth.HashPassword
	IsAdmin      bool
	// MustChangePassword is set for a password an admin made: the user
	// chooses their own before anything else.
	MustChangePassword bool
	CreatedAt          time.Time
	Accounts           int // how many mail accounts are theirs; filled by ListUsers
}

const userColumns = `id, username, password_hash, is_admin, must_change_password, created_at`

func scanUser(row pgx.Row) (User, error) {
	var u User
	err := row.Scan(&u.ID, &u.Username, &u.PasswordHash, &u.IsAdmin, &u.MustChangePassword, &u.CreatedAt)
	return u, err
}

// NormalizeUsername is how usernames are stored and compared: without
// surrounding spaces and in lower case, so "John" and "john" are one user.
func NormalizeUsername(name string) string {
	return strings.ToLower(strings.TrimSpace(name))
}

// lockUsers makes a transaction that looks whether there are users, then
// writes, wait for another doing the same: two first users at the same
// moment would both see none. SHARE ROW EXCLUSIVE is the weakest lock that
// conflicts with itself and with every INSERT, while reads (logins) go on.
func lockUsers(ctx context.Context, tx pgx.Tx) error {
	_, err := tx.Exec(ctx, `LOCK TABLE users IN SHARE ROW EXCLUSIVE MODE`)
	return err
}

// adoptAccounts gives the accounts that belong to nobody to the user: the
// account in .env syncs before there is a user, and the first one takes it.
func adoptAccounts(ctx context.Context, tx pgx.Tx, userID int64) error {
	_, err := tx.Exec(ctx, `UPDATE accounts SET user_id = $1 WHERE user_id IS NULL`, userID)
	return err
}

// SetPassword stores a password hash for username, creating the user if
// there is none yet, and reports whether it did. The first user is the
// admin, and takes the accounts that belong to nobody. A password set this
// way is the user's own: one an admin made no longer has to be changed.
func (s *Store) SetPassword(ctx context.Context, username, hash string) (created bool, err error) {
	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		if err := lockUsers(ctx, tx); err != nil {
			return err
		}
		// xmax is a Postgres system column: 0 for a row this statement
		// inserted, another number for a row it updated.
		var id int64
		var admin bool
		err := tx.QueryRow(ctx, `
			INSERT INTO users (username, password_hash, is_admin)
			VALUES ($1, $2, NOT EXISTS (SELECT 1 FROM users))
			ON CONFLICT (username) DO UPDATE
				SET password_hash = EXCLUDED.password_hash, must_change_password = false, updated_at = now()
			RETURNING id, xmax = 0, is_admin`,
			NormalizeUsername(username), hash).Scan(&id, &created, &admin)
		if err != nil {
			return err
		}
		if created && admin {
			return adoptAccounts(ctx, tx, id)
		}
		return nil
	})
	if err != nil {
		return false, fmt.Errorf("set password: %w", err)
	}
	return created, nil
}

// ErrUsersExist is returned by CreateFirstUser when there is a user already.
var ErrUsersExist = errors.New("there is a user already")

// CreateFirstUser creates the admin, but only if there is no user yet: the
// setup in the browser makes the first, and only the first. With a user
// already it returns ErrUsersExist and changes nothing. The first user
// takes the accounts that belong to nobody.
func (s *Store) CreateFirstUser(ctx context.Context, username, hash string) (User, error) {
	var u User
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		if err := lockUsers(ctx, tx); err != nil {
			return err
		}
		var err error
		u, err = scanUser(tx.QueryRow(ctx, `
			INSERT INTO users (username, password_hash, is_admin)
			SELECT $1, $2, true WHERE NOT EXISTS (SELECT 1 FROM users)
			RETURNING `+userColumns,
			NormalizeUsername(username), hash))
		if err != nil {
			return err
		}
		return adoptAccounts(ctx, tx, u.ID)
	})
	if errors.Is(err, pgx.ErrNoRows) { // the WHERE let nothing through
		return User{}, ErrUsersExist
	}
	if err != nil {
		return User{}, fmt.Errorf("create first user: %w", err)
	}
	return u, nil
}

// CreateUser creates a user who is not an admin, with a password an admin
// made: they must change it when they first log in. It returns ErrExists if
// the username is taken.
func (s *Store) CreateUser(ctx context.Context, username, hash string) (User, error) {
	u, err := scanUser(s.pool.QueryRow(ctx, `
		INSERT INTO users (username, password_hash, must_change_password)
		VALUES ($1, $2, true)
		RETURNING `+userColumns,
		NormalizeUsername(username), hash))
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == "23505" { // unique_violation
		return User{}, fmt.Errorf("user %q: %w", NormalizeUsername(username), ErrExists)
	}
	if err != nil {
		return User{}, fmt.Errorf("create user: %w", err)
	}
	return u, nil
}

// GetUser returns the user with this username, or ErrNotFound.
func (s *Store) GetUser(ctx context.Context, username string) (User, error) {
	u, err := scanUser(s.pool.QueryRow(ctx,
		`SELECT `+userColumns+` FROM users WHERE username = $1`, NormalizeUsername(username)))
	if errors.Is(err, pgx.ErrNoRows) {
		return User{}, fmt.Errorf("user %q: %w", NormalizeUsername(username), ErrNotFound)
	}
	if err != nil {
		return User{}, fmt.Errorf("get user: %w", err)
	}
	return u, nil
}

// GetUserByID returns the user with this id, or ErrNotFound.
func (s *Store) GetUserByID(ctx context.Context, id int64) (User, error) {
	u, err := scanUser(s.pool.QueryRow(ctx, `SELECT `+userColumns+` FROM users WHERE id = $1`, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return User{}, fmt.Errorf("user %d: %w", id, ErrNotFound)
	}
	if err != nil {
		return User{}, fmt.Errorf("get user: %w", err)
	}
	return u, nil
}

// ListUsers returns every user, the oldest first, with how many mail
// accounts each has.
func (s *Store) ListUsers(ctx context.Context) ([]User, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT `+userColumns+`, (SELECT count(*) FROM accounts a WHERE a.user_id = users.id)
		FROM users ORDER BY id`)
	if err != nil {
		return nil, fmt.Errorf("list users: %w", err)
	}
	list, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (User, error) {
		var u User
		err := row.Scan(&u.ID, &u.Username, &u.PasswordHash, &u.IsAdmin, &u.MustChangePassword, &u.CreatedAt, &u.Accounts)
		return u, err
	})
	if err != nil {
		return nil, fmt.Errorf("list users: %w", err)
	}
	return list, nil
}

// ResetPassword gives the user a password an admin made, which they must
// change at the next login, and ends every login they have. It returns
// ErrNotFound if there is no such user.
func (s *Store) ResetPassword(ctx context.Context, id int64, hash string) error {
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `
			UPDATE users SET password_hash = $2, must_change_password = true, updated_at = now()
			WHERE id = $1`, id, hash)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return ErrNotFound
		}
		_, err = tx.Exec(ctx, `DELETE FROM sessions WHERE user_id = $1`, id)
		return err
	})
	if errors.Is(err, ErrNotFound) {
		return fmt.Errorf("user %d: %w", id, ErrNotFound)
	}
	if err != nil {
		return fmt.Errorf("reset password: %w", err)
	}
	return nil
}

// ChangePassword stores the password the user chose, and ends their other
// logins: the one with keepSession, the token hash of the login that made
// the change, goes on. If the old password leaked, whoever used it is out
// now. It returns how many logins ended.
func (s *Store) ChangePassword(ctx context.Context, id int64, hash string, keepSession []byte) (int, error) {
	var ended int
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `
			UPDATE users SET password_hash = $2, must_change_password = false, updated_at = now()
			WHERE id = $1`, id, hash); err != nil {
			return err
		}
		tag, err := tx.Exec(ctx, `DELETE FROM sessions WHERE user_id = $1 AND token_hash <> $2`, id, keepSession)
		ended = int(tag.RowsAffected())
		return err
	})
	if err != nil {
		return 0, fmt.Errorf("change password: %w", err)
	}
	return ended, nil
}

// DeleteUser deletes the user with their logins and, through the foreign
// keys, their mail accounts and everything stored of them. Stop the work of
// those accounts first. It returns ErrNotFound if there is no such user.
func (s *Store) DeleteUser(ctx context.Context, id int64) error {
	tag, err := s.pool.Exec(ctx, `DELETE FROM users WHERE id = $1`, id)
	if err != nil {
		return fmt.Errorf("delete user: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return fmt.Errorf("user %d: %w", id, ErrNotFound)
	}
	return nil
}

// AdminID returns the id of the first admin, or 0 if there is no user yet.
func (s *Store) AdminID(ctx context.Context) (int64, error) {
	var id int64
	err := s.pool.QueryRow(ctx, `SELECT COALESCE(min(id), 0) FROM users WHERE is_admin`).Scan(&id)
	if err != nil {
		return 0, fmt.Errorf("find the admin: %w", err)
	}
	return id, nil
}

// CountUsers returns how many users exist; the server warns when there are
// none, as nobody could log in.
func (s *Store) CountUsers(ctx context.Context) (int, error) {
	var n int
	if err := s.pool.QueryRow(ctx, `SELECT count(*) FROM users`).Scan(&n); err != nil {
		return 0, fmt.Errorf("count users: %w", err)
	}
	return n, nil
}
