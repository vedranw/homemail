package store

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
)

// CalendarInfo is what the server says about a calendar of an account.
type CalendarInfo struct {
	URL      string
	Name     string
	Color    string // #rrggbb, or ""
	ReadOnly bool
}

// Calendar is a stored calendar, with how far its sync got.
type Calendar struct {
	ID        int64
	AccountID int64
	CalendarInfo
	CTag      string    // before the last complete sync; see migration 0021
	SyncToken string    // where that sync ended
	SyncedAt  time.Time // zero until the first complete sync
}

// EventData is a calendar object to store.
type EventData struct {
	Href string
	ETag string
	ICS  []byte
	// The first moment and the last one it takes. No Start: it could not be
	// read. No End: it repeats forever.
	Start, End time.Time
}

// CalendarEvent is a stored calendar object.
type CalendarEvent struct {
	ID         int64
	CalendarID int64
	Href       string
	ETag       string
	ICS        []byte
}

// nullTime is NULL for the zero time.
func nullTime(t time.Time) *time.Time {
	if t.IsZero() {
		return nil
	}
	return &t
}

const calendarColumns = `id, account_id, url, name, color, read_only, ctag, sync_token, synced_at`

func scanCalendar(row pgx.CollectableRow) (Calendar, error) {
	var (
		c      Calendar
		synced *time.Time
	)
	err := row.Scan(&c.ID, &c.AccountID, &c.URL, &c.Name, &c.Color, &c.ReadOnly, &c.CTag, &c.SyncToken, &synced)
	if synced != nil {
		c.SyncedAt = *synced
	}
	return c, err
}

// SaveCalendars makes the account's calendars the given ones: new ones are
// added, changed names and colours taken over, and those that are gone
// deleted with their events. It returns them as stored.
func (s *Store) SaveCalendars(ctx context.Context, accountID int64, list []CalendarInfo) ([]Calendar, error) {
	urls := make([]string, len(list))
	for i, c := range list {
		urls[i] = c.URL
	}
	// All or nothing: pgx.BeginFunc commits if the function returns nil and
	// rolls back otherwise.
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `DELETE FROM calendars WHERE account_id = $1 AND url <> ALL($2)`, accountID, urls); err != nil {
			return err
		}
		for _, c := range list {
			if _, err := tx.Exec(ctx, `
				INSERT INTO calendars (account_id, url, name, color, read_only) VALUES ($1, $2, $3, $4, $5)
				ON CONFLICT (account_id, url) DO UPDATE
				SET name = EXCLUDED.name, color = EXCLUDED.color, read_only = EXCLUDED.read_only`,
				accountID, c.URL, c.Name, c.Color, c.ReadOnly); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("save calendars: %w", err)
	}
	return s.ListCalendars(ctx, []int64{accountID})
}

// ListCalendars returns the calendars of the accounts: those that can be
// written to first, then by name.
func (s *Store) ListCalendars(ctx context.Context, accountIDs []int64) ([]Calendar, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT `+calendarColumns+` FROM calendars
		WHERE account_id = ANY($1)
		ORDER BY account_id, read_only, lower(name), id`, accountIDs)
	if err != nil {
		return nil, fmt.Errorf("list calendars: %w", err)
	}
	list, err := pgx.CollectRows(rows, scanCalendar)
	if err != nil {
		return nil, fmt.Errorf("list calendars: %w", err)
	}
	return list, nil
}

// CalendarSynced remembers that a sync of the calendar is complete. was is
// the calendar as the sync found it, ctag what the server said before it
// began, token where it ended.
//
// The server and the sync command may sync a calendar at the same moment.
// The one that ends second then finds was no longer true, and cannot know
// whose version of an event was stored last. It forgets how far the sync
// got, so that the next one compares every event.
func (s *Store) CalendarSynced(ctx context.Context, was Calendar, ctag, token string) error {
	tag, err := s.pool.Exec(ctx, `
		UPDATE calendars SET ctag = $4, sync_token = $5, synced_at = now()
		WHERE id = $1 AND ctag = $2 AND sync_token = $3`,
		was.ID, was.CTag, was.SyncToken, ctag, token)
	if err == nil && tag.RowsAffected() == 0 {
		_, err = s.pool.Exec(ctx, `UPDATE calendars SET ctag = '', sync_token = '' WHERE id = $1`, was.ID)
	}
	if err != nil {
		return fmt.Errorf("save calendar sync state: %w", err)
	}
	return nil
}

// EventETags returns the version stored of every object in the calendar, by
// its href.
func (s *Store) EventETags(ctx context.Context, calendarID int64) (map[string]string, error) {
	rows, err := s.pool.Query(ctx, `SELECT href, etag FROM calendar_events WHERE calendar_id = $1`, calendarID)
	if err != nil {
		return nil, fmt.Errorf("list stored events: %w", err)
	}
	etags := map[string]string{}
	var href, etag string
	if _, err := pgx.ForEachRow(rows, []any{&href, &etag}, func() error {
		etags[href] = etag
		return nil
	}); err != nil {
		return nil, fmt.Errorf("list stored events: %w", err)
	}
	return etags, nil
}

// SaveEvents stores calendar objects, in the place of older versions of
// them.
func (s *Store) SaveEvents(ctx context.Context, calendarID int64, events []EventData) error {
	// A batch sends all the statements at once, instead of waiting for the
	// answer to each; Postgres runs them as one transaction.
	batch := &pgx.Batch{}
	for _, e := range events {
		batch.Queue(`
			INSERT INTO calendar_events (calendar_id, href, etag, ics, starts_at, ends_at)
			VALUES ($1, $2, $3, $4, $5, $6)
			ON CONFLICT (calendar_id, href) DO UPDATE
			SET etag = EXCLUDED.etag, ics = EXCLUDED.ics, starts_at = EXCLUDED.starts_at, ends_at = EXCLUDED.ends_at`,
			calendarID, e.Href, e.ETag, e.ICS, nullTime(e.Start), nullTime(e.End))
	}
	if err := s.pool.SendBatch(ctx, batch).Close(); err != nil {
		return fmt.Errorf("save events: %w", err)
	}
	return nil
}

// DeleteEvents deletes the objects with these hrefs from the calendar, and
// returns how many there were.
func (s *Store) DeleteEvents(ctx context.Context, calendarID int64, hrefs []string) (int, error) {
	tag, err := s.pool.Exec(ctx, `DELETE FROM calendar_events WHERE calendar_id = $1 AND href = ANY($2)`, calendarID, hrefs)
	if err != nil {
		return 0, fmt.Errorf("delete events: %w", err)
	}
	return int(tag.RowsAffected()), nil
}

// EventsBetween returns the objects in the accounts' calendars that may have
// an occurrence between the two moments. Whether one does, its repeats
// decide (see calendar.List).
func (s *Store) EventsBetween(ctx context.Context, accountIDs []int64, from, to time.Time) ([]CalendarEvent, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT `+eventColumns+`
		FROM calendar_events e
		JOIN calendars c ON c.id = e.calendar_id
		WHERE c.account_id = ANY($1)
		  AND e.starts_at < $3 AND (e.ends_at IS NULL OR e.ends_at >= $2)
		ORDER BY e.id`, accountIDs, from, to)
	if err != nil {
		return nil, fmt.Errorf("list events: %w", err)
	}
	list, err := pgx.CollectRows(rows, scanEvent)
	if err != nil {
		return nil, fmt.Errorf("list events: %w", err)
	}
	return list, nil
}

