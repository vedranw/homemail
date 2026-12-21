package calendar

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"slices"
	"time"

	"github.com/vedranw/homemail/internal/caldav"
	"github.com/vedranw/homemail/internal/store"
)

// batch is how many events are downloaded at once, and then stored.
const batch = 50

// Source is the calendar server. Tests replace it with a fake.
type Source interface {
	Calendars(ctx context.Context) ([]caldav.Calendar, error)
	Changes(ctx context.Context, calendarURL, token string) (caldav.Changes, error)
	Get(ctx context.Context, calendarURL string, hrefs []string) ([]caldav.Object, []string, error)
}

// Store is the part of the database the sync needs.
type Store interface {
	SaveCalendars(ctx context.Context, accountID int64, list []store.CalendarInfo) ([]store.Calendar, error)
	CalendarSynced(ctx context.Context, was store.Calendar, ctag, token string) error
	EventETags(ctx context.Context, calendarID int64) (map[string]string, error)
	SaveEvents(ctx context.Context, calendarID int64, events []store.EventData) error
	DeleteEvents(ctx context.Context, calendarID int64, hrefs []string) (int, error)
}

var (
	_ Source = (*caldav.Client)(nil)
	_ Store  = (*store.Store)(nil)
)

// Result counts what a sync did.
type Result struct {
	Calendars int
	Saved     int // events new or changed
	Removed   int
}

// Sync brings the local copy of the account's calendars in line with the
// server. When nothing changed there, that is one question or two. A
// calendar that fails is reported in err, and the others are still synced.
func Sync(ctx context.Context, src Source, db Store, accountID int64, log *slog.Logger) (Result, error) {
	var res Result
	remote, err := src.Calendars(ctx)
	if err != nil {
		return res, err
	}
	infos := make([]store.CalendarInfo, len(remote))
	ctags := make(map[string]string, len(remote))
	for i, c := range remote {
		infos[i] = store.CalendarInfo{URL: c.URL, Name: c.Name, Color: c.Color, ReadOnly: c.ReadOnly}
		ctags[c.URL] = c.CTag
	}
	stored, err := db.SaveCalendars(ctx, accountID, infos)
	if err != nil {
		return res, err
	}

	var errs []error
	for _, c := range stored {
		res.Calendars++
		// The ctag was read before anything else, so a change made from now
		// on gives the calendar another one, and the next sync sees it.
		ctag := ctags[c.URL]
		if ctag != "" && ctag == c.CTag {
			continue
		}
		saved, removed, err := syncOne(ctx, src, db, c, ctag, log)
		res.Saved += saved
		res.Removed += removed
		if err != nil {
			errs = append(errs, fmt.Errorf("calendar %d: %w", c.ID, err))
			if ctx.Err() != nil {
				break
			}
		}
	}
	return res, errors.Join(errs...)
}

// syncOne syncs one calendar. How far it got is remembered only at the very
// end: after a failure the next sync asks for the same changes again, and
// skips the events stored already by their ETag.
func syncOne(ctx context.Context, src Source, db Store, c store.Calendar, ctag string, log *slog.Logger) (saved, removed int, err error) {
	ch, err := src.Changes(ctx, c.URL, c.SyncToken)
	if err != nil {
		return 0, 0, err
	}
	gone := ch.Gone
	var wanted []string
	if len(ch.Changed) > 0 || len(gone) > 0 || ch.Full {
		have, err := db.EventETags(ctx, c.ID)
		if err != nil {
			return 0, 0, err
		}
		// The server may spell the address of an event made here in another
		// way (@ or %40). It is still the same event.
		spelled := make(map[string]string, len(have))
		for href := range have {
			spelled[unescaped(href)] = href
		}
		as := func(href string) string {
			if ours, ok := spelled[unescaped(href)]; ok {
				return ours
			}
			return href
		}
		for i, href := range gone {
			gone[i] = as(href)
		}
		for _, ref := range ch.Changed {
			ref.Href = as(ref.Href)
			etag, ok := have[ref.Href]
			if !ok || ref.ETag == "" || etag != ref.ETag {
				wanted = append(wanted, ref.Href)
			}
			delete(have, ref.Href)
		}
		if ch.Full {
			for href := range have { // stored here, and no longer there
				gone = append(gone, href)
			}
		}
	}

	var failed error
	for hrefs := range slices.Chunk(wanted, batch) {
		objects, missing, err := src.Get(ctx, c.URL, hrefs)
		if err != nil {
			if len(objects) == 0 {
				return saved, 0, err
			}
			failed = err // some of them; the others are stored
		}
		events := make([]store.EventData, 0, len(objects))
		for _, o := range objects {
			events = append(events, eventData(c.ID, o, log))
		}
		if err := db.SaveEvents(ctx, c.ID, events); err != nil {
			return saved, 0, err
		}
		saved += len(events)
		gone = append(gone, missing...) // deleted since the list was made
	}
	if len(gone) > 0 {
		if removed, err = db.DeleteEvents(ctx, c.ID, gone); err != nil {
			return saved, 0, err
		}
	}
	if failed != nil {
		return saved, removed, failed
	}
	return saved, removed, db.CalendarSynced(ctx, c, ctag, ch.Token)
}

// unescaped is the path of an href, however it is escaped.
func unescaped(href string) string {
	u, err := url.Parse(href)
	if err != nil {
		return href
	}
	return u.Path
}

func spanOf(ics []byte) (start, end time.Time, err error) {
	defer guard(&err)
	obj, err := parse(ics)
	if err != nil {
		return time.Time{}, time.Time{}, err
	}
	start, end = obj.span()
	return start, end, nil
}
