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

// ErrExists is returned when a row with the same unique value exists, such
// as a second account with the same address.
var ErrExists = errors.New("already exists")

// SMTP security, as Account.SMTPSecurity holds it.
const (
	SMTPTLS      = "tls"      // TLS from the start, port 465
	SMTPStartTLS = "starttls" // plain first, then STARTTLS, port 587
	SMTPPlain    = "plain"    // no encryption: local test servers only
)

// Account is a mail account with the settings to reach its servers.
type Account struct {
	ID       int64
	Email    string
	Name     string // shown in the interface; "" for none
	Username string // for logging in to both servers

	IMAPHost string
	IMAPPort int
	IMAPTLS  bool

	SMTPHost     string
	SMTPPort     int
	SMTPSecurity string // SMTPTLS, SMTPStartTLS or SMTPPlain

	// Password is encrypted (see internal/secret); nil for the account from
	// the configuration, whose password is in .env.
	Password []byte

	// Position is where the account comes in the order chosen in the web
	// interface, the smallest first; 0 if it was never put in order.
	Position int

	// UserID is the user whose account it is; 0 for none yet: the account
	// in .env, before the first user exists.
	UserID int64

	// SaveSent is whether sent mail is to be copied into Sent, as the user
	// chose; nil if they never did (see accounts.Account.SavesSent).
	SaveSent *bool

	CreatedAt time.Time
}

// FromConfig reports whether the account was set up in .env: it has no
// password here.
func (a Account) FromConfig() bool {
	return a.Password == nil
}

const accountColumns = `id, email, name, username, imap_host, imap_port, imap_tls,
	smtp_host, smtp_port, smtp_security, password, position, created_at, COALESCE(user_id, 0), save_sent`

// CreateAccount stores a new account and returns its id, or ErrExists if an
// account with the address exists (in any letter case). It comes after the
// others.
func (s *Store) CreateAccount(ctx context.Context, a Account) (int64, error) {
	if a.Password == nil {
		return 0, errors.New("create account: no password")
	}
	var id int64
	err := s.pool.QueryRow(ctx, `
		INSERT INTO accounts (email, name, username, imap_host, imap_port, imap_tls,
			smtp_host, smtp_port, smtp_security, password, position, user_id)
		SELECT $1, $2, $3, $4, $5, $6, $7, $8, $9, $10,
		       (SELECT COALESCE(MAX(position), 0) + 1 FROM accounts), NULLIF($11, 0)
		WHERE NOT EXISTS (SELECT 1 FROM accounts WHERE lower(email) = lower($1))
		RETURNING id`,
		a.Email, a.Name, a.Username, a.IMAPHost, a.IMAPPort, a.IMAPTLS,
		a.SMTPHost, a.SMTPPort, a.SMTPSecurity, a.Password, a.UserID).Scan(&id)
	var pgErr *pgconn.PgError
	switch {
	case errors.Is(err, pgx.ErrNoRows), errors.As(err, &pgErr) && pgErr.Code == "23505": // unique_violation
		return 0, fmt.Errorf("account %s: %w", a.Email, ErrExists)
	case err != nil:
		return 0, fmt.Errorf("create account: %w", err)
	}
	return id, nil
}

// AdoptAccount gives a former .env account, one without a password here,
// the settings and the encrypted password of a, keeping its mail; one that
// belonged to nobody becomes a.UserID's. It returns ErrNotFound if there is
// no such account (or it has a password already).
func (s *Store) AdoptAccount(ctx context.Context, id int64, a Account) error {
	if a.Password == nil {
		return errors.New("adopt account: no password")
	}
	tag, err := s.pool.Exec(ctx, `
		UPDATE accounts
		SET name = $2, username = $3, imap_host = $4, imap_port = $5, imap_tls = $6,
		    smtp_host = $7, smtp_port = $8, smtp_security = $9, password = $10,
		    user_id = COALESCE(user_id, NULLIF($11, 0))
		WHERE id = $1 AND password IS NULL`,
		id, a.Name, a.Username, a.IMAPHost, a.IMAPPort, a.IMAPTLS,
		a.SMTPHost, a.SMTPPort, a.SMTPSecurity, a.Password, a.UserID)
	if err != nil {
		return fmt.Errorf("adopt account: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return fmt.Errorf("account %d without a password: %w", id, ErrNotFound)
	}
	return nil
}

// ListAccounts returns every account in the order chosen for them, and
// those never put in order oldest first.
func (s *Store) ListAccounts(ctx context.Context) ([]Account, error) {
	rows, err := s.pool.Query(ctx, `SELECT `+accountColumns+` FROM accounts ORDER BY position, id`)
	if err != nil {
		return nil, fmt.Errorf("list accounts: %w", err)
	}
	list, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (Account, error) {
		return scanAccount(row)
	})
	if err != nil {
		return nil, fmt.Errorf("list accounts: %w", err)
	}
	return list, nil
}

// SetAccountOrder puts the accounts with these ids in this order: the first
// gets position 1, the next 2, and so on. Accounts not named keep theirs.
func (s *Store) SetAccountOrder(ctx context.Context, ids []int64) error {
	_, err := s.pool.Exec(ctx, `
		UPDATE accounts SET position = k.position
		FROM unnest($1::bigint[]) WITH ORDINALITY AS k (id, position)
		WHERE accounts.id = k.id`, ids)
	if err != nil {
		return fmt.Errorf("set account order: %w", err)
	}
	return nil
}

// GetAccountByEmail returns the account with the address, in any letter
// case, or ErrNotFound.
func (s *Store) GetAccountByEmail(ctx context.Context, email string) (Account, error) {
	row := s.pool.QueryRow(ctx,
		`SELECT `+accountColumns+` FROM accounts WHERE lower(email) = lower($1)`, strings.TrimSpace(email))
	a, err := scanAccount(row)
	if errors.Is(err, pgx.ErrNoRows) {
		return Account{}, fmt.Errorf("account %s: %w", email, ErrNotFound)
	}
	if err != nil {
		return Account{}, fmt.Errorf("get account: %w", err)
	}
	return a, nil
}

// SetSaveSent records whether sent mail of the account is to be copied into
// its Sent mailbox, or ErrNotFound.
func (s *Store) SetSaveSent(ctx context.Context, id int64, on bool) error {
	tag, err := s.pool.Exec(ctx, `UPDATE accounts SET save_sent = $2 WHERE id = $1`, id, on)
	if err != nil {
		return fmt.Errorf("set save sent: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return fmt.Errorf("account %d: %w", id, ErrNotFound)
	}
	return nil
}

// DeleteAccount deletes the account and, through the foreign keys,
// everything stored of it: mailboxes, messages, attachments and counts.
// Nothing changes on the mail server.
func (s *Store) DeleteAccount(ctx context.Context, id int64) error {
	tag, err := s.pool.Exec(ctx, `DELETE FROM accounts WHERE id = $1`, id)
	if err != nil {
		return fmt.Errorf("delete account: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return fmt.Errorf("account %d: %w", id, ErrNotFound)
	}
	return nil
}

func scanAccount(row pgx.Row) (Account, error) {
	var a Account
	err := row.Scan(&a.ID, &a.Email, &a.Name, &a.Username, &a.IMAPHost, &a.IMAPPort, &a.IMAPTLS,
		&a.SMTPHost, &a.SMTPPort, &a.SMTPSecurity, &a.Password, &a.Position, &a.CreatedAt, &a.UserID, &a.SaveSent)
	return a, err
}