// EventsWithUID returns the objects in the account's calendars whose text
// names this UID, those that can be changed first. It looks for the
// beginning of the line, which a long UID continues on the next; which of
// them have the UID, whoever asks decides (calendar.UIDOf).
func (s *Store) EventsWithUID(ctx context.Context, accountID int64, uid string) ([]CalendarEvent, error) {
	if uid == "" {
		return nil, nil
	}
	start := "UID:" + uid
	if len(start) > 60 { // a line breaks after 75 bytes at the earliest
		start = start[:60]
	}
	rows, err := s.pool.Query(ctx, `
		SELECT `+eventColumns+`
		FROM calendar_events e
		JOIN calendars c ON c.id = e.calendar_id
		WHERE c.account_id = $1 AND position($2::bytea in e.ics) > 0
		ORDER BY c.read_only, e.id
		LIMIT 20`, accountID, []byte(start))
	if err != nil {
		return nil, fmt.Errorf("find event by uid: %w", err)
	}
	list, err := pgx.CollectRows(rows, scanEvent)
	if err != nil {
		return nil, fmt.Errorf("find event by uid: %w", err)
	}
	return list, nil
}

const eventColumns = `e.id, e.calendar_id, e.href, e.etag, e.ics`

func scanEvent(row pgx.CollectableRow) (CalendarEvent, error) {
	var e CalendarEvent
	err := row.Scan(&e.ID, &e.CalendarID, &e.Href, &e.ETag, &e.ICS)
	return e, err
}

// GetEvent returns a calendar object with the calendar it is in, or
// ErrNotFound.
func (s *Store) GetEvent(ctx context.Context, id int64) (CalendarEvent, Calendar, error) {
	rows, err := s.pool.Query(ctx, `SELECT `+eventColumns+` FROM calendar_events e WHERE e.id = $1`, id)
	if err != nil {
		return CalendarEvent{}, Calendar{}, fmt.Errorf("get event: %w", err)
	}
	e, err := pgx.CollectExactlyOneRow(rows, scanEvent)
	if errors.Is(err, pgx.ErrNoRows) {
		return CalendarEvent{}, Calendar{}, fmt.Errorf("event %d: %w", id, ErrNotFound)
	}
	if err != nil {
		return CalendarEvent{}, Calendar{}, fmt.Errorf("get event: %w", err)
	}
	c, err := s.GetCalendar(ctx, e.CalendarID)
	return e, c, err
}

// GetCalendar returns the calendar, or ErrNotFound.
func (s *Store) GetCalendar(ctx context.Context, id int64) (Calendar, error) {
	rows, err := s.pool.Query(ctx, `SELECT `+calendarColumns+` FROM calendars WHERE id = $1`, id)
	if err != nil {
		return Calendar{}, fmt.Errorf("get calendar: %w", err)
	}
	c, err := pgx.CollectExactlyOneRow(rows, scanCalendar)
	if errors.Is(err, pgx.ErrNoRows) {
		return Calendar{}, fmt.Errorf("calendar %d: %w", id, ErrNotFound)
	}
	if err != nil {
		return Calendar{}, fmt.Errorf("get calendar: %w", err)
	}
	return c, nil
}
