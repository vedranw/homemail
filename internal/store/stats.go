package store

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
)

// StatsMessage is what the start page counts of one message: who sent it,
// when it arrived and what kind of mail it is. It is read from a few header
// fields; the message itself need not be stored.
type StatsMessage struct {
	UID         uint32
	ReceivedAt  time.Time
	MessageID   string
	Kind        string // person, newsletter, automated, spam or sent
	FromName    string
	FromAddr    string
	FromDomain  string
	ListID      string
	Unsubscribe string
	// UnsubscribePost is true when Unsubscribe is a one-click link (RFC
	// 8058): it is POSTed to, not opened.
	UnsubscribePost bool
	Seen            bool
}

// StatsState says how far the counts of a mailbox reach.
type StatsState struct {
	// UIDValidity is the numbering the stored UIDs belong to.
	UIDValidity uint32
	// Since is how far back every message of the mailbox is counted; zero
	// if it never was.
	Since time.Time
	// CountedAt is when the mail server was last asked; zero if never.
	CountedAt time.Time
}

// StatsState returns how far the counts of the mailbox reach.
func (s *Store) StatsState(ctx context.Context, mailboxID int64) (StatsState, error) {
	var (
		st             StatsState
		since, counted *time.Time // NULL until the first count
	)
	err := s.pool.QueryRow(ctx,
		`SELECT stats_uidvalidity, stats_since, stats_counted_at FROM mailboxes WHERE id = $1`,
		mailboxID).Scan(&st.UIDValidity, &since, &counted)
	if errors.Is(err, pgx.ErrNoRows) {
		return StatsState{}, fmt.Errorf("mailbox %d: %w", mailboxID, ErrNotFound)
	}
	if err != nil {
		return StatsState{}, fmt.Errorf("get stats state: %w", err)
	}
	if since != nil {
		st.Since = *since
	}
	if counted != nil {
		st.CountedAt = *counted
	}
	return st, nil
}

// ResetStats forgets what was counted in the mailbox and records the
// UIDVALIDITY that new counts belong to. It is used for the first count and
// when the server renumbered the mailbox.
func (s *Store) ResetStats(ctx context.Context, mailboxID int64, uidValidity uint32) error {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin transaction: %w", err)
	}
	defer tx.Rollback(ctx) //nolint:errcheck

	_, err = tx.Exec(ctx, `
		UPDATE mailboxes SET stats_uidvalidity = $2, stats_since = NULL, stats_counted_at = NULL
		WHERE id = $1`, mailboxID, uidValidity)
	if err != nil {
		return fmt.Errorf("reset stats: %w", err)
	}
	if _, err := tx.Exec(ctx, `DELETE FROM stats_messages WHERE mailbox_id = $1`, mailboxID); err != nil {
		return fmt.Errorf("delete stats of mailbox %d: %w", mailboxID, err)
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("commit reset of stats: %w", err)
	}
	return nil
}

// CountedUIDs returns which of the given UIDs of the mailbox are counted
// already.
func (s *Store) CountedUIDs(ctx context.Context, mailboxID int64, uids []uint32) (map[uint32]bool, error) {
	rows, err := s.pool.Query(ctx,
		`SELECT uid FROM stats_messages WHERE mailbox_id = $1 AND uid = ANY ($2)`,
		mailboxID, uids)
	if err != nil {
		return nil, fmt.Errorf("counted uids: %w", err)
	}
	found, err := pgx.CollectRows(rows, pgx.RowTo[uint32])
	if err != nil {
		return nil, fmt.Errorf("counted uids: %w", err)
	}
	counted := make(map[uint32]bool, len(found))
	for _, uid := range found {
		counted[uid] = true
	}
	return counted, nil
}

// SaveStats stores what is counted of the given messages. A message that is
// counted already is left as it is.
func (s *Store) SaveStats(ctx context.Context, mailboxID int64, msgs []StatsMessage) error {
	// A batch sends every INSERT at once and reads the answers afterwards:
	// one round trip to the database instead of one per message.
	b := &pgx.Batch{}
	for _, m := range msgs {
		b.Queue(`
			INSERT INTO stats_messages (mailbox_id, uid, received_at, message_id, kind,
				from_name, from_addr, from_domain, list_id, unsubscribe, unsubscribe_post, seen)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12)
			ON CONFLICT (mailbox_id, uid) DO NOTHING`,
			mailboxID, m.UID, m.ReceivedAt, m.MessageID, m.Kind,
			m.FromName, m.FromAddr, m.FromDomain, m.ListID, m.Unsubscribe, m.UnsubscribePost, m.Seen)
	}
	if err := s.pool.SendBatch(ctx, b).Close(); err != nil {
		return fmt.Errorf("save stats: %w", err)
	}
	return nil
}

