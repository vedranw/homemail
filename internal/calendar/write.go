package calendar

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"github.com/vedranw/homemail/internal/caldav"
	"github.com/vedranw/homemail/internal/store"
)

// Server is what writing events needs of the calendar server. Tests replace
// it with a fake.
type Server interface {
	Get(ctx context.Context, calendarURL string, hrefs []string) ([]caldav.Object, []string, error)
	Create(ctx context.Context, calendarURL, name string, data []byte) (href string, err error)
	Update(ctx context.Context, calendarURL string, old caldav.Ref, data []byte) error
	Delete(ctx context.Context, calendarURL string, old caldav.Ref) error
}

var _ Server = (*caldav.Client)(nil)

// Copy is the part of the database the Writer needs.
type Copy interface {
	SaveEvents(ctx context.Context, calendarID int64, events []store.EventData) error
	DeleteEvents(ctx context.Context, calendarID int64, hrefs []string) (int, error)
}

// Writer changes the events of one account's calendars: first on the
// server, whose word counts, and then in the local copy.
//
// When the server has another version of an event than the copy, nothing is
// changed there. The copy then gets that version, and the error is
// caldav.ErrChanged, or caldav.ErrGone if the event is no more.
//
// Once the server has made a change, there is no error any more: what goes
// wrong with the copy is logged, and the next sync puts it right.
type Writer struct {
	Server Server
	Copy   Copy
	Log    *slog.Logger
	// Changed is called after every change on the server, one that may have
	// happened, and when the copy turned out to be old. It starts a sync,
	// which puts right what the Writer could not.
	Changed func()
}

// Create puts a new event into the calendar.
func (w *Writer) Create(ctx context.Context, c store.Calendar, ch Change) error {
	uid, ics := NewEvent(ch, time.Now())
	href, err := w.Server.Create(ctx, c.URL, uid+".ics", ics)
	if err != nil {
		if !answered(err) {
			w.Changed()
		}
		return err
	}
	defer w.Changed()
	// If this fails, the sync brings the event, from wherever the server
	// has put it.
	if err := w.refresh(ctx, c, href); err != nil {
		w.Log.Warn("a new event is on the calendar server, but not here yet", "calendar", c.ID, "err", err)
	}
	return nil
}

// Change changes the event. Its errors include those of Edit.
func (w *Writer) Change(ctx context.Context, c store.Calendar, e store.CalendarEvent, ch Change) error {
	ics, err := Edit(e.ICS, ch, time.Now())
	if err != nil {
		return err
	}
	if err := w.Server.Update(ctx, c.URL, caldav.Ref{Href: e.Href, ETag: e.ETag}, ics); err != nil {
		return w.outdated(ctx, c, e, err)
	}
	defer w.Changed()
	if err := w.refresh(ctx, c, e.Href); err != nil {
		w.Log.Warn("a changed event is on the calendar server, but not here yet", "calendar", c.ID, "err", err)
		// What was sent is close to what the server has. Without an ETag
		// the sync downloads it.
		if err := w.save(ctx, c, caldav.Object{Href: e.Href, Data: ics}); err != nil {
			w.Log.Error("save a changed event", "calendar", c.ID, "err", err)
		}
	}
	return nil
}

// Delete deletes the event. Its errors include those of Edit.
func (w *Writer) Delete(ctx context.Context, c store.Calendar, e store.CalendarEvent) error {
	if err := Editable(e.ICS); err != nil {
		return err
	}
	if err := w.Server.Delete(ctx, c.URL, caldav.Ref{Href: e.Href, ETag: e.ETag}); err != nil {
		return w.outdated(ctx, c, e, err)
	}
	defer w.Changed()
	if _, err := w.Copy.DeleteEvents(ctx, c.ID, []string{e.Href}); err != nil {
		w.Log.Error("delete the copy of an event", "calendar", c.ID, "err", err)
	}
	return nil
}

// outdated brings the copy of an event up to date if err says that it is
// not. It returns err.
func (w *Writer) outdated(ctx context.Context, c store.Calendar, e store.CalendarEvent, err error) error {
	if !errors.Is(err, caldav.ErrChanged) && !errors.Is(err, caldav.ErrGone) {
		if !answered(err) {
			w.Changed()
		}
		return err
	}
	defer w.Changed()
	switch problem := w.refresh(ctx, c, e.Href); {
	case errors.Is(problem, caldav.ErrGone):
		return caldav.ErrGone // changed first, and then deleted
	case problem != nil:
		w.Log.Warn("an event changed on the calendar server, but not here yet", "calendar", c.ID, "err", problem)
	}
	return err
}

// answered says whether the server said no. Otherwise the connection broke,
// maybe after the server had made the change.
func answered(err error) bool {
	var status *caldav.StatusError
	return errors.As(err, &status) || errors.Is(err, caldav.ErrRefused)
}

// refresh downloads the event again. One that is gone is deleted here too,
// and the error is caldav.ErrGone.
func (w *Writer) refresh(ctx context.Context, c store.Calendar, href string) error {
	found, _, err := w.Server.Get(ctx, c.URL, []string{href})
	if len(found) > 0 {
		return w.save(ctx, c, found[0])
	}
	if err != nil {
		return err
	}
	if _, err := w.Copy.DeleteEvents(ctx, c.ID, []string{href}); err != nil {
		return err
	}
	return caldav.ErrGone
}

func (w *Writer) save(ctx context.Context, c store.Calendar, o caldav.Object) error {
	return w.Copy.SaveEvents(ctx, c.ID, []store.EventData{eventData(c.ID, o, w.Log)})
}

// eventData is an object as it is stored.
func eventData(calendarID int64, o caldav.Object, log *slog.Logger) store.EventData {
	e := store.EventData{Href: o.Href, ETag: o.ETag, ICS: o.Data}
	var err error
	if e.Start, e.End, err = spanOf(o.Data); err != nil {
		// Kept all the same, or every sync would download it again.
		log.Warn("an event cannot be read; it is not shown", "calendar", calendarID, "err", err)
	}
	return e
}
