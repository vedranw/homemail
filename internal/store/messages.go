package store

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/vedranw/homemail/internal/mail"
)

// MessageSummary is one row of a message list: enough to show it, without
// the bodies.
type MessageSummary struct {
	ID             int64
	UID            uint32
	From           mail.Address // %s prints "Name <addr>", or just the address
	To             []mail.Address
	Subject        string
	SentAt         time.Time // zero if the message had no Date header
	Flags          []string
	HasAttachments bool // at least one attachment that is not an inline part
	// ReadReceipt: a read receipt came back for it (only mail the account
	// sent has one).
	ReadReceipt bool
	// Labels are the ids of the labels the message has, ascending (see
	// LabelsOf). Only ListMessages and Search fill it in.
	Labels []int64
}

// labelsColumn is the SQL of an int8[] with the labels of the message m (an
// alias of messages), as LabelsOf finds them: its own mailbox if that is a
// label, and the labels holding a copy of it. The copies are found through
// messages_copy_idx; a message without a Message-ID or the server's facts
// has none.
func labelsColumn(m string) string {
	// The aliases inside start with "label_", so that they do not hide the
	// caller's.
	return `ARRAY(
		SELECT label_copy.mailbox_id
		FROM messages label_copy JOIN mailboxes label_box ON label_box.id = label_copy.mailbox_id
		WHERE ` + m + `.message_id <> '' AND label_copy.message_id = ` + m + `.message_id
		  AND label_copy.server_size = ` + m + `.server_size AND label_copy.server_date = ` + m + `.server_date
		  AND label_box.role = ''
		  AND label_box.account_id = (SELECT label_own.account_id FROM mailboxes label_own WHERE label_own.id = ` + m + `.mailbox_id)
		UNION
		SELECT label_here.id FROM mailboxes label_here WHERE label_here.id = ` + m + `.mailbox_id AND label_here.role = ''
		ORDER BY 1)`
}

// Cursor marks a place in a message list: the sort key of the last message of
// the previous page. The zero Cursor (ID 0) means the start of the list.
type Cursor struct {
	SentAt time.Time // zero for a message without a date
	ID     int64
}

// Cursor returns the place right after m in its list.
func (m MessageSummary) Cursor() Cursor {
	return Cursor{SentAt: m.SentAt, ID: m.ID}
}

// StoredMessage is a full message as read back from the database.
type StoredMessage struct {
	MessageSummary
	MailboxID   int64
	MessageID   string
	Cc          []mail.Address
	TextBody    string
	HTMLBody    string
	Size        int64
	Attachments []mail.Attachment
	ReceiptTo   string // where the sender asks a read receipt to go; "" if not
}

// MessageRef says where a stored message lives on the server: enough to
// address it with an IMAP command.
type MessageRef struct {
	ID          int64
	AccountID   int64 // the mail account the message belongs to
	MailboxID   int64
	Role        string // what its mailbox is for: inbox, trash, junk, ... or ""
	Mailbox     string // mailbox name on the server, e.g. "INBOX"
	UID         uint32
	UIDValidity uint32 // of the mailbox at the last sync
	Flags       []string
}

// ServerFacts is what the mail server says about a message besides its
// content: its size, RFC822.SIZE, and when it arrived there, INTERNALDATE.
// With the Message-ID they recognise the same message in another mailbox
// (see FindCopies). Zero values when unknown.
type ServerFacts struct {
	Size int64
	Date time.Time
}

// SaveMessage stores a parsed message together with its raw bytes, its IMAP
// flags (such as \Seen), its attachment list and what the server says about
// it. It reports whether the message was new: saving the same (mailbox, uid)
// again changes nothing and returns false.
//
// The message and its attachments are written in one transaction, so a
// message never exists without its attachments.
func (s *Store) SaveMessage(ctx context.Context, mailboxID int64, uid uint32, raw []byte, flags []string, m *mail.Message, facts ServerFacts) (bool, error) {
	return s.saveMessage(ctx, mailboxID, uid, raw, flags, m, facts, false)
}

