package store

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
)

// PushSubscription is a browser that wants to be told about new mail.
type PushSubscription struct {
	ID       int64
	Endpoint string
	P256dh   []byte
	Auth     []byte
}

// SavePushSubscription keeps the push subscription of the browser logged in
// with this session, in place of any it had before. An endpoint can belong
// to one login only: the same browser, logged in again, moves it to the new
// one, so it is not told everything twice.
func (s *Store) SavePushSubscription(ctx context.Context, sessionHash []byte, sub PushSubscription) error {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin transaction: %w", err)
	}
	defer tx.Rollback(ctx) //nolint:errcheck

	// Two rules, one per UNIQUE column, so ON CONFLICT (which knows one) is
	// not enough: what is in the way goes first.
	if _, err := tx.Exec(ctx, `
		DELETE FROM push_subscriptions WHERE session_hash = $1 OR endpoint = $2`,
		sessionHash, sub.Endpoint); err != nil {
		return fmt.Errorf("replace push subscription: %w", err)
	}
	if _, err := tx.Exec(ctx, `
		INSERT INTO push_subscriptions (session_hash, endpoint, p256dh, auth)
		VALUES ($1, $2, $3, $4)`,
		sessionHash, sub.Endpoint, sub.P256dh, sub.Auth); err != nil {
		return fmt.Errorf("save push subscription: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("commit push subscription: %w", err)
	}
	return nil
}

// DeletePushSubscriptionOf removes the push subscription of the browser
// logged in with this session. Removing one that does not exist is no error.
func (s *Store) DeletePushSubscriptionOf(ctx context.Context, sessionHash []byte) error {
	if _, err := s.pool.Exec(ctx, `DELETE FROM push_subscriptions WHERE session_hash = $1`, sessionHash); err != nil {
		return fmt.Errorf("delete push subscription: %w", err)
	}
	return nil
}

// DeletePushSubscription removes a subscription that the push service says
// is gone.
func (s *Store) DeletePushSubscription(ctx context.Context, id int64) error {
	if _, err := s.pool.Exec(ctx, `DELETE FROM push_subscriptions WHERE id = $1`, id); err != nil {
		return fmt.Errorf("delete push subscription: %w", err)
	}
	return nil
}

// PushSubscriptions returns the subscriptions of the logins of the user
// whose account this is (of the admins, for an account that belongs to
// nobody yet), that have not run out. Expired logins are deleted only now
// and then, and their browsers must not be told about mail any more.
func (s *Store) PushSubscriptions(ctx context.Context, accountID int64) ([]PushSubscription, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT p.id, p.endpoint, p.p256dh, p.auth
		FROM push_subscriptions p
		JOIN sessions s ON s.token_hash = p.session_hash
		JOIN users u ON u.id = s.user_id
		JOIN accounts a ON a.id = $1
		WHERE s.expires_at > now()
		  AND (a.user_id = u.id OR (a.user_id IS NULL AND u.is_admin))
		ORDER BY p.id`, accountID)
	if err != nil {
		return nil, fmt.Errorf("list push subscriptions: %w", err)
	}
	subs, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (PushSubscription, error) {
		var sub PushSubscription
		err := row.Scan(&sub.ID, &sub.Endpoint, &sub.P256dh, &sub.Auth)
		return sub, err
	})
	if err != nil {
		return nil, fmt.Errorf("list push subscriptions: %w", err)
	}
	return subs, nil
}

// PushKey returns the server's push key (see internal/push), or ErrNotFound
// before the first one is added.
func (s *Store) PushKey(ctx context.Context) ([]byte, error) {
	var key []byte
	err := s.pool.QueryRow(ctx, `SELECT private_key FROM push_key`).Scan(&key)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, fmt.Errorf("push key: %w", ErrNotFound)
	}
	if err != nil {
		return nil, fmt.Errorf("get push key: %w", err)
	}
	return key, nil
}

// AddPushKey keeps key as the server's push key, unless there is one
// already: then it does nothing, and PushKey returns the one there was. Two
// servers starting at the same moment so end up with the same key.
func (s *Store) AddPushKey(ctx context.Context, key []byte) error {
	if _, err := s.pool.Exec(ctx, `INSERT INTO push_key (private_key) VALUES ($1) ON CONFLICT DO NOTHING`, key); err != nil {
		return fmt.Errorf("add push key: %w", err)
	}
	return nil
}

// NewMail is the mail that came into a mailbox since the last look.
type NewMail struct {
	MailboxID int64
	Count     int          // how many messages, all of them
	Messages  []NewMessage // the newest of them, newest first, up to the limit asked for
}

// NewMessage is what a notification says about one message.
type NewMessage struct {
	ID       int64
	FromName string
	FromAddr string
	Subject  string
}

// TakeNewMail returns the messages of the account's mailbox that came since
// the last call and are worth a notification, and remembers that they were
// taken: the next call does not return them again, even when two run at the
// same moment. Worth one means not read yet (on another device, say), and
// sent after since: a message moved back into INBOX from the archive is not
// new mail. The very first call for a mailbox returns nothing and only
// marks where the next starts, so the mail that was there already is never
// announced.
func (s *Store) TakeNewMail(ctx context.Context, accountID int64, mailbox string, since time.Time, limit int) (NewMail, error) {
	// One statement both reads the mark and moves it: the row is locked
	// (FOR UPDATE) from the read to the write, so a second call waits for
	// it and then sees the new mark. RETURNING gives the new row; the old
	// mark comes from the subquery.
	var nm NewMail
	var from *int64 // NULL: never looked
	var to int64
	err := s.pool.QueryRow(ctx, `
		UPDATE mailboxes m SET notified_uid = m.last_uid
		FROM (SELECT id, notified_uid FROM mailboxes
		      WHERE account_id = $1 AND name = $2 FOR UPDATE) old
		WHERE m.id = old.id
		RETURNING m.id, old.notified_uid, m.last_uid`,
		accountID, mailbox).Scan(&nm.MailboxID, &from, &to)
	if errors.Is(err, pgx.ErrNoRows) {
		return NewMail{}, nil // not synced yet
	}
	if err != nil {
		return NewMail{}, fmt.Errorf("take new mail: %w", err)
	}
	if from == nil || *from >= to {
		return nm, nil
	}

	// count(*) OVER () is the number of all rows that match, before LIMIT:
	// "3 new messages" while only the newest few come with it.
	rows, err := s.pool.Query(ctx, `
		SELECT id, from_name, from_addr, subject, count(*) OVER ()
		FROM messages
		WHERE mailbox_id = $1 AND uid > $2 AND uid <= $3
		  AND NOT from_search
		  AND NOT ('\Seen' = ANY (flags))
		  AND (sent_at IS NULL OR sent_at > $4)
		ORDER BY uid DESC
		LIMIT $5`,
		nm.MailboxID, *from, to, since, limit)
	if err != nil {
		return nm, fmt.Errorf("list new mail: %w", err)
	}
	nm.Messages, err = pgx.CollectRows(rows, func(row pgx.CollectableRow) (NewMessage, error) {
		var m NewMessage
		err := row.Scan(&m.ID, &m.FromName, &m.FromAddr, &m.Subject, &nm.Count)
		return m, err
	})
	if err != nil {
		return nm, fmt.Errorf("list new mail: %w", err)
	}
	return nm, nil
}
