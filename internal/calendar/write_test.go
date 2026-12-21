package calendar

import (
	"context"
	"errors"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/vedranw/homemail/internal/caldav"
	"github.com/vedranw/homemail/internal/store"
)

// written is a fakeServer that can be written to: it keeps what it was sent
// in objects and gives it the ETag "new".
type written struct {
	fakeServer
	objects map[string][]byte
	err     error  // of every write
	at      string // where Create puts an event, instead of where it was asked to
	// updateErr is the error of Update, after which nobody knows.
	updateErr error
	getErr    error
}

func (f *written) Get(_ context.Context, _ string, hrefs []string) (found []caldav.Object, gone []string, err error) {
	if f.getErr != nil {
		return nil, nil, f.getErr
	}
	for _, href := range hrefs {
		if data, ok := f.objects[href]; ok {
			found = append(found, caldav.Object{Href: href, ETag: f.versions[href], Data: data})
		} else {
			gone = append(gone, href)
		}
	}
	return found, gone, nil
}

func (f *written) Create(_ context.Context, calendarURL, name string, data []byte) (string, error) {
	if f.err != nil {
		return "", f.err
	}
	href := calendarURL + name
	if f.at != "" {
		f.objects[f.at] = data
		return href, nil
	}
	f.objects[href], f.versions[href] = data, "new"
	return href, nil
}

func (f *written) check(old caldav.Ref) error {
	switch {
	case f.err != nil:
		return f.err
	case f.objects[old.Href] == nil:
		return caldav.ErrGone
	case old.ETag != "" && f.versions[old.Href] != old.ETag:
		return caldav.ErrChanged
	}
	return nil
}

func (f *written) Update(_ context.Context, _ string, old caldav.Ref, data []byte) error {
	if err := f.check(old); err != nil {
		return err
	}
	if f.updateErr != nil {
		return f.updateErr
	}
	f.objects[old.Href], f.versions[old.Href] = data, "new"
	return nil
}

func (f *written) Delete(_ context.Context, _ string, old caldav.Ref) error {
	if err := f.check(old); err != nil {
		return err
	}
	delete(f.objects, old.Href)
	return nil
}

