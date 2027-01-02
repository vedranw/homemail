// Package calendar reads the events of calendars: what they say, when they
// take place, repeats included. It copies them from the server into the
// database (Sync), and makes, changes and deletes them there (Writer).
//
// Events come in the iCalendar format (RFC 5545). Anyone may have written
// them, since an invitation puts an event into a stranger's calendar, so
// nothing here trusts them: a broken one is skipped, and an absurd repeat
// rule costs a bounded amount of work.
package calendar

import (
	"bytes"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	ical "github.com/emersion/go-ical"
	"github.com/teambition/rrule-go"
)

const (
	dateLayout     = "20060102"
	dateTimeLayout = "20060102T150405"

	// maxSteps bounds the repeats walked through to find those of a month:
	// a daily event since 1970 takes 20,000, an hourly one since 2000
	// 230,000.
	maxSteps = 400_000
	// maxOccurrences bounds how often one event is listed at once.
	maxOccurrences = 1000
)

// event is a VEVENT: an event, or one changed occurrence of a repeating one.
type event struct {
	uid         string
	sequence    int // its version (SEQUENCE)
	summary     string
	description string
	location    string
	status      string // TENTATIVE, CONFIRMED, CANCELLED or ""

	start  time.Time // wall time in zone
	zone   zone
	allDay bool
	length time.Duration // exact; whole days if allDay
	end    *when         // as it is written, if it is

	// Who invites (ORGANIZER) and who is invited (ATTENDEE): others, or the
	// user by somebody else. Organizer is nil without one.
	organizer *Person
	guests    []Person

	// The names of the zones of start and end, as they are written (TZID).
	startID, endID string

	repeat *rrule.ROption // the rule (RRULE), or nil
	rule   string         // as it is written
	extra  []when         // occurrences besides the rule's (RDATE)
	except []when         // occurrences that do not take place (EXDATE)
	// For a changed occurrence (RECURRENCE-ID): which one it replaces.
	replaces *when
}

// when is a time given in an event.
type when struct {
	wall time.Time
	zone zone
	date bool // a whole day, not a time
}

// object is what is at one address in a calendar: an event, with the
// occurrences of it that differ.
type object struct {
	main    *event // nil if only some occurrences were shared with the user
	changed []*event
	written []*event // all of them, in the order they are written
}

// guard turns a panic into an error. The libraries panic on a few kinds of
// nonsense, and in the background sync that would take the whole server
// down. Use it with defer.
func guard(err *error) {
	if p := recover(); p != nil {
		*err = fmt.Errorf("read event: %v", p)
	}
}

// parse reads a calendar object.
func parse(ics []byte) (object, error) {
	var obj object
	cal, err := ical.NewDecoder(bytes.NewReader(ics)).Decode()
	if err != nil {
		return object{}, fmt.Errorf("read event: %w", err)
	}
	zs := readZones(cal)
	for _, c := range cal.Children {
		if c.Name != ical.CompEvent {
			continue
		}
		e, err := readEvent(c.Props, zs)
		if err != nil {
			return object{}, err
		}
		obj.written = append(obj.written, e)
		switch {
		case e.replaces != nil:
			obj.changed = append(obj.changed, e)
		case obj.main == nil:
			obj.main = e
		}
	}
	if obj.main == nil && obj.changed == nil {
		return object{}, errors.New("read event: there is none")
	}
	return obj, nil
}

func readEvent(p ical.Props, zs zones) (*event, error) {
	e := &event{
		uid:         value(p, "UID"),
		summary:     text(p, "SUMMARY"),
		description: text(p, "DESCRIPTION"),
		location:    text(p, "LOCATION"),
		status:      strings.ToUpper(value(p, "STATUS")),
	}
	start := times(p, "DTSTART", zs)
	if len(start) == 0 {
		return nil, errors.New("read event: no beginning")
	}
	e.start, e.zone, e.allDay = start[0].wall, start[0].zone, start[0].date
	e.startID = zoneID(p.Get("DTSTART"))
	e.organizer, e.guests = readPeople(p)
	e.sequence, _ = strconv.Atoi(value(p, "SEQUENCE"))

	if end := times(p, "DTEND", zs); len(end) > 0 {
		e.end, e.endID = &end[0], zoneID(p.Get("DTEND"))
		if e.allDay {
			e.length = end[0].wall.Sub(e.start)
		} else {
			e.length = end[0].zone.at(end[0].wall, time.UTC).Sub(e.zone.at(e.start, time.UTC))
		}
	} else if d := p.Get("DURATION"); d != nil {
		if length, err := d.Duration(); err == nil {
			e.length = length
		}
	}
	if e.allDay {
		// Whole days, and at least the one it is on.
		e.length = max(e.length.Truncate(24*time.Hour), 24*time.Hour)
	}
	e.length = max(e.length, 0)

	if id := times(p, "RECURRENCE-ID", zs); len(id) > 0 {
		e.replaces = &id[0]
		return e, nil
	}
	if s := value(p, "RRULE"); s != "" {
		e.rule = s
		e.repeat = parseRepeat(s, func(t time.Time) time.Time { return e.zone.wall(t, time.UTC) })
	}
	e.extra = times(p, "RDATE", zs)
	e.except = times(p, "EXDATE", zs)
	return e, nil
}

