package calendar

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"slices"
	"testing"

	"github.com/vedranw/homemail/internal/caldav"
	"github.com/vedranw/homemail/internal/store"
)

// fakeServer is a calendar server with one calendar. versions are its
// objects with their ETags; log says what changed at each token.
type fakeServer struct {
	ctag     string
	versions map[string]string
	changes  func(token string) (caldav.Changes, error)
	broken   map[string]bool // Get fails for these
	asked    []string
}

func (f *fakeServer) Calendars(context.Context) ([]caldav.Calendar, error) {
	return []caldav.Calendar{{URL: "/cal/", Name: "Jane", CTag: f.ctag}}, nil
}

func (f *fakeServer) Changes(_ context.Context, _, token string) (caldav.Changes, error) {
	f.asked = append(f.asked, "changes since "+token)
	if f.changes != nil {
		return f.changes(token)
	}
	ch := caldav.Changes{Full: true, Token: f.ctag}
	for _, href := range slices.Sorted(maps.Keys(f.versions)) {
		ch.Changed = append(ch.Changed, caldav.Ref{Href: href, ETag: f.versions[href]})
	}
	return ch, nil
}

func (f *fakeServer) Get(_ context.Context, _ string, hrefs []string) (found []caldav.Object, gone []string, err error) {
	f.asked = append(f.asked, fmt.Sprintf("get %d", len(hrefs)))
	for _, href := range hrefs {
		etag, ok := f.versions[href]
		switch {
		case f.broken[href]:
			err = errors.New("broken")
		case !ok:
			gone = append(gone, href)
		default:
			found = append(found, caldav.Object{Href: href, ETag: etag, Data: ics(vevent("DTSTART:20261203T170000Z"))})
		}
	}
	return found, gone, err
}

type fakeDB struct {
	cal    store.Calendar
	events map[string]store.EventData
}

func (f *fakeDB) SaveCalendars(_ context.Context, _ int64, list []store.CalendarInfo) ([]store.Calendar, error) {
	f.cal.ID, f.cal.CalendarInfo = 1, list[0]
	return []store.Calendar{f.cal}, nil
}

func (f *fakeDB) CalendarSynced(_ context.Context, _ store.Calendar, ctag, token string) error {
	f.cal.CTag, f.cal.SyncToken = ctag, token
	return nil
}

func (f *fakeDB) EventETags(context.Context, int64) (map[string]string, error) {
	etags := map[string]string{}
	for href, e := range f.events {
		etags[href] = e.ETag
	}
	return etags, nil
}

func (f *fakeDB) SaveEvents(_ context.Context, _ int64, events []store.EventData) error {
	for _, e := range events {
		f.events[e.Href] = e
	}
	return nil
}

func (f *fakeDB) DeleteEvents(_ context.Context, _ int64, hrefs []string) (int, error) {
	n := len(f.events)
	for _, h := range hrefs {
		delete(f.events, h)
	}
	return n - len(f.events), nil
}

func TestSync(t *testing.T) {
	srv := &fakeServer{ctag: "c1", versions: map[string]string{}}
	for i := range 120 {
		srv.versions[fmt.Sprintf("/cal/%03d.ics", i)] = "v1"
	}
	db := &fakeDB{events: map[string]store.EventData{}}
	sync := func(want Result, wantAsked ...string) {
		t.Helper()
		srv.asked = nil
		got, err := Sync(t.Context(), srv, db, 7, slog.New(slog.DiscardHandler))
		if err != nil || got != want || !slices.Equal(srv.asked, wantAsked) {
			t.Errorf("Sync() = %+v, %v after %q\nwant %+v after %q", got, err, srv.asked, want, wantAsked)
		}
	}

	// The first time everything, in batches. Then nothing, without a
	// question about the events.
	sync(Result{Calendars: 1, Saved: 120}, "changes since ", "get 50", "get 50", "get 20")
	sync(Result{Calendars: 1})
	if e := db.events["/cal/000.ics"]; e.ETag != "v1" || e.Start.IsZero() || !e.Start.Equal(e.End) {
		t.Errorf("stored %+v", e)
	}

	// One changed, one gone, one gone between the list and the download.
	srv.ctag = "c2"
	srv.versions["/cal/001.ics"] = "v2"
	delete(srv.versions, "/cal/002.ics")
	delete(srv.versions, "/cal/003.ics")
	srv.changes = func(string) (caldav.Changes, error) {
		return caldav.Changes{Token: "c2", Gone: []string{"/cal/002.ics"},
			Changed: []caldav.Ref{{Href: "/cal/000.ics", ETag: "v1"}, {Href: "/cal/001.ics", ETag: "v2"}, {Href: "/cal/003.ics", ETag: "v2"}}}, nil
	}
	sync(Result{Calendars: 1, Saved: 1, Removed: 2}, "changes since c1", "get 2")
	if len(db.events) != 118 || db.events["/cal/001.ics"].ETag != "v2" {
		t.Errorf("%d events stored, 001 is %q", len(db.events), db.events["/cal/001.ics"].ETag)
	}

	// The whole list again, as after a token the server forgot: what is
	// not in it goes, and what is stored is not downloaded.
	srv.ctag, srv.changes = "c3", nil
	delete(srv.versions, "/cal/004.ics")
	sync(Result{Calendars: 1, Removed: 1}, "changes since c2")
}

// After a failure nothing is forgotten: what came is stored, and the next
// sync asks for the same changes again.
func TestSyncFailures(t *testing.T) {
	srv := &fakeServer{ctag: "c2", versions: map[string]string{"/cal/a.ics": "v1", "/cal/b.ics": "v1"}, broken: map[string]bool{"/cal/b.ics": true}}
	db := &fakeDB{cal: store.Calendar{CTag: "c1", SyncToken: "c1"}, events: map[string]store.EventData{"/cal/b.ics": {Href: "/cal/b.ics", ETag: "v0"}}}

	res, err := Sync(t.Context(), srv, db, 7, slog.New(slog.DiscardHandler))
	if err == nil || res.Saved != 1 || db.cal.SyncToken != "c1" || len(db.events) != 2 {
		t.Errorf("Sync() = %+v, %v; token %q, %d events; want an error, the old token, both events", res, err, db.cal.SyncToken, len(db.events))
	}

	srv.broken = nil
	res, err = Sync(t.Context(), srv, db, 7, slog.New(slog.DiscardHandler))
	if err != nil || res.Saved != 1 || db.cal.SyncToken != "c2" || db.events["/cal/b.ics"].ETag != "v1" {
		t.Errorf("Sync() = %+v, %v; token %q", res, err, db.cal.SyncToken)
	}
}
