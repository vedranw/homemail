package store

import (
	"context"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/vedranw/homemail/internal/mail"
)

// ReadReceipt says that a message sent from an account was shown to one
// of its recipients (RFC 8098).
type ReadReceipt struct {
	Reader string // the address it was delivered to
	ReadAt time.Time
}

// saveReceipt keeps what a read receipt that arrived says: that the
// message it names was displayed. Receipts that say it was deleted unread
// or only processed change nothing. Run within the transaction that saves
// the receipt itself.
func saveReceipt(ctx context.Context, tx pgx.Tx, mailboxID int64, m *mail.Message, fromAddr string) error {
	r := m.Receipt
	if r == nil || r.Disposition != "displayed" {
		return nil
	}
	reader := r.Recipient
	if reader == "" {
		reader = fromAddr
	}
	readAt := m.Date
	if readAt.IsZero() {
		readAt = time.Now()
	}
	// A second receipt from the same reader (some programs send one per
	// device) keeps the first time.
	_, err := tx.Exec(ctx, `
		INSERT INTO read_receipts (account_id, message_id, reader, read_at)
		SELECT account_id, $2, $3, $4 FROM mailboxes WHERE id = $1
		ON CONFLICT DO NOTHING`,
		mailboxID, clean(r.OriginalMessageID), clean(reader), readAt)
	if err != nil {
		return fmt.Errorf("save read receipt: %w", err)
	}
	return nil
}

// ReadBy returns the receipts that came back for the message the account
// sent with the Message-ID messageID, the first reader first.
func (s *Store) ReadBy(ctx context.Context, accountID int64, messageID string) ([]ReadReceipt, error) {
	if messageID == "" {
		return nil, nil
	}
	rows, err := s.pool.Query(ctx, `
		SELECT reader, read_at FROM read_receipts
		WHERE account_id = $1 AND message_id = $2
		ORDER BY read_at, reader`, accountID, messageID)
	if err != nil {
		return nil, fmt.Errorf("read receipts: %w", err)
	}
	list, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (ReadReceipt, error) {
		var r ReadReceipt
		err := row.Scan(&r.Reader, &r.ReadAt)
		return r, err
	})
	if err != nil {
		return nil, fmt.Errorf("read receipts: %w", err)
	}
	return list, nil
}

// ReceiptAnswered reports whether the user already answered the request
// for a read receipt of the message with the Message-ID messageID.
func (s *Store) ReceiptAnswered(ctx context.Context, accountID int64, messageID string) (bool, error) {
	var answered bool
	err := s.pool.QueryRow(ctx, `
		SELECT EXISTS (SELECT 1 FROM receipt_answers WHERE account_id = $1 AND message_id = $2)`,
		accountID, messageID).Scan(&answered)
	if err != nil {
		return false, fmt.Errorf("receipt answered: %w", err)
	}
	return answered, nil
}

// AnswerReceipt notes the answer to a request for a read receipt: sent,
// or declined. It returns false if there was an answer already; that one
// stays, and no second receipt should go out.
func (s *Store) AnswerReceipt(ctx context.Context, accountID int64, messageID string, sent bool) (bool, error) {
	tag, err := s.pool.Exec(ctx, `
		INSERT INTO receipt_answers (account_id, message_id, sent) VALUES ($1, $2, $3)
		ON CONFLICT DO NOTHING`, accountID, messageID, sent)
	if err != nil {
		return false, fmt.Errorf("answer receipt: %w", err)
	}
	return tag.RowsAffected() == 1, nil
}

// ForgetReceiptAnswer takes an answer back, when sending the receipt
// failed, so that the user can try again.
func (s *Store) ForgetReceiptAnswer(ctx context.Context, accountID int64, messageID string) error {
	if _, err := s.pool.Exec(ctx, `
		DELETE FROM receipt_answers WHERE account_id = $1 AND message_id = $2`, accountID, messageID); err != nil {
		return fmt.Errorf("forget receipt answer: %w", err)
	}
	return nil
}
