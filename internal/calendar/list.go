package calendar

import (
	"cmp"
	"slices"
	"time"

	"github.com/vedranw/homemail/internal/store"
)

// Occurrence is one time an event takes place.
type Occurrence struct {
	EventID    int64 // the stored event; every repeat has the same
	CalendarID int64

	Title       string
	Description string // as the server has it: text, or on Google some HTML
	Location    string
	Tentative   bool

	// In the reader's time zone. An all-day event goes from midnight to
	// midnight, End being the day after the last.
	Start, End time.Time
	AllDay     bool
	Repeats    bool // one of several
	Guests     bool // others are invited, or the user is by somebody else
	// Organizer is who invites, if anyone; People are the guests, the
	// organizer among them too if the server writes it so (Google does).
	Organizer *Person
	People    []Person

	ID     string  // which of several this is (Target); "" for the only one
	Repeat *Repeat // how the event repeats; nil if it does not

	Version string // of the stored event: changes with every change of it
}

// List returns what takes place between from and to, at least partly, in
// the order it begins, all-day events first. reader is the time zone of who
// asks: it says when their days begin. skipped counts the events that could
// not be read.
func List(events []store.CalendarEvent, from, to time.Time, reader *time.Location) (list []Occurrence, skipped int) {
	for _, e := range events {
		found, err := occurrencesOf(e.ICS, from, to, reader)
		if err != nil {
			skipped++
			continue
		}
		for _, o := range found {
			o.EventID, o.CalendarID, o.Version = e.ID, e.CalendarID, e.ETag
			list = append(list, o)
		}
	}
	slices.SortStableFunc(list, func(a, b Occurrence) int {
		if a.AllDay != b.AllDay && a.Start.Format(dateLayout) == b.Start.Format(dateLayout) {
			if a.AllDay {
				return -1
			}
			return 1
		}
		return cmp.Or(a.Start.Compare(b.Start), a.End.Compare(b.End), cmp.Compare(a.Title, b.Title))
	})
	return list, skipped
}

func occurrencesOf(ics []byte, from, to time.Time, reader *time.Location) (list []Occurrence, err error) {
	defer guard(&err)
	obj, err := parse(ics)
	if err != nil {
		return nil, err
	}
	return obj.occurrences(from, to, reader), nil
}
