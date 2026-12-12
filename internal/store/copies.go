package store

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
)

// A message in several mailboxes is stored once per mailbox, but need be
// downloaded only once. Gmail keeps one message in INBOX, All Mail,
// Important and its labels; other servers keep the copies that COPY made.
// Before downloading, the sync asks the server for each message's
// Message-ID, size and arrival date (cheap, a few dozen bytes each) and
// copies a message already stored with the same three here instead.

// CopyKey recognises one message on the server, wherever it is: its
// Message-ID, its size and the moment it arrived on the server (Unix
// seconds; IMAP gives no finer). The server sets the size and the date,
// not whoever sent the mail, so a stranger's mail with a borrowed
// Message-ID does not pass for another.
type CopyKey struct {
	MessageID string
	Size      int64
	Date      int64
}

// NewCopyKey makes the key of a message; ok is false when the message cannot
// be recognised: without a Message-ID or without the server's facts.
func NewCopyKey(messageID string, facts ServerFacts) (key CopyKey, ok bool) {
	messageID = clean(messageID) // as saveMessage stores it
	if messageID == "" || facts.Size <= 0 || facts.Date.IsZero() {
		return CopyKey{}, false
	}
	return CopyKey{MessageID: messageID, Size: facts.Size, Date: facts.Date.Unix()}, true
}

// FindCopies looks for messages of the account stored with these keys, in
// any of its mailboxes, and returns the id of one for each key it found.
func (s *Store) FindCopies(ctx context.Context, accountID int64, keys []CopyKey) (map[CopyKey]int64, error) {
	found := map[CopyKey]int64{}
	if len(keys) == 0 {
		return found, nil
	}
	ids := make([]string, len(keys))
	sizes := make([]int64, len(keys))
	dates := make([]time.Time, len(keys))
	for i, k := range keys {
		ids[i], sizes[i], dates[i] = k.MessageID, k.Size, time.Unix(k.Date, 0)
	}
	// The first two columns are what messages_copy_idx covers; the date is
	// compared after.
	rows, err := s.pool.Query(ctx, `
		SELECT DISTINCT ON (m.message_id, m.server_size, m.server_date)
		       m.message_id, m.server_size, m.server_date, m.id
		FROM unnest($2::text[], $3::bigint[], $4::timestamptz[]) AS k (message_id, size, date)
		JOIN messages m ON m.message_id = k.message_id AND m.server_size = k.size AND m.server_date = k.date
		JOIN mailboxes b ON b.id = m.mailbox_id
		WHERE b.account_id = $1
		ORDER BY m.message_id, m.server_size, m.server_date, m.id`,
		accountID, ids, sizes, dates)
	if err != nil {
		return nil, fmt.Errorf("find copies: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var k CopyKey
		var date time.Time
		var id int64
		if err := rows.Scan(&k.MessageID, &k.Size, &date, &id); err != nil {
			return nil, fmt.Errorf("find copies: %w", err)
		}
		k.Date = date.Unix()
		found[k] = id
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("find copies: %w", err)
	}
	return found, nil
}

// CopyMessage stores the message with id from again, as uid in the mailbox,
// with these flags: the content, its attachments and what the server says
// about it, as if it had been downloaded there. fromSearch is as for
// SaveFoundMessage. It reports whether the message was new, like
// SaveMessage; ErrNotFound if there is no message from any more (deleted
// meanwhile), and it must be downloaded after all.
func (s *Store) CopyMessage(ctx context.Context, from, mailboxID int64, uid uint32, flags []string, fromSearch bool) (bool, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return false, fmt.Errorf("begin transaction: %w", err)
	}
	defer tx.Rollback(ctx) //nolint:errcheck

	var id int64
	err = tx.QueryRow(ctx, `
		INSERT INTO messages
			(mailbox_id, uid, message_id, from_name, from_addr, to_addrs, cc_addrs,
			 subject, sent_at, text_body, html_body, size, raw, flags, from_search,
			 server_size, server_date, receipt_to)
		SELECT $2, $3, message_id, from_name, from_addr, to_addrs, cc_addrs,
		       subject, sent_at, text_body, html_body, size, raw, $4, $5,
		       server_size, server_date, receipt_to
		FROM messages WHERE id = $1
		ON CONFLICT (mailbox_id, uid) DO NOTHING
		RETURNING id`,
		from, mailboxID, uid, cleanFlags(flags), fromSearch,
	).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		// Either (mailbox, uid) is stored already, or there was nothing to
		// copy.
		var exists bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM messages WHERE id = $1)`, from).Scan(&exists); err != nil {
			return false, fmt.Errorf("copy message uid %d: %w", uid, err)
		}
		if !exists {
			return false, fmt.Errorf("copy message uid %d from %d: %w", uid, from, ErrNotFound)
		}
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("copy message uid %d: %w", uid, err)
	}
	// The attachments too, with what was fetched of them already: a large
	// one opened in INBOX need not come again from All Mail.
	if _, err := tx.Exec(ctx, `
		INSERT INTO attachments
			(message_id, part_index, filename, content_type, size, content_id, inline,
			 server_part, server_encoding, content)
		SELECT $2, part_index, filename, content_type, size, content_id, inline,
		       server_part, server_encoding, content
		FROM attachments WHERE message_id = $1`, from, id); err != nil {
		return false, fmt.Errorf("copy attachments of message uid %d: %w", uid, err)
	}
	if err := tx.Commit(ctx); err != nil {
		return false, fmt.Errorf("commit message uid %d: %w", uid, err)
	}
	return true, nil
}