func TestWriter(t *testing.T) {
	const href = "/cal/1.ics"
	home := store.Calendar{ID: 1, CalendarInfo: store.CalendarInfo{URL: "/cal/"}}
	dentist := ics(vevent("DTSTART:20261222T080000Z", "SUMMARY:Dentist"))
	// The server and the copy both have the dentist, version "v1".
	setUp := func() (*written, *fakeDB, *Writer, *int, store.CalendarEvent) {
		srv := &written{fakeServer: fakeServer{versions: map[string]string{href: "v1"}}, objects: map[string][]byte{href: dentist}}
		db := &fakeDB{events: map[string]store.EventData{href: {Href: href, ETag: "v1", ICS: dentist}}}
		changed := 0
		w := &Writer{Server: srv, Copy: db, Log: slog.New(slog.DiscardHandler), Changed: func() { changed++ }}
		return srv, db, w, &changed, store.CalendarEvent{ID: 5, CalendarID: 1, Href: href, ETag: "v1", ICS: dentist}
	}
	moved := Change{Title: ptr("Moved")}
	lunch := Change{Title: ptr("Lunch"), Time: &Time{Start: editedAt, End: editedAt.Add(time.Hour), Zone: time.UTC}}
	has := func(db *fakeDB, href, text string) bool { return strings.Contains(string(db.events[href].ICS), text) }

	t.Run("create", func(t *testing.T) {
		_, db, w, changed, _ := setUp()
		if err := w.Create(t.Context(), home, lunch); err != nil {
			t.Fatal(err)
		}
		for h, e := range db.events {
			if h != href && (!strings.HasPrefix(h, "/cal/") || !strings.HasSuffix(h, ".ics") || e.ETag != "new" || !e.Start.Equal(editedAt) || !has(db, h, "UID:"+h[5:len(h)-4])) {
				t.Errorf("stored %+v at %s", e, h)
			}
		}
		if len(db.events) != 2 || *changed != 1 {
			t.Errorf("%d events, told %d times; want 2, once", len(db.events), *changed)
		}
	})
	t.Run("create, and the server puts it elsewhere", func(t *testing.T) {
		srv, db, w, changed, _ := setUp()
		srv.at = "/cal/other.ics"
		if err := w.Create(t.Context(), home, lunch); err != nil || len(db.events) != 1 || *changed != 1 {
			t.Errorf("%v, %d events, told %d times; want it left to the sync", err, len(db.events), *changed)
		}
	})
	t.Run("change", func(t *testing.T) {
		srv, db, w, changed, e := setUp()
		if err := w.Change(t.Context(), home, e, Target{}, moved); err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(srv.objects[href]), "SUMMARY:Moved") || !has(db, href, "SUMMARY:Moved") || db.events[href].ETag != "new" || *changed != 1 {
			t.Errorf("server\n%s\ncopy %+v, told %d times", srv.objects[href], db.events[href], *changed)
		}
	})
	t.Run("change, and then the server is gone", func(t *testing.T) {
		srv, db, w, changed, e := setUp()
		srv.getErr = errors.New("connection lost")
		if err := w.Change(t.Context(), home, e, Target{}, moved); err != nil || !has(db, href, "SUMMARY:Moved") || db.events[href].ETag != "" || *changed != 1 {
			t.Errorf("%v, copy %+v; want what was sent, without a version", err, db.events[href])
		}
	})
	t.Run("changed elsewhere", func(t *testing.T) {
		srv, db, w, changed, e := setUp()
		srv.objects[href], srv.versions[href] = ics(vevent("DTSTART:20261223T080000Z", "SUMMARY:On the phone")), "v2"
		if err := w.Change(t.Context(), home, e, Target{}, moved); !errors.Is(err, caldav.ErrChanged) {
			t.Errorf("change: %v, want ErrChanged", err)
		}
		if err := w.Delete(t.Context(), home, e, Target{}); !errors.Is(err, caldav.ErrChanged) {
			t.Errorf("delete: %v, want ErrChanged", err)
		}
		if strings.Contains(string(srv.objects[href]), "Moved") || !has(db, href, "On the phone") || db.events[href].ETag != "v2" || *changed != 2 {
			t.Errorf("copy %+v, told %d times; want the server's version", db.events[href], *changed)
		}
	})
	t.Run("deleted elsewhere", func(t *testing.T) {
		srv, db, w, _, e := setUp()
		delete(srv.objects, href)
		if err := w.Change(t.Context(), home, e, Target{}, moved); !errors.Is(err, caldav.ErrGone) || len(db.events) != 0 {
			t.Errorf("%v, %d events; want ErrGone and none", err, len(db.events))
		}
	})
	t.Run("delete", func(t *testing.T) {
		srv, db, w, changed, e := setUp()
		if err := w.Delete(t.Context(), home, e, Target{}); err != nil || len(srv.objects) != 0 || len(db.events) != 0 || *changed != 1 {
			t.Errorf("%v, %d on the server, %d here, told %d times", err, len(srv.objects), len(db.events), *changed)
		}
	})
	t.Run("refused", func(t *testing.T) {
		srv, db, w, changed, e := setUp()
		srv.err = &caldav.StatusError{Method: "PUT", Code: 403}
		for name, err := range map[string]error{"create": w.Create(t.Context(), home, lunch), "change": w.Change(t.Context(), home, e, Target{}, moved), "delete": w.Delete(t.Context(), home, e, Target{})} {
			if !errors.Is(err, srv.err) {
				t.Errorf("%s: %v, want the server's answer", name, err)
			}
		}
		if !has(db, href, "Dentist") || len(db.events) != 1 || *changed != 0 {
			t.Errorf("copy %+v, told %d times; want no change", db.events, *changed)
		}
		// Without an answer nobody knows: a sync will tell.
		srv.err = context.DeadlineExceeded
		if err := w.Create(t.Context(), home, lunch); err == nil || *changed != 1 {
			t.Errorf("no answer: %v, told %d times; want once", err, *changed)
		}
	})
	weekly := ics(vevent("DTSTART:20261222T080000Z", "SUMMARY:Run", "RRULE:FREQ=WEEKLY"))
	setUpWeekly := func() (*written, *fakeDB, *Writer, store.CalendarEvent) {
		srv, db, w, _, e := setUp()
		e.ICS, srv.objects[href], db.events[href] = weekly, weekly, store.EventData{Href: href, ETag: "v1", ICS: weekly}
		return srv, db, w, e
	}
	second := Target{Occurrence: "20261229T080000", Scope: Following}
	t.Run("the following ones", func(t *testing.T) {
		srv, db, w, e := setUpWeekly()
		if err := w.Change(t.Context(), home, e, second, moved); err != nil {
			t.Fatal(err)
		}
		if len(srv.objects) != 2 || len(db.events) != 2 || !has(db, href, "SUMMARY:Run") || !has(db, href, "UNTIL=20261228T235959Z") {
			t.Errorf("%d on the server, %d here, the first %+v", len(srv.objects), len(db.events), db.events[href])
		}
		for h := range db.events {
			if h != href && (!has(db, h, "SUMMARY:Moved") || !has(db, h, "DTSTART:20261229T080000Z")) {
				t.Errorf("split off: %s", db.events[h].ICS)
			}
		}
	})
	t.Run("the following ones, but the event was changed elsewhere", func(t *testing.T) {
		srv, db, w, e := setUpWeekly()
		srv.versions[href] = "v2"
		if err := w.Change(t.Context(), home, e, second, moved); !errors.Is(err, caldav.ErrChanged) || len(srv.objects) != 1 || len(db.events) != 1 {
			t.Errorf("%v, %d on the server, %d here; want ErrChanged and nothing split off", err, len(srv.objects), len(db.events))
		}
	})
	t.Run("the following ones, and no answer in the middle", func(t *testing.T) {
		srv, _, w, e := setUpWeekly()
		srv.updateErr = context.DeadlineExceeded
		// The server may have made the change: better twice than not at all.
		if err := w.Change(t.Context(), home, e, second, moved); !errors.Is(err, context.DeadlineExceeded) || len(srv.objects) != 2 {
			t.Errorf("%v, %d on the server; want both", err, len(srv.objects))
		}
	})
	t.Run("delete some of them", func(t *testing.T) {
		srv, db, w, e := setUpWeekly()
		if err := w.Delete(t.Context(), home, e, Target{Occurrence: second.Occurrence, Scope: This}); err != nil || !has(db, href, "EXDATE:20261229T080000Z") {
			t.Errorf("one: %v\n%s", err, db.events[href].ICS)
		}
		e.ICS, e.ETag = db.events[href].ICS, db.events[href].ETag
		if err := w.Delete(t.Context(), home, e, second); !errors.Is(err, ErrOccurrence) {
			t.Errorf("one that is gone: %v, want ErrOccurrence", err)
		}
		if err := w.Delete(t.Context(), home, e, Target{Occurrence: "20261222T080000", Scope: Following}); err != nil || len(srv.objects) != 0 || len(db.events) != 0 {
			t.Errorf("from the first on: %v, %d on the server, %d here; want none", err, len(srv.objects), len(db.events))
		}
	})
	t.Run("with guests", func(t *testing.T) {
		srv, _, w, _, e := setUp()
		e.ICS = ics(vevent("DTSTART:20261222T080000Z", "ATTENDEE:mailto:bob@example.com"))
		if err := w.Delete(t.Context(), home, e, Target{}); !errors.Is(err, ErrGuests) || len(srv.objects) != 1 {
			t.Errorf("delete: %v, want ErrGuests", err)
		}
		if err := w.Change(t.Context(), home, e, Target{}, moved); !errors.Is(err, ErrGuests) || srv.versions[href] != "v1" {
			t.Errorf("change: %v, want ErrGuests", err)
		}
	})
}