// SaveFoundMessage stores a message that a search on the mail server found,
// older than the run of messages the sync keeps (see migration 0011): the
// search shows it, the mailbox's list does not, until fetching older mail
// reaches it. Like SaveMessage it reports whether it was new.
func (s *Store) SaveFoundMessage(ctx context.Context, mailboxID int64, uid uint32, raw []byte, flags []string, m *mail.Message, facts ServerFacts) (bool, error) {
	return s.saveMessage(ctx, mailboxID, uid, raw, flags, m, facts, true)
}

func (s *Store) saveMessage(ctx context.Context, mailboxID int64, uid uint32, raw []byte, flags []string, m *mail.Message, facts ServerFacts, fromSearch bool) (bool, error) {
	var fromName, fromAddr string
	if len(m.From) > 0 {
		fromName, fromAddr = clean(m.From[0].Name), clean(m.From[0].Email)
	}
	var sentAt *time.Time // nil becomes NULL
	if !m.Date.IsZero() {
		sentAt = &m.Date
	}
	// The size of the message on the server, roughly: what was downloaded
	// plus the attachments left there.
	size := int64(len(raw))
	for _, a := range m.Attachments {
		if a.OnServer != nil {
			size += a.Size
		}
	}

	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return false, fmt.Errorf("begin transaction: %w", err)
	}
	// Undoes everything unless Commit succeeded. After a successful Commit it
	// does nothing (it returns pgx.ErrTxClosed, which we ignore), so it is
	// safe to defer unconditionally.
	defer tx.Rollback(ctx) //nolint:errcheck

	// Both facts or neither: one alone cannot recognise a copy.
	var serverSize *int64
	var serverDate *time.Time
	if facts.Size > 0 && !facts.Date.IsZero() {
		serverSize, serverDate = &facts.Size, &facts.Date
	}

	var id int64
	err = tx.QueryRow(ctx, `
		INSERT INTO messages
			(mailbox_id, uid, message_id, from_name, from_addr, to_addrs, cc_addrs,
			 subject, sent_at, text_body, html_body, size, raw, flags, from_search,
			 server_size, server_date, receipt_to)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16, $17, $18)
		ON CONFLICT (mailbox_id, uid) DO NOTHING
		RETURNING id`,
		mailboxID, uid, clean(m.MessageID), fromName, fromAddr,
		addrStrings(m.To), addrStrings(m.Cc),
		clean(m.Subject), sentAt, clean(m.TextBody), clean(m.HTMLBody),
		size, raw, cleanFlags(flags), fromSearch, serverSize, serverDate, clean(m.ReceiptTo),
	).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil // conflict: already stored, nothing was inserted
	}
	if err != nil {
		return false, fmt.Errorf("insert message uid %d: %w", uid, err)
	}

	for i, a := range m.Attachments {
		var part, encoding string // empty: the content is in raw
		if a.OnServer != nil {
			part, encoding = a.OnServer.Part, a.OnServer.Encoding
		}
		_, err := tx.Exec(ctx, `
			INSERT INTO attachments
				(message_id, part_index, filename, content_type, size, content_id, inline,
				 server_part, server_encoding)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)`,
			id, i, clean(a.Filename), clean(a.ContentType), a.Size, clean(a.ContentID), a.Inline,
			part, clean(encoding))
		if err != nil {
			return false, fmt.Errorf("insert attachment %d of message uid %d: %w", i, uid, err)
		}
	}

	if err := saveReceipt(ctx, tx, mailboxID, m, fromAddr); err != nil {
		return false, fmt.Errorf("message uid %d: %w", uid, err)
	}

	if err := tx.Commit(ctx); err != nil {
		return false, fmt.Errorf("commit message uid %d: %w", uid, err)
	}
	return true, nil
}

// ListMessages returns up to limit messages of a mailbox, newest first;
// messages without a date come last. With the zero Cursor it starts at the
// newest message, otherwise right after the message the cursor was made from.
//
// Unlike LIMIT/OFFSET, this does not skip or repeat messages when new mail
// arrives between two pages, and a deep page costs as little as the first.
func (s *Store) ListMessages(ctx context.Context, mailboxID int64, limit int, after Cursor) ([]MessageSummary, error) {
	return s.listMessages(ctx, mailboxID, limit, after, thisMailbox, "")
}

