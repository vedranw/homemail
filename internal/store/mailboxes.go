package store

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
)

// Mailbox is an IMAP mailbox together with its sync state.
type Mailbox struct {
	ID           int64
	AccountID    int64
	Name         string
	UIDValidity  uint32
	LastUID      uint32    // highest UID already stored
	LastSyncedAt time.Time // zero if never synced
	Role         string    // inbox, sent, trash, ... or "" (see imap.MailboxInfo.Role)
	// HistoryComplete is true once every message the server has in the
	// mailbox is stored, older ones included.
	HistoryComplete bool
	// Seen is what the server said of the mailbox when its last complete
	// sync began; zero if unknown.
	Seen ServerState
}

// ServerState is what the server says of a mailbox without opening it
// (STATUS). The same as at the start of the last complete sync means
// nothing changed since; that takes ModSeq, which is 0 for a server that
// keeps none.
type ServerState struct {
	UIDNext  uint32 // the UID the next message will get
	Messages uint32 // how many messages it holds
	ModSeq   uint64 // HIGHESTMODSEQ: grows with every change, flags too
}

const mailboxColumns = `id, account_id, name, uidvalidity, last_uid, last_synced_at, role, history_complete,
	seen_uidnext, seen_messages, seen_modseq`

// UpsertAccount returns the id of the account with this email, creating it if
// needed. A different imap_host for an existing email updates the host.
func (s *Store) UpsertAccount(ctx context.Context, email, imapHost string) (int64, error) {
	var id int64
	err := s.pool.QueryRow(ctx, `
		INSERT INTO accounts (email, imap_host) VALUES ($1, $2)
		ON CONFLICT (email) DO UPDATE SET imap_host = EXCLUDED.imap_host
		RETURNING id`,
		email, imapHost).Scan(&id)
	if err != nil {
		return 0, fmt.Errorf("upsert account: %w", err)
	}
	return id, nil
}

// UpsertMailbox returns the mailbox with this name, creating it if needed.
// Existing sync state is left untouched.
func (s *Store) UpsertMailbox(ctx context.Context, accountID int64, name string) (Mailbox, error) {
	// Almost always the mailbox is there: every sync asks for each one. A
	// read then suffices, where the upsert below would write the row anew
	// each time, even with nothing changed.
	mb, err := s.GetMailbox(ctx, accountID, name)
	if !errors.Is(err, ErrNotFound) {
		return mb, err
	}

	// DO NOTHING would return no row on conflict, when another sync made the
	// mailbox meanwhile. The no-op update makes RETURNING work in both cases
	// without changing anything.
	row := s.pool.QueryRow(ctx, `
		INSERT INTO mailboxes (account_id, name) VALUES ($1, $2)
		ON CONFLICT (account_id, name) DO UPDATE SET name = EXCLUDED.name
		RETURNING `+mailboxColumns,
		accountID, name)

	mb, err = scanMailbox(row)
	if err != nil {
		return Mailbox{}, fmt.Errorf("upsert mailbox %q: %w", name, err)
	}
	return mb, nil
}

// GetMailbox returns the mailbox with this name, or ErrNotFound.
func (s *Store) GetMailbox(ctx context.Context, accountID int64, name string) (Mailbox, error) {
	row := s.pool.QueryRow(ctx,
		`SELECT `+mailboxColumns+` FROM mailboxes WHERE account_id = $1 AND name = $2`,
		accountID, name)

	mb, err := scanMailbox(row)
	if errors.Is(err, pgx.ErrNoRows) {
		return Mailbox{}, fmt.Errorf("mailbox %q: %w", name, ErrNotFound)
	}
	if err != nil {
		return Mailbox{}, fmt.Errorf("get mailbox %q: %w", name, err)
	}
	return mb, nil
}

// MailboxStats is a mailbox together with how many messages it holds.
type MailboxStats struct {
	Mailbox
	Total  int // messages stored
	Unread int // of those, messages without the \Seen flag
}

// ListMailboxes returns the account's mailboxes with their message counts,
// INBOX first and the rest by name.
func (s *Store) ListMailboxes(ctx context.Context, accountID int64) ([]MailboxStats, error) {
	// LEFT JOIN keeps mailboxes without messages; for them every m column is
	// NULL, so count(m.id) is 0 and the FILTER condition is never true.
	rows, err := s.pool.Query(ctx, `
		SELECT mb.id, mb.account_id, mb.name, mb.uidvalidity, mb.last_uid, mb.last_synced_at, mb.role, mb.history_complete,
		       count(m.id),
		       count(m.id) FILTER (WHERE NOT ('\Seen' = ANY (m.flags)))
		FROM mailboxes mb
		LEFT JOIN messages m ON m.mailbox_id = mb.id AND NOT m.from_search
		WHERE mb.account_id = $1
		GROUP BY mb.id
		ORDER BY mb.name <> 'INBOX', mb.name`,
		accountID)
	if err != nil {
		return nil, fmt.Errorf("list mailboxes: %w", err)
	}
	defer rows.Close()

	var list []MailboxStats
	for rows.Next() {
		var (
			st     MailboxStats
			synced *time.Time // NULL until the first sync
		)
		err := rows.Scan(&st.ID, &st.AccountID, &st.Name, &st.UIDValidity, &st.LastUID, &synced, &st.Role,
			&st.HistoryComplete, &st.Total, &st.Unread)
		if err != nil {
			return nil, fmt.Errorf("scan mailbox row: %w", err)
		}
		if synced != nil {
			st.LastSyncedAt = *synced
		}
		list = append(list, st)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list mailboxes: %w", err)
	}
	return list, nil
}