// SetStatsSeen records which counted messages of the mailbox are read, by
// UID. UIDs that are not counted are ignored.
func (s *Store) SetStatsSeen(ctx context.Context, mailboxID int64, seen map[uint32]bool) error {
	uids := make([]uint32, 0, len(seen))
	values := make([]bool, 0, len(seen))
	for uid, v := range seen {
		uids = append(uids, uid)
		values = append(values, v)
	}
	// unnest turns the two arrays into a table of (uid, seen) rows, so one
	// UPDATE sets them all.
	_, err := s.pool.Exec(ctx, `
		UPDATE stats_messages s SET seen = v.seen
		FROM unnest($2::bigint[], $3::boolean[]) AS v (uid, seen)
		WHERE s.mailbox_id = $1 AND s.uid = v.uid AND s.seen <> v.seen`,
		mailboxID, uids, values)
	if err != nil {
		return fmt.Errorf("set stats seen: %w", err)
	}
	return nil
}

// SetStatsCounted records that every message of the mailbox since the given
// time is counted. The reach only grows: counting the last week after the
// last month were counted leaves it at a month.
func (s *Store) SetStatsCounted(ctx context.Context, mailboxID int64, since time.Time) error {
	_, err := s.pool.Exec(ctx, `
		UPDATE mailboxes
		SET stats_since = LEAST(stats_since, $2), stats_counted_at = now()
		WHERE id = $1`, mailboxID, since)
	if err != nil {
		return fmt.Errorf("set stats counted: %w", err)
	}
	return nil
}

// MailStats is what arrived since some time, counted. A message stored in
// two mailboxes (Gmail's INBOX and All Mail) counts once.
type MailStats struct {
	Kinds       map[string]int    // messages by kind
	Days        []DayCount        // messages by day and kind; days without any are missing
	Senders     []DomainCount     // mail that is not spam or sent, by sender domain, most first
	SpamSenders []DomainCount     // spam by sender domain, most first
	Newsletters []NewsletterCount // most first
}

// DayCount is how many messages of a kind arrived on a day.
type DayCount struct {
	Day   time.Time // midnight UTC of the day; only the date counts
	Kind  string
	Count int
}

// DomainCount is how many messages came from a domain.
type DomainCount struct {
	Domain string
	Count  int
}

// NewsletterCount is how many issues of a newsletter arrived and how many of
// them are read.
type NewsletterCount struct {
	// Key names the newsletter: its List-Id, or the sender's address for
	// one without. NewsletterLink and MarkUnsubscribed take it.
	Key         string
	Name        string // the sender's name, from the newest issue
	Address     string // the sender's address, from the newest issue
	Domain      string
	Unsubscribe string // a link from the newest issue that has one
	OneClick    bool   // that link is a one-click one (RFC 8058)
	Count       int
	Read        int
	// Unsubscribed is when the user unsubscribed here; nil if not.
	Unsubscribed *time.Time
}

// counted is the messages the stats are made of: those of the account that
// arrived since $2, each Message-ID once. It is the start of every query in
// MailStats. A message without a Message-ID cannot be matched with others
// and is its own. For a message counted as spam in one mailbox and as
// something else in another, spam wins.
const counted = `
	WITH m AS (
		SELECT DISTINCT ON (key) s.*
		FROM (
			SELECT s.*, CASE WHEN s.message_id <> '' THEN s.message_id
			                 ELSE s.mailbox_id::text || '/' || s.uid::text END AS key
			FROM stats_messages s
			JOIN mailboxes mb ON mb.id = s.mailbox_id
			WHERE mb.account_id = $1 AND s.received_at >= $2
		) s
		ORDER BY key, s.kind = 'spam' DESC, s.received_at
	)`