// thisMailbox keeps the messages of the mailbox $1, and withDrafts those
// of it and of the Drafts of its account.
const (
	thisMailbox = `mailbox_id = $1`
	withDrafts  = `mailbox_id IN ($1, (
		    SELECT d.id FROM mailboxes d JOIN mailboxes s ON s.account_id = d.account_id
		    WHERE s.id = $1 AND d.role = 'drafts' LIMIT 1))`
)

// ListOutgoing lists like ListMessages the messages of the mailbox, Sent,
// together with those of its account's Drafts: all the mail of the user's
// own, sent or not yet, in one list.
func (s *Store) ListOutgoing(ctx context.Context, mailboxID int64, limit int, after Cursor) ([]MessageSummary, error) {
	return s.listMessages(ctx, mailboxID, limit, after, withDrafts, "")
}

// notElsewhere keeps the messages of a mailbox that have no copy (see
// CopiesOf) in their account's inbox, Sent or Drafts, nor in Spam or Trash.
// In Gmail's All Mail that is the archived mail. A message without a
// Message-ID cannot be recognised elsewhere, and stays.
const notElsewhere = `
		AND NOT (m.message_id <> '' AND EXISTS (
		    SELECT 1 FROM messages c
		    JOIN mailboxes b ON b.id = c.mailbox_id
		    WHERE b.account_id = (SELECT account_id FROM mailboxes WHERE id = $1)
		      AND b.role IN ('inbox', 'sent', 'drafts', 'junk', 'trash')
		      AND c.message_id = m.message_id
		      AND c.server_size = m.server_size AND c.server_date = m.server_date))`

// ListArchived lists like ListMessages the messages of the mailbox that
// are nowhere else but in labels: with Gmail's All Mail, the archived ones,
// which Gmail shows in no mailbox of their own.
func (s *Store) ListArchived(ctx context.Context, mailboxID int64, limit int, after Cursor) ([]MessageSummary, error) {
	return s.listMessages(ctx, mailboxID, limit, after, thisMailbox, notElsewhere)
}

// listMessages is ListMessages of the mailboxes in says (thisMailbox or
// withDrafts), with more conditions on the messages m.
func (s *Store) listMessages(ctx context.Context, mailboxID int64, limit int, after Cursor, in, where string) ([]MessageSummary, error) {
	if limit <= 0 {
		return nil, fmt.Errorf("list messages: invalid limit %d", limit)
	}

	// The sort key and the index of migration 0002 must match exactly.
	const sortKey = `COALESCE(sent_at, '-infinity')`
	query := `
		SELECT id, uid, from_name, from_addr, to_addrs, subject, sent_at, flags,
		       EXISTS (SELECT 1 FROM attachments a WHERE a.message_id = m.id AND NOT a.inline),
		       m.message_id <> '' AND EXISTS (
		           SELECT 1 FROM read_receipts r JOIN mailboxes mb ON mb.account_id = r.account_id
		           WHERE mb.id = m.mailbox_id AND r.message_id = m.message_id),
		       ` + labelsColumn("m") + `
		FROM messages m
		WHERE ` + in + ` AND NOT from_search` + where
	args := []any{mailboxID, limit}
	if after.ID != 0 {
		var sentAt *time.Time // nil becomes NULL, which COALESCE turns into -infinity
		if !after.SentAt.IsZero() {
			sentAt = &after.SentAt
		}
		// Row comparison: an earlier date, or the same date and a smaller id.
		query += ` AND (` + sortKey + `, id) < (COALESCE($3::timestamptz, '-infinity'), $4)`
		args = append(args, sentAt, after.ID)
	}
	query += ` ORDER BY ` + sortKey + ` DESC, id DESC LIMIT $2`

	rows, err := s.pool.Query(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("list messages: %w", err)
	}
	defer rows.Close()

	var list []MessageSummary
	for rows.Next() {
		var (
			ms     MessageSummary
			to     []string
			sentAt *time.Time
		)
		err := rows.Scan(&ms.ID, &ms.UID, &ms.From.Name, &ms.From.Email, &to, &ms.Subject, &sentAt,
			&ms.Flags, &ms.HasAttachments, &ms.ReadReceipt, &ms.Labels)
		if err != nil {
			return nil, fmt.Errorf("scan message row: %w", err)
		}
		ms.To = parseAddrStrings(to)
		if sentAt != nil {
			ms.SentAt = *sentAt
		}
		list = append(list, ms)
	}
	// rows.Next returns false on both "no more rows" and on an error; Err tells which.
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list messages: %w", err)
	}
	return list, nil
}