// GetMailboxByID returns the mailbox with this id if it belongs to the
// account, or ErrNotFound. A mailbox of another account is reported as not
// found, so its existence is not revealed.
func (s *Store) GetMailboxByID(ctx context.Context, accountID, id int64) (Mailbox, error) {
	row := s.pool.QueryRow(ctx,
		`SELECT `+mailboxColumns+` FROM mailboxes WHERE account_id = $1 AND id = $2`,
		accountID, id)

	mb, err := scanMailbox(row)
	if errors.Is(err, pgx.ErrNoRows) {
		return Mailbox{}, fmt.Errorf("mailbox %d: %w", id, ErrNotFound)
	}
	if err != nil {
		return Mailbox{}, fmt.Errorf("get mailbox %d: %w", id, err)
	}
	return mb, nil
}

// MailboxByID returns the mailbox with this id, of whichever account, or
// ErrNotFound. Its AccountID says whose it is.
func (s *Store) MailboxByID(ctx context.Context, id int64) (Mailbox, error) {
	row := s.pool.QueryRow(ctx, `SELECT `+mailboxColumns+` FROM mailboxes WHERE id = $1`, id)
	mb, err := scanMailbox(row)
	if errors.Is(err, pgx.ErrNoRows) {
		return Mailbox{}, fmt.Errorf("mailbox %d: %w", id, ErrNotFound)
	}
	if err != nil {
		return Mailbox{}, fmt.Errorf("get mailbox %d: %w", id, err)
	}
	return mb, nil
}

// SetMailboxRole records what the mailbox is for, as the server marks it.
func (s *Store) SetMailboxRole(ctx context.Context, accountID int64, name, role string) error {
	_, err := s.pool.Exec(ctx, `UPDATE mailboxes SET role = $3 WHERE account_id = $1 AND name = $2`, accountID, name, role)
	if err != nil {
		return fmt.Errorf("set mailbox role: %w", err)
	}
	return nil
}

// SetHistoryComplete records that every message of the mailbox is stored.
func (s *Store) SetHistoryComplete(ctx context.Context, mailboxID int64) error {
	if _, err := s.pool.Exec(ctx, `UPDATE mailboxes SET history_complete = true WHERE id = $1`, mailboxID); err != nil {
		return fmt.Errorf("set history complete: %w", err)
	}
	return nil
}

// UpdateMailboxState records how far the mailbox has been synced.
func (s *Store) UpdateMailboxState(ctx context.Context, mailboxID int64, uidValidity, lastUID uint32) error {
	tag, err := s.pool.Exec(ctx, `
		UPDATE mailboxes
		SET uidvalidity = $2, last_uid = $3, last_synced_at = now()
		WHERE id = $1`,
		mailboxID, uidValidity, lastUID)
	if err != nil {
		return fmt.Errorf("update mailbox state: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return fmt.Errorf("mailbox %d: %w", mailboxID, ErrNotFound)
	}
	return nil
}

// SetServerState records what the server said of the mailbox when a sync of
// it began, once that sync has completed.
func (s *Store) SetServerState(ctx context.Context, mailboxID int64, st ServerState) error {
	tag, err := s.pool.Exec(ctx, `
		UPDATE mailboxes SET seen_uidnext = $2, seen_messages = $3, seen_modseq = $4 WHERE id = $1`,
		mailboxID, st.UIDNext, st.Messages, int64(st.ModSeq))
	if err != nil {
		return fmt.Errorf("set server state: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return fmt.Errorf("mailbox %d: %w", mailboxID, ErrNotFound)
	}
	return nil
}

// ResetMailbox deletes every stored message of the mailbox (and, through the
// foreign keys, their attachments) and records a new UIDVALIDITY with nothing
// synced. It is used when the server announces a new UIDVALIDITY: the UIDs
// stored so far then mean nothing any more.
func (s *Store) ResetMailbox(ctx context.Context, mailboxID int64, uidValidity uint32) error {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin transaction: %w", err)
	}
	defer tx.Rollback(ctx) //nolint:errcheck

	// Check the mailbox first, so an unknown id does not look like an empty one.
	tag, err := tx.Exec(ctx, `
		UPDATE mailboxes
		SET uidvalidity = $2, last_uid = 0, last_synced_at = NULL, history_complete = false,
		    notified_uid = NULL, -- the new UIDs say nothing about what was announced
		    seen_uidnext = 0, seen_messages = 0, seen_modseq = 0
		WHERE id = $1`,
		mailboxID, uidValidity)
	if err != nil {
		return fmt.Errorf("reset mailbox: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return fmt.Errorf("mailbox %d: %w", mailboxID, ErrNotFound)
	}

	if _, err := tx.Exec(ctx, `DELETE FROM messages WHERE mailbox_id = $1`, mailboxID); err != nil {
		return fmt.Errorf("delete messages of mailbox %d: %w", mailboxID, err)
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("commit reset of mailbox %d: %w", mailboxID, err)
	}
	return nil
}

func scanMailbox(row pgx.Row) (Mailbox, error) {
	var (
		mb     Mailbox
		synced *time.Time // NULL until the first sync
	)
	var modSeq int64 // Postgres has no unsigned integers; a HIGHESTMODSEQ fits in 63 bits
	err := row.Scan(&mb.ID, &mb.AccountID, &mb.Name, &mb.UIDValidity, &mb.LastUID, &synced, &mb.Role, &mb.HistoryComplete,
		&mb.Seen.UIDNext, &mb.Seen.Messages, &modSeq)
	mb.Seen.ModSeq = uint64(modSeq)
	if err != nil {
		return Mailbox{}, err
	}
	if synced != nil {
		mb.LastSyncedAt = *synced
	}
	return mb, nil
}
