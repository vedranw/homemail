package store

import (
	"context"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
)

// BlockedSender is an address or a domain whose mail a user does not want
// (see internal/block).
type BlockedSender struct {
	ID        int64
	Sender    string
	CreatedAt time.Time
}

func scanBlocked(row pgx.CollectableRow) (BlockedSender, error) {
	var b BlockedSender
	err := row.Scan(&b.ID, &b.Sender, &b.CreatedAt)
	return b, err
}

// BlockedSenders returns the senders the user blocked, by name.
func (s *Store) BlockedSenders(ctx context.Context, userID int64) ([]BlockedSender, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT id, sender, created_at FROM blocked_senders
		WHERE user_id = $1 ORDER BY sender`, userID)
	if err != nil {
		return nil, fmt.Errorf("list blocked senders: %w", err)
	}
	list, err := pgx.CollectRows(rows, scanBlocked)
	if err != nil {
		return nil, fmt.Errorf("list blocked senders: %w", err)
	}
	return list, nil
}

// BlockSender adds a sender, as block.Parse returns it, to those the user
// blocked. One blocked already stays as it was, since the same moment.
func (s *Store) BlockSender(ctx context.Context, userID int64, sender string) (BlockedSender, error) {
	// DO UPDATE to the same value, since DO NOTHING would return no row.
	rows, err := s.pool.Query(ctx, `
		INSERT INTO blocked_senders (user_id, sender) VALUES ($1, $2)
		ON CONFLICT (user_id, sender) DO UPDATE SET sender = EXCLUDED.sender
		RETURNING id, sender, created_at`, userID, sender)
	if err != nil {
		return BlockedSender{}, fmt.Errorf("block sender: %w", err)
	}
	b, err := pgx.CollectExactlyOneRow(rows, scanBlocked)
	if err != nil {
		return BlockedSender{}, fmt.Errorf("block sender: %w", err)
	}
	return b, nil
}

// UnblockSender takes a sender off those the user blocked; ErrNotFound if
// the user blocked none with this id.
func (s *Store) UnblockSender(ctx context.Context, userID, id int64) error {
	tag, err := s.pool.Exec(ctx, `DELETE FROM blocked_senders WHERE id = $1 AND user_id = $2`, id, userID)
	if err != nil {
		return fmt.Errorf("unblock sender: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return fmt.Errorf("blocked sender %d: %w", id, ErrNotFound)
	}
	return nil
}

// isFrom is the condition that message m is from the blocked sender b, as
// block.Matches says it. right() and not LIKE: a name may hold _, which
// LIKE takes for any character.
const isFrom = `(lower(m.from_addr) = b.sender OR (position('@' in b.sender) = 0 AND
	right(lower(m.from_addr), length(b.sender) + 1) IN ('@' || b.sender, '.' || b.sender)))`

// BlockedInInbox returns the ids of the messages in the account's INBOX
// from senders its user blocked, that came after the block.
//
// "After" is when the message was stored here: one that was on its way when
// the sender was blocked counts. But mail that arrived on the server more
// than a day before does not, so that adding an account or storing a
// mailbox anew does not sweep up the old mail that was left in place.
func (s *Store) BlockedInInbox(ctx context.Context, accountID int64) ([]int64, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT m.id
		FROM messages m
		JOIN mailboxes x ON x.id = m.mailbox_id
		WHERE x.account_id = $1 AND upper(x.name) = 'INBOX'
		  AND EXISTS (
			SELECT 1 FROM blocked_senders b
			JOIN accounts a ON a.user_id = b.user_id
			WHERE a.id = $1
			  AND m.created_at >= b.created_at
			  AND COALESCE(m.server_date, m.created_at) >= b.created_at - interval '1 day'
			  AND `+isFrom+`)
		ORDER BY m.id`, accountID)
	return collectIDs(rows, err)
}

// InInboxFrom returns the ids of all messages in the account's INBOX from
// the sender, as block.Parse returns it, whenever they came.
func (s *Store) InInboxFrom(ctx context.Context, accountID int64, sender string) ([]int64, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT m.id
		FROM messages m
		JOIN mailboxes x ON x.id = m.mailbox_id
		CROSS JOIN (SELECT $2::text AS sender) b
		WHERE x.account_id = $1 AND upper(x.name) = 'INBOX' AND `+isFrom+`
		ORDER BY m.id`, accountID, sender)
	return collectIDs(rows, err)
}

func collectIDs(rows pgx.Rows, err error) ([]int64, error) {
	if err != nil {
		return nil, fmt.Errorf("find mail from a blocked sender: %w", err)
	}
	ids, err := pgx.CollectRows(rows, pgx.RowTo[int64])
	if err != nil {
		return nil, fmt.Errorf("find mail from a blocked sender: %w", err)
	}
	return ids, nil
}