// OldestUID returns the lowest UID stored for the mailbox, or 0 if none is:
// the place from which older messages are fetched.
func (s *Store) OldestUID(ctx context.Context, mailboxID int64) (uint32, error) {
	var uid *int64 // NULL when the mailbox has no messages
	// Messages a search found below the run the sync keeps do not count.
	if err := s.pool.QueryRow(ctx, `SELECT min(uid) FROM messages WHERE mailbox_id = $1 AND NOT from_search`, mailboxID).Scan(&uid); err != nil {
		return 0, fmt.Errorf("oldest uid: %w", err)
	}
	if uid == nil {
		return 0, nil
	}
	return uint32(*uid), nil
}

// GetMessage returns one message with its attachment list, or ErrNotFound.
// The raw bytes are not loaded; they can be large and are rarely needed.
func (s *Store) GetMessage(ctx context.Context, id int64) (*StoredMessage, error) {
	var (
		sm     StoredMessage
		to, cc []string
		sentAt *time.Time
	)
	err := s.pool.QueryRow(ctx, `
		SELECT id, mailbox_id, uid, message_id, from_name, from_addr, to_addrs, cc_addrs,
		       subject, sent_at, text_body, html_body, flags, size, receipt_to
		FROM messages WHERE id = $1`, id).
		Scan(&sm.ID, &sm.MailboxID, &sm.UID, &sm.MessageID, &sm.From.Name, &sm.From.Email, &to, &cc,
			&sm.Subject, &sentAt, &sm.TextBody, &sm.HTMLBody, &sm.Flags, &sm.Size, &sm.ReceiptTo)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, fmt.Errorf("message %d: %w", id, ErrNotFound)
	}
	if err != nil {
		return nil, fmt.Errorf("get message %d: %w", id, err)
	}
	sm.To, sm.Cc = parseAddrStrings(to), parseAddrStrings(cc)
	if sentAt != nil {
		sm.SentAt = *sentAt
	}

	// content IS NOT NULL: whether it has been fetched, without reading it.
	rows, err := s.pool.Query(ctx, `
		SELECT filename, content_type, size, content_id, inline,
		       server_part, server_encoding, content IS NOT NULL
		FROM attachments WHERE message_id = $1 ORDER BY part_index`, id)
	if err != nil {
		return nil, fmt.Errorf("get attachments of message %d: %w", id, err)
	}
	defer rows.Close()

	for rows.Next() {
		var a mail.Attachment
		var sp mail.ServerPart
		if err := rows.Scan(&a.Filename, &a.ContentType, &a.Size, &a.ContentID, &a.Inline,
			&sp.Part, &sp.Encoding, &sp.Fetched); err != nil {
			return nil, fmt.Errorf("scan attachment row: %w", err)
		}
		if sp.Part != "" {
			a.OnServer = &sp
		}
		sm.Attachments = append(sm.Attachments, a)
		if !a.Inline {
			sm.HasAttachments = true
		}
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("get attachments of message %d: %w", id, err)
	}
	return &sm, nil
}

// AttachmentContent returns the content of an attachment that was left on
// the mail server and fetched since, by its position in the message; nil if
// it has not been fetched yet. ErrNotFound means there is no such
// attachment.
func (s *Store) AttachmentContent(ctx context.Context, messageID int64, index int) ([]byte, error) {
	var content []byte
	err := s.pool.QueryRow(ctx, `
		SELECT content FROM attachments WHERE message_id = $1 AND part_index = $2`,
		messageID, index).Scan(&content)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, fmt.Errorf("attachment %d of message %d: %w", index, messageID, ErrNotFound)
	}
	if err != nil {
		return nil, fmt.Errorf("get attachment %d of message %d: %w", index, messageID, err)
	}
	return content, nil
}