// MailStats counts the account's mail that arrived since the given time.
// Days begin at midnight in the time zone named by tz, such as
// "Europe/Zagreb". Each list holds at most top entries.
func (s *Store) MailStats(ctx context.Context, accountID int64, since time.Time, tz string, top int) (MailStats, error) {
	stats := MailStats{Kinds: map[string]int{}}

	rows, err := s.pool.Query(ctx, counted+`
		SELECT kind, count(*) FROM m GROUP BY kind`, accountID, since)
	if err != nil {
		return MailStats{}, fmt.Errorf("count by kind: %w", err)
	}
	var (
		kind string
		n    int
	)
	_, err = pgx.ForEachRow(rows, []any{&kind, &n}, func() error {
		stats.Kinds[kind] = n
		return nil
	})
	if err != nil {
		return MailStats{}, fmt.Errorf("count by kind: %w", err)
	}

	// AT TIME ZONE turns the moment into the clock time in tz, and ::date
	// keeps its day.
	rows, err = s.pool.Query(ctx, counted+`
		SELECT (received_at AT TIME ZONE $3)::date, kind, count(*)
		FROM m GROUP BY 1, 2 ORDER BY 1, 2`, accountID, since, tz)
	if err != nil {
		return MailStats{}, fmt.Errorf("count by day: %w", err)
	}
	stats.Days, err = pgx.CollectRows(rows, pgx.RowToStructByPos[DayCount])
	if err != nil {
		return MailStats{}, fmt.Errorf("count by day: %w", err)
	}

	stats.Senders, err = s.countDomains(ctx, accountID, since, top, `kind IN ('person', 'newsletter', 'automated')`)
	if err != nil {
		return MailStats{}, err
	}
	stats.SpamSenders, err = s.countDomains(ctx, accountID, since, top, `kind = 'spam'`)
	if err != nil {
		return MailStats{}, err
	}

	// One newsletter is one List-Id, or one sender address for those that
	// have none. array_agg(... ORDER BY ...)[1] picks a value from the
	// newest issue.
	rows, err = s.pool.Query(ctx, counted+`,
	n AS (
		SELECT CASE WHEN list_id <> '' THEN list_id ELSE from_addr END AS key,
		       (array_agg(from_name ORDER BY received_at DESC))[1] AS name,
		       (array_agg(from_addr ORDER BY received_at DESC))[1] AS addr,
		       (array_agg(from_domain ORDER BY received_at DESC))[1] AS domain,
		       (array_agg(unsubscribe ORDER BY unsubscribe = '', received_at DESC))[1] AS link,
		       (array_agg(unsubscribe_post ORDER BY unsubscribe = '', received_at DESC))[1] AS post,
		       count(*) AS issues,
		       count(*) FILTER (WHERE seen) AS read
		FROM m
		WHERE kind = 'newsletter'
		GROUP BY 1
	)
	SELECT n.key, n.name, n.addr, n.domain, n.link, n.post, n.issues, n.read, u.at
	FROM n
	LEFT JOIN unsubscribes u ON u.account_id = $1 AND u.newsletter = n.key
	ORDER BY n.issues DESC, n.addr
	LIMIT $3`, accountID, since, top)
	if err != nil {
		return MailStats{}, fmt.Errorf("count newsletters: %w", err)
	}
	stats.Newsletters, err = pgx.CollectRows(rows, pgx.RowToStructByPos[NewsletterCount])
	if err != nil {
		return MailStats{}, fmt.Errorf("count newsletters: %w", err)
	}
	return stats, nil
}

// countDomains counts the messages that match where by sender domain.
func (s *Store) countDomains(ctx context.Context, accountID int64, since time.Time, top int, where string) ([]DomainCount, error) {
	rows, err := s.pool.Query(ctx, counted+`
		SELECT from_domain, count(*) FROM m
		WHERE from_domain <> '' AND `+where+`
		GROUP BY 1 ORDER BY 2 DESC, 1
		LIMIT $3`, accountID, since, top)
	if err != nil {
		return nil, fmt.Errorf("count by domain: %w", err)
	}
	list, err := pgx.CollectRows(rows, pgx.RowToStructByPos[DomainCount])
	if err != nil {
		return nil, fmt.Errorf("count by domain: %w", err)
	}
	return list, nil
}

// UnsubscribeLink is how to unsubscribe from a newsletter, from its newest
// issue that says.
type UnsubscribeLink struct {
	Name     string // the sender's name, or address
	Link     string // an https, http or mailto link
	OneClick bool   // POST to it (RFC 8058) instead of opening it
}

// NewsletterLink returns how to unsubscribe from the account's newsletter
// key (see NewsletterCount.Key), from the newest issue counted that has a
// link; ErrNotFound if none has.
func (s *Store) NewsletterLink(ctx context.Context, accountID int64, key string) (UnsubscribeLink, error) {
	var l UnsubscribeLink
	err := s.pool.QueryRow(ctx, `
		SELECT CASE WHEN s.from_name <> '' THEN s.from_name ELSE s.from_addr END, s.unsubscribe, s.unsubscribe_post
		FROM stats_messages s
		JOIN mailboxes mb ON mb.id = s.mailbox_id
		WHERE mb.account_id = $1 AND s.unsubscribe <> '' AND s.kind = 'newsletter'
		  AND CASE WHEN s.list_id <> '' THEN s.list_id ELSE s.from_addr END = $2
		ORDER BY s.received_at DESC
		LIMIT 1`, accountID, key).Scan(&l.Name, &l.Link, &l.OneClick)
	if errors.Is(err, pgx.ErrNoRows) {
		return UnsubscribeLink{}, fmt.Errorf("newsletter %q: %w", key, ErrNotFound)
	}
	if err != nil {
		return UnsubscribeLink{}, fmt.Errorf("get unsubscribe link: %w", err)
	}
	return l, nil
}

// MarkUnsubscribed records that the user unsubscribed from the account's
// newsletter key, how being one_click or mail.
func (s *Store) MarkUnsubscribed(ctx context.Context, accountID int64, key, how string) error {
	_, err := s.pool.Exec(ctx, `
		INSERT INTO unsubscribes (account_id, newsletter, how) VALUES ($1, $2, $3)
		ON CONFLICT (account_id, newsletter) DO UPDATE SET how = excluded.how, at = now()`,
		accountID, key, how)
	if err != nil {
		return fmt.Errorf("mark unsubscribed: %w", err)
	}
	return nil
}