// The server lists an event made here under another spelling of its
// address: it is still one event, and when it goes away there, so it does
// here.
func TestSyncKnowsOtherSpellings(t *testing.T) {
	const ours, theirs = "/cal/jane@example.com/1.ics", "/cal/jane%40example.com/1.ics"
	db := &fakeDB{events: map[string]store.EventData{ours: {Href: ours, ETag: "v1"}}}
	srv := &fakeServer{ctag: "c1", versions: map[string]string{ours: "v2"}}
	srv.changes = func(string) (caldav.Changes, error) {
		return caldav.Changes{Changed: []caldav.Ref{{Href: theirs, ETag: "v2"}}, Token: "t1"}, nil
	}
	if _, err := Sync(t.Context(), srv, db, 1, slog.New(slog.DiscardHandler)); err != nil || len(db.events) != 1 || db.events[ours].ETag != "v2" {
		t.Errorf("%v, stored %v; want one event, version 2", err, db.events)
	}
	srv.ctag = "c2"
	srv.changes = func(string) (caldav.Changes, error) { return caldav.Changes{Gone: []string{theirs}, Token: "t2"}, nil }
	if res, err := Sync(t.Context(), srv, db, 1, slog.New(slog.DiscardHandler)); err != nil || len(db.events) != 0 || res.Removed != 1 {
		t.Errorf("%v, stored %v; want none", err, db.events)
	}
}