// SetAttachmentContent keeps the content of an attachment fetched from the
// mail server, so it is not fetched again. Its size, until now an estimate,
// becomes the real one.
func (s *Store) SetAttachmentContent(ctx context.Context, messageID int64, index int, content []byte) error {
	tag, err := s.pool.Exec(ctx, `
		UPDATE attachments SET content = $3, size = $4
		WHERE message_id = $1 AND part_index = $2`,
		messageID, index, content, len(content))
	if err != nil {
		return fmt.Errorf("store attachment %d of message %d: %w", index, messageID, err)
	}
	if tag.RowsAffected() == 0 {
		return fmt.Errorf("attachment %d of message %d: %w", index, messageID, ErrNotFound)
	}
	return nil
}

// GetMessageRef returns where the message with this id lives on the server,
// or ErrNotFound.
func (s *Store) GetMessageRef(ctx context.Context, id int64) (MessageRef, error) {
	ref := MessageRef{ID: id}
	err := s.pool.QueryRow(ctx, `
		SELECT b.account_id, m.mailbox_id, b.role, b.name, m.uid, b.uidvalidity, m.flags
		FROM messages m JOIN mailboxes b ON b.id = m.mailbox_id
		WHERE m.id = $1`, id).
		Scan(&ref.AccountID, &ref.MailboxID, &ref.Role, &ref.Mailbox, &ref.UID, &ref.UIDValidity, &ref.Flags)
	if errors.Is(err, pgx.ErrNoRows) {
		return MessageRef{}, fmt.Errorf("message %d: %w", id, ErrNotFound)
	}
	if err != nil {
		return MessageRef{}, fmt.Errorf("get message %d: %w", id, err)
	}
	return ref, nil
}

// CopiesOf returns where the message with the given id is stored: the
// message itself and every copy of it in another mailbox of its account,
// recognised as the sync recognises them (see CopyKey). With Gmail these
// are its labels, Inbox and All Mail among them. A message the key cannot
// recognise has no copies but itself. ErrNotFound if there is no message
// with the id.
func (s *Store) CopiesOf(ctx context.Context, id int64) ([]MessageRef, error) {
	rows, err := s.pool.Query(ctx, `
		WITH m AS (
			SELECT m.id, m.message_id, m.server_size, m.server_date, b.account_id
			FROM messages m JOIN mailboxes b ON b.id = m.mailbox_id
			WHERE m.id = $1
		)
		SELECT c.id, b.account_id, c.mailbox_id, b.role, b.name, c.uid, b.uidvalidity, c.flags
		FROM m
		JOIN messages c ON c.id = m.id
		     OR (m.message_id <> '' AND c.message_id = m.message_id
		         AND c.server_size = m.server_size AND c.server_date = m.server_date)
		JOIN mailboxes b ON b.id = c.mailbox_id AND b.account_id = m.account_id
		ORDER BY c.id`, id)
	if err != nil {
		return nil, fmt.Errorf("copies of message %d: %w", id, err)
	}
	copies, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (MessageRef, error) {
		var r MessageRef
		err := row.Scan(&r.ID, &r.AccountID, &r.MailboxID, &r.Role, &r.Mailbox, &r.UID, &r.UIDValidity, &r.Flags)
		return r, err
	})
	if err != nil {
		return nil, fmt.Errorf("copies of message %d: %w", id, err)
	}
	if len(copies) == 0 {
		return nil, fmt.Errorf("message %d: %w", id, ErrNotFound)
	}
	return copies, nil
}

// LabelsOf returns the ids of the labels the message with the given id has:
// the mailboxes without a role (see Mailbox.Role) that hold it or a copy of
// it (see CopiesOf), in ascending order.
func (s *Store) LabelsOf(ctx context.Context, id int64) ([]int64, error) {
	copies, err := s.CopiesOf(ctx, id)
	if err != nil {
		return nil, err
	}
	return Labels(copies), nil
}

// Labels picks the labels out of the copies of a message: the ids of the
// mailboxes without a role, each once, ascending. Never nil, so that no
// labels is [] in JSON.
func Labels(copies []MessageRef) []int64 {
	labels := []int64{}
	for _, c := range copies {
		if c.Role == "" && !slices.Contains(labels, c.MailboxID) {
			labels = append(labels, c.MailboxID)
		}
	}
	slices.Sort(labels)
	return labels
}