// value returns a property as it is written, or "".
func value(p ical.Props, name string) string {
	if v := p.Get(name); v != nil {
		return strings.TrimSpace(v.Value)
	}
	return ""
}

// zoneID returns the name of the zone a time is in, or "" for one in UTC,
// which a Z after it says, whatever zone is named besides.
func zoneID(v *ical.Prop) string {
	if strings.HasSuffix(strings.TrimSpace(v.Value), "Z") {
		return ""
	}
	return v.Params.Get("TZID")
}

// text returns a property that is text, where \n, \, and \; are escapes.
// The library's own function refuses a text with any other backslash in it,
// and those exist.
func text(p ical.Props, name string) string {
	v := p.Get(name)
	if v == nil {
		return ""
	}
	s := strings.NewReplacer(`\n`, "\n", `\N`, "\n", `\\`, `\`, `\,`, ",", `\;`, ";").Replace(v.Value)
	return strings.TrimSpace(strings.ToValidUTF8(s, "\uFFFD"))
}

// times reads the dates and times of a property, which may be there several
// times, each with a list. Those that cannot be read are left out.
func times(p ical.Props, name string, zs zones) []when {
	var list []when
	for _, v := range p.Values(name) {
		z := zs.named(v.Params.Get("TZID"))
		for _, s := range strings.Split(v.Value, ",") {
			s, _, _ = strings.Cut(strings.TrimSpace(s), "/") // of a period, the beginning
			if t, err := time.Parse(dateLayout, s); err == nil {
				list = append(list, when{wall: t, date: true})
			} else if t, err := time.Parse(dateTimeLayout+"Z", s); err == nil {
				list = append(list, when{wall: t, zone: zone{loc: time.UTC}})
			} else if t, err := time.Parse(dateTimeLayout, s); err == nil {
				list = append(list, when{wall: t, zone: z})
			}
		}
	}
	return list
}

// parseRepeat reads a repeat rule (RRULE). toWall turns a moment into the
// wall time the rule counts in, for its UNTIL. It returns nil for a rule
// that makes no sense, or repeats every minute or second, which no calendar
// means: the event is then shown once.
func parseRepeat(s string, toWall func(time.Time) time.Time) *rrule.ROption {
	opt, err := rrule.StrToROptionInLocation(s, time.UTC)
	if err != nil || opt.Freq == rrule.SECONDLY || opt.Freq == rrule.MINUTELY {
		return nil
	}
	if !opt.Until.IsZero() {
		for part := range strings.SplitSeq(strings.ToUpper(s), ";") {
			until, ok := strings.CutPrefix(strings.TrimSpace(part), "UNTIL=")
			if !ok {
				continue
			}
			if strings.HasSuffix(until, "Z") {
				opt.Until = toWall(opt.Until)
			} else if len(until) == len(dateLayout) {
				opt.Until = opt.Until.Add(24*time.Hour - time.Second) // that day included
			}
		}
	}
	return opt
}

// eachRepeat calls yield with the wall times the rule gives from start on,
// in order, until it returns false. It reports whether it came to an end
// that way or because the rule ended, and not because it gave up.
func eachRepeat(start time.Time, rule rrule.ROption, yield func(time.Time) bool) bool {
	rule.Dtstart = start
	r, err := rrule.NewRRule(rule)
	if err != nil {
		yield(start)
		return true
	}
	next := r.Iterator()
	for range maxSteps {
		t, ok := next()
		if !ok || !yield(t) {
			return true
		}
	}
	return false
}

// moment returns when an occurrence that begins at this wall time begins
// and ends.
func (e *event) moment(wall time.Time, reader *time.Location) (start, end time.Time) {
	if e.allDay {
		// From midnight to midnight where the reader is: days, not hours,
		// since one of them may have 23 or 25.
		z := zone{loc: reader}
		return z.at(wall, reader), z.at(wall.Add(e.length), reader)
	}
	start = e.zone.at(wall, reader)
	return start, start.Add(e.length)
}

// same says whether w names the occurrence of e that begins at wall.
func (e *event) same(w when, wall time.Time) bool {
	if e.allDay || w.date {
		return w.wall.Format(dateLayout) == wall.Format(dateLayout)
	}
	if e.zone.floating() || w.zone.floating() {
		return w.wall.Equal(wall)
	}
	return w.zone.at(w.wall, time.UTC).Equal(e.zone.at(wall, time.UTC))
}

// anywhere is how far apart the same wall time is in two places on Earth,
// at most, from UTC.
const anywhere = 14 * time.Hour

// span returns from when to when the object has occurrences. end is zero if
// it repeats forever. It holds for every reader: an all-day event, which
// begins at another moment in each time zone, gets some hours more.
func (o object) span() (start, end time.Time) {
	forever := false
	add := func(s, e time.Time) {
		if start.IsZero() || s.Before(start) {
			start = s
		}
		if e.After(end) {
			end = e
		}
	}
	addEvent := func(e *event, wall time.Time) {
		s, t := e.moment(wall, time.UTC)
		if e.allDay || e.zone.floating() {
			s, t = s.Add(-anywhere), t.Add(anywhere)
		}
		add(s, t)
	}
	if e := o.main; e != nil {
		addEvent(e, e.start)
		for _, w := range e.extra {
			addEvent(e, e.wallOf(w))
		}
		if r := e.repeat; r != nil {
			switch {
			case !r.Until.IsZero():
				addEvent(e, r.Until)
			case r.Count > 0:
				last := e.start
				if !eachRepeat(e.start, *r, func(t time.Time) bool { last = t; return true }) {
					forever = true
				}
				addEvent(e, last)
			default:
				forever = true
			}
		}
	}
	for _, e := range o.changed {
		addEvent(e, e.start)
	}
	if forever {
		end = time.Time{}
	}
	return start, end
}

// wallOf returns the time in the event's own zone.
func (e *event) wallOf(w when) time.Time {
	if w.date || w.zone.floating() || e.zone.floating() || e.allDay {
		return w.wall
	}
	return e.zone.wall(w.zone.at(w.wall, time.UTC), time.UTC)
}

// repeats says whether the object is of an event that takes place several
// times.
func (o object) repeats() bool {
	return o.main == nil || o.main.repeat != nil || len(o.main.extra) > 0 || len(o.changed) > 0
}

// regular says whether the occurrence that begins at wall takes place as the
// event says, and was neither left out nor changed.
func (o object) regular(wall time.Time) bool {
	e := o.main
	return !slices.ContainsFunc(e.except, func(w when) bool { return e.same(w, wall) }) &&
		!slices.ContainsFunc(o.changed, func(c *event) bool { return e.same(*c.replaces, wall) })
}

// occurrences returns the occurrences of the object that take place, at
// least partly, between from and to, for a reader in this time zone.
func (o object) occurrences(from, to time.Time, reader *time.Location) []Occurrence {
	var list []Occurrence
	repeats := o.repeats()
	guests := slices.ContainsFunc(o.written, func(e *event) bool { return len(e.guests) > 0 })
	var repeat *Repeat
	if o.main != nil {
		repeat = o.main.describeRepeat()
	}
	// wall is when it begins, and regular when it would if it had not been
	// changed.
	add := func(e *event, wall, regular time.Time) {
		start, end := e.moment(wall, reader)
		// Something without a length is there if it begins in time.
		if !start.Before(to) || end.Before(from) || (end.Equal(from) && start.Before(end)) {
			return
		}
		if len(list) >= maxOccurrences {
			return
		}
		occ := Occurrence{
			Title:       e.summary,
			Description: e.description,
			Location:    e.location,
			Tentative:   e.status == "TENTATIVE",
			Start:       start.In(reader),
			End:         end.In(reader),
			AllDay:      e.allDay,
			Repeats:     repeats,
			Guests:      guests,
			Organizer:   e.organizer,
			People:      e.guests,
		}
		if repeats && o.main != nil {
			occ.ID = o.main.id(regular)
			occ.Repeat = repeat
			if here, _ := o.main.moment(regular, reader); repeat != nil && !o.main.allDay && dateOf(here.In(reader)) != dateOf(regular) {
				// The days of the rule are other days for this reader.
				occ.Repeat = &Repeat{Freq: OtherRule}
			}
		}
		list = append(list, occ)
	}

	for _, e := range o.changed {
		if e.status != "CANCELLED" {
			regular := e.start
			if o.main != nil {
				regular = o.main.wallOf(*e.replaces)
			}
			add(e, e.start, regular)
		}
	}
	e := o.main
	if e == nil || e.status == "CANCELLED" {
		return list
	}
	seen := map[time.Time]bool{}
	one := func(wall time.Time) {
		if !seen[wall] {
			seen[wall] = true
			if o.regular(wall) {
				add(e, wall, wall)
			}
		}
	}
	if e.repeat == nil {
		one(e.start)
	} else {
		// Those long before and after are passed over by their wall time,
		// which is never further than a day from the moment.
		early, late := asWall(from.UTC()).Add(-e.length-24*time.Hour), asWall(to.UTC()).Add(24*time.Hour)
		eachRepeat(e.start, *e.repeat, func(wall time.Time) bool {
			if wall.After(late) || len(list) >= maxOccurrences {
				return false
			}
			if !wall.Before(early) {
				one(wall)
			}
			return true
		})
	}
	for _, w := range e.extra {
		one(e.wallOf(w))
	}
	return list
}
