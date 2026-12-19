package store

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/vedranw/homemail/internal/mail"
	"github.com/vedranw/homemail/internal/search"
)

// SearchResult is a message a search found, with where it is.
type SearchResult struct {
	MessageSummary
	MailboxID int64
	Mailbox   string // its name on the server
	Role      string // what the mailbox is for (inbox, sent, ...), or ""
	AccountID int64
	// Text is the start of the message's text, from its HTML if it has no
	// plain text: enough for a snippet around the first hit.
	Text string
}

// Search finds the messages of the given accounts that match q, newest
// first, a page of at most limit after the cursor. A message that is in
// two mailboxes, as every message of Gmail's INBOX is also in All Mail, is
// found once: in INBOX if it is there, then in a real mailbox, then in
// Gmail's Starred or Important, in All Mail only if it is nowhere else.
// Trash and spam are left out unless q asks for them with in:.
func (s *Store) Search(ctx context.Context, accountIDs []int64, q search.Query, limit int, after Cursor) ([]SearchResult, error) {
	if limit <= 0 {
		return nil, fmt.Errorf("search: invalid limit %d", limit)
	}

	// The conditions are put together from the query; every value goes in
	// as a parameter ($2, $3, ...), never into the SQL text.
	args := []any{accountIDs}
	arg := func(v any) string {
		args = append(args, v)
		return "$" + strconv.Itoa(len(args))
	}
	conds := []string{"mb.account_id = ANY ($1)"}
	if ts := q.TSQuery(); ts != "" {
		// The words go through the GIN index of migration 0010.
		conds = append(conds, "m.search @@ to_tsquery('simple', "+arg(ts)+")")
	}
	if q.HasAttachment {
		conds = append(conds, "EXISTS (SELECT 1 FROM attachments a WHERE a.message_id = m.id AND NOT a.inline)")
	}
	if q.Unread {
		conds = append(conds, `NOT ('\Seen' = ANY (m.flags))`)
	}
	if q.Read {
		conds = append(conds, `'\Seen' = ANY (m.flags)`)
	}
	if q.Starred {
		conds = append(conds, `'\Flagged' = ANY (m.flags)`)
	}
	if q.In == "" {
		// As in Gmail: what was thrown away or is spam is found only when
		// asked for with in:trash or in:spam.
		conds = append(conds, "mb.role NOT IN ('trash', 'junk')")
	} else {
		// A role (in:spam is the junk mailbox, whatever its name) or a
		// name, with or without Gmail's "[Gmail]/" in front.
		name := arg(q.In)
		cond := "lower(mb.name) = " + name + " OR lower(mb.name) = '[gmail]/' || " + name
		if role := search.Role(q.In); role != "" {
			cond += " OR mb.role = " + arg(role)
		}
		conds = append(conds, "("+cond+")")
	}
	if !q.After.IsZero() {
		conds = append(conds, "m.sent_at >= "+arg(q.After))
	}
	if !q.Before.IsZero() {
		conds = append(conds, "m.sent_at < "+arg(q.Before))
	}

	// DISTINCT ON keeps the first row of each group: per account and
	// Message-ID (a message without one is its own group), the copy in the
	// best mailbox. Then the page: newest first, after the cursor, as in
	// ListMessages.
	const sortKey = `COALESCE(h.sent_at, '-infinity')`
	query := `
		WITH hits AS (
			SELECT DISTINCT ON (mb.account_id, CASE WHEN m.message_id <> '' THEN m.message_id ELSE m.id::text END)
			       m.id, m.uid, m.from_name, m.from_addr, m.to_addrs, m.subject, m.sent_at, m.flags,
			       m.mailbox_id, mb.name, mb.role, mb.account_id
			FROM messages m
			JOIN mailboxes mb ON mb.id = m.mailbox_id
			WHERE ` + strings.Join(conds, " AND ") + `
			ORDER BY mb.account_id, CASE WHEN m.message_id <> '' THEN m.message_id ELSE m.id::text END,
			         CASE mb.role WHEN 'inbox' THEN 0 WHEN 'all' THEN 3
			                      WHEN 'flagged' THEN 2 WHEN 'important' THEN 2 ELSE 1 END, m.id
		)
		SELECT h.id, h.uid, h.from_name, h.from_addr, h.to_addrs, h.subject, h.sent_at, h.flags,
		       EXISTS (SELECT 1 FROM attachments a WHERE a.message_id = h.id AND NOT a.inline),
		       h.mailbox_id, h.name, h.role, h.account_id,
		       left(b.text_body, 20000),
		       CASE WHEN b.text_body = '' THEN left(b.html_body, 60000) ELSE '' END,
		       ` + labelsColumn("b") + `
		FROM hits h
		JOIN messages b ON b.id = h.id`
	if after.ID != 0 {
		var sentAt *time.Time // nil becomes NULL, which COALESCE turns into -infinity
		if !after.SentAt.IsZero() {
			sentAt = &after.SentAt
		}
		query += ` WHERE (` + sortKey + `, h.id) < (COALESCE(` + arg(sentAt) + `::timestamptz, '-infinity'), ` + arg(after.ID) + `)`
	}
	query += ` ORDER BY ` + sortKey + ` DESC, h.id DESC LIMIT ` + arg(limit)

	rows, err := s.pool.Query(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("search: %w", err)
	}
	defer rows.Close()

	var list []SearchResult
	for rows.Next() {
		var (
			r              SearchResult
			to             []string
			sentAt         *time.Time
			textBody, html string
		)
		err := rows.Scan(&r.ID, &r.UID, &r.From.Name, &r.From.Email, &to, &r.Subject, &sentAt,
			&r.Flags, &r.HasAttachments, &r.MailboxID, &r.Mailbox, &r.Role, &r.AccountID, &textBody, &html, &r.Labels)
		if err != nil {
			return nil, fmt.Errorf("scan search row: %w", err)
		}
		r.Text = mail.PlainText(&mail.Message{TextBody: textBody, HTMLBody: html})
		r.To = parseAddrStrings(to)
		if sentAt != nil {
			r.SentAt = *sentAt
		}
		list = append(list, r)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("search: %w", err)
	}
	return list, nil
}