// AccountsOf returns the account of each of the messages with the given
// ids, by message id. An id with no message is left out.
func (s *Store) AccountsOf(ctx context.Context, ids []int64) (map[int64]int64, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT m.id, b.account_id FROM messages m JOIN mailboxes b ON b.id = m.mailbox_id
		WHERE m.id = ANY ($1)`, ids)
	if err != nil {
		return nil, fmt.Errorf("accounts of messages: %w", err)
	}
	defer rows.Close()
	accounts := make(map[int64]int64, len(ids))
	for rows.Next() {
		var id, account int64
		if err := rows.Scan(&id, &account); err != nil {
			return nil, fmt.Errorf("accounts of messages: %w", err)
		}
		accounts[id] = account
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("accounts of messages: %w", err)
	}
	return accounts, nil
}

// GetRaw returns the original bytes of a stored message, or ErrNotFound.
// GetMessage leaves them out because they can be large.
func (s *Store) GetRaw(ctx context.Context, id int64) ([]byte, error) {
	var raw []byte
	err := s.pool.QueryRow(ctx, `SELECT raw FROM messages WHERE id = $1`, id).Scan(&raw)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, fmt.Errorf("message %d: %w", id, ErrNotFound)
	}
	if err != nil {
		return nil, fmt.Errorf("get raw message %d: %w", id, err)
	}
	return raw, nil
}

// ClearMailbox deletes every stored message of the mailbox, after it was
// emptied on the server, and records that nothing older is left there. It
// returns how many were stored.
func (s *Store) ClearMailbox(ctx context.Context, mailboxID int64) (int, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return 0, fmt.Errorf("begin transaction: %w", err)
	}
	defer tx.Rollback(ctx) //nolint:errcheck

	tag, err := tx.Exec(ctx, `DELETE FROM messages WHERE mailbox_id = $1`, mailboxID)
	if err != nil {
		return 0, fmt.Errorf("clear mailbox %d: %w", mailboxID, err)
	}
	if _, err := tx.Exec(ctx, `UPDATE mailboxes SET history_complete = true WHERE id = $1`, mailboxID); err != nil {
		return 0, fmt.Errorf("clear mailbox %d: %w", mailboxID, err)
	}
	if err := tx.Commit(ctx); err != nil {
		return 0, fmt.Errorf("clear mailbox %d: %w", mailboxID, err)
	}
	return int(tag.RowsAffected()), nil
}

// FoundUIDs returns the UIDs of the mailbox's messages that a search on the
// mail server found and that are not part of the run the sync keeps yet.
func (s *Store) FoundUIDs(ctx context.Context, mailboxID int64) ([]uint32, error) {
	rows, err := s.pool.Query(ctx, `SELECT uid FROM messages WHERE mailbox_id = $1 AND from_search ORDER BY uid`, mailboxID)
	if err != nil {
		return nil, fmt.Errorf("found uids: %w", err)
	}
	uids, err := pgx.CollectRows(rows, pgx.RowTo[uint32])
	if err != nil {
		return nil, fmt.Errorf("found uids: %w", err)
	}
	return uids, nil
}

// StoredUIDs returns which of the given UIDs of the mailbox are stored.
func (s *Store) StoredUIDs(ctx context.Context, mailboxID int64, uids []uint32) (map[uint32]bool, error) {
	rows, err := s.pool.Query(ctx, `SELECT uid FROM messages WHERE mailbox_id = $1 AND uid = ANY ($2)`, mailboxID, uids)
	if err != nil {
		return nil, fmt.Errorf("stored uids: %w", err)
	}
	found, err := pgx.CollectRows(rows, pgx.RowTo[uint32])
	if err != nil {
		return nil, fmt.Errorf("stored uids: %w", err)
	}
	stored := make(map[uint32]bool, len(found))
	for _, uid := range found {
		stored[uid] = true
	}
	return stored, nil
}

// JoinFound makes the messages a search found part of the mailbox's run
// once fetching older mail has reached them: those with a UID of from or
// higher, from being the oldest UID the fetch went down to. It returns how
// many joined.
func (s *Store) JoinFound(ctx context.Context, mailboxID int64, from uint32) (int, error) {
	tag, err := s.pool.Exec(ctx, `
		UPDATE messages SET from_search = false
		WHERE mailbox_id = $1 AND from_search AND uid >= $2`,
		mailboxID, from)
	if err != nil {
		return 0, fmt.Errorf("join found messages: %w", err)
	}
	return int(tag.RowsAffected()), nil
}

// MessageFlags returns the flags of every message stored in the mailbox, by UID.
func (s *Store) MessageFlags(ctx context.Context, mailboxID int64) (map[uint32][]string, error) {
	rows, err := s.pool.Query(ctx, `SELECT uid, flags FROM messages WHERE mailbox_id = $1`, mailboxID)
	if err != nil {
		return nil, fmt.Errorf("list message flags: %w", err)
	}
	defer rows.Close()

	flags := map[uint32][]string{}
	for rows.Next() {
		var (
			uid uint32
			f   []string
		)
		if err := rows.Scan(&uid, &f); err != nil {
			return nil, fmt.Errorf("scan message flags: %w", err)
		}
		flags[uid] = f
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list message flags: %w", err)
	}
	return flags, nil
}

// SetFlags replaces the flags of one stored message, or returns ErrNotFound.
func (s *Store) SetFlags(ctx context.Context, mailboxID int64, uid uint32, flags []string) error {
	tag, err := s.pool.Exec(ctx,
		`UPDATE messages SET flags = $3 WHERE mailbox_id = $1 AND uid = $2`,
		mailboxID, uid, cleanFlags(flags))
	if err != nil {
		return fmt.Errorf("set flags of uid %d: %w", uid, err)
	}
	if tag.RowsAffected() == 0 {
		return fmt.Errorf("message uid %d: %w", uid, ErrNotFound)
	}
	return nil
}

// DeleteMessages removes stored messages (and their attachments) by UID and
// returns how many existed. It touches only the local copy.
func (s *Store) DeleteMessages(ctx context.Context, mailboxID int64, uids []uint32) (int, error) {
	if len(uids) == 0 {
		return 0, nil
	}
	tag, err := s.pool.Exec(ctx,
		`DELETE FROM messages WHERE mailbox_id = $1 AND uid = ANY($2)`,
		mailboxID, uids)
	if err != nil {
		return 0, fmt.Errorf("delete messages: %w", err)
	}
	return int(tag.RowsAffected()), nil
}

// cleanFlags returns flags in a form the text[] column accepts: never nil.
func cleanFlags(flags []string) []string {
	out := make([]string, 0, len(flags))
	for _, f := range flags {
		out = append(out, clean(f))
	}
	return out
}

// addrStrings formats addresses for a text[] column. It never returns nil:
// a nil slice would be stored as NULL, which the column does not allow.
func addrStrings(list []mail.Address) []string {
	out := make([]string, 0, len(list))
	for _, a := range list {
		out = append(out, clean(a.String()))
	}
	return out
}

// parseAddrStrings reverses addrStrings. Like it, it never returns nil.
func parseAddrStrings(list []string) []mail.Address {
	out := make([]mail.Address, 0, len(list))
	for _, s := range list {
		out = append(out, parseAddrString(s))
	}
	return out
}

// parseAddrString reverses mail.Address.String, which wrote the column:
// "Name <email>" or just "email". It is not a general address parser; it
// only needs to read back what we wrote, so a name may contain anything.
func parseAddrString(s string) mail.Address {
	if i := strings.LastIndex(s, " <"); i >= 0 && strings.HasSuffix(s, ">") {
		return mail.Address{Name: s[:i], Email: s[i+2 : len(s)-1]}
	}
	return mail.Address{Email: s}
}

// clean makes a string safe for a Postgres TEXT column, which cannot hold NUL
// bytes or invalid UTF-8. Real mail contains both now and then, for example
// after decoding an unknown charset.
func clean(s string) string {
	s = strings.ReplaceAll(s, "\x00", "")
	return strings.ToValidUTF8(s, "�")
}
