package calendar

import (
	"errors"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/vedranw/homemail/internal/store"
)

var editedAt = time.Date(2026, 12, 21, 10, 0, 0, 0, time.UTC)

func ptr[T any](v T) *T { return &v }

// shown is the one occurrence of an event, as List gives it to a reader
// there.
func shown(t *testing.T, ics []byte, reader *time.Location) Occurrence {
	t.Helper()
	from := time.Date(2026, 1, 1, 0, 0, 0, 0, reader)
	list, skipped := List([]store.CalendarEvent{{ID: 1, ICS: ics}}, from, from.AddDate(2, 0, 0), reader)
	if len(list) != 1 || skipped != 0 {
		t.Fatalf("%d events, %d skipped, want one:\n%s", len(list), skipped, ics)
	}
	return list[0]
}

func newEvent(t *testing.T, ch Change) (uid string, ics []byte) {
	t.Helper()
	uid, ics, err := NewEvent(ch, editedAt)
	if err != nil {
		t.Fatal(err)
	}
	return uid, ics
}

// edited changes an event that does not repeat.
func edited(t *testing.T, ics []byte, ch Change) []byte {
	t.Helper()
	e, err := Edit(ics, Target{}, ch, editedAt)
	if err != nil || e.Rest != nil {
		t.Fatalf("%v, split: %v", err, e.Rest != nil)
	}
	return e.ICS
}

// without returns the lines of the object that none of the prefixes begin.
func without(ics []byte, prefixes ...string) []string {
	return slices.DeleteFunc(unfold(ics), func(line string) bool {
		return slices.ContainsFunc(prefixes, func(p string) bool { return strings.HasPrefix(line, p) })
	})
}

func TestNewEvent(t *testing.T) {
	zagreb := zoneOf(t, "Europe/Zagreb")
	start := time.Date(2026, 12, 22, 9, 30, 0, 0, zagreb)
	uid, data := newEvent(t, Change{
		Title:       ptr("Zubar, dr. Šimić; 2. kat"),
		Location:    ptr("Ilica 1\\2"),
		Description: ptr("Ponesi karticu.\r\nPitaj za račun.\n" + strings.Repeat("Čekaonica je desno. ", 20)),
		Time:        &Time{Start: start, End: start.Add(time.Hour), Zone: zagreb},
	})

	if !regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$`).MatchString(uid) {
		t.Errorf("uid %q is no UUID", uid)
	}
	for line := range strings.SplitAfterSeq(string(data), "\n") {
		if len(line) > maxLine+2 || line != "" && !strings.HasSuffix(line, "\r\n") {
			t.Errorf("line of %d bytes: %q", len(line), line)
		}
	}
	o := shown(t, data, zagreb)
	if o.Title != "Zubar, dr. Šimić; 2. kat" || o.Location != `Ilica 1\2` || !strings.HasPrefix(o.Description, "Ponesi karticu.\nPitaj za račun.\nČekaonica je desno. ") ||
		!o.Start.Equal(start) || !o.End.Equal(start.Add(time.Hour)) || o.AllDay {
		t.Errorf("reads back as %+v", o)
	}
	want := []string{
		"BEGIN:VTIMEZONE", "TZID:Europe/Zagreb", "BEGIN:STANDARD", "DTSTART:20261025T030000", "TZOFFSETFROM:+0200",
		"TZOFFSETTO:+0100", "TZNAME:CET", "END:STANDARD", "END:VTIMEZONE", "BEGIN:VEVENT",
	}
	if lines := unfold(data); !slices.Equal(lines[3:3+len(want)], want) {
		t.Errorf("zone described as %q, want %q", lines[3:3+len(want)], want)
	}
	if !slices.Contains(unfold(data), "UID:"+uid) || !slices.Contains(unfold(data), "DTSTART;TZID=Europe/Zagreb:20261222T093000") {
		t.Errorf("no UID or no beginning in Zagreb:\n%s", data)
	}
	if _, err := Edit(data, Target{}, Change{Title: ptr("x")}, editedAt); err != nil {
		t.Errorf("our own event: %v", err)
	}
}

func TestNewEventTimes(t *testing.T) {
	zagreb := zoneOf(t, "Europe/Zagreb")
	utcDay := func(y int, m time.Month, d int) time.Time { return time.Date(y, m, d, 0, 0, 0, 0, time.UTC) }
	summerEnds := time.Date(2026, 10, 25, 0, 30, 0, 0, time.UTC) // 2:30 in Zagreb, and 2:30 again an hour later
	for _, tt := range []struct {
		name string
		time Time
		want []string // of the lines
		not  string
	}{
		{"all day", Time{Start: utcDay(2026, 12, 24), End: utcDay(2026, 12, 27), AllDay: true, Zone: zagreb},
			[]string{"DTSTART;VALUE=DATE:20261224", "DTEND;VALUE=DATE:20261227"}, "VTIMEZONE"},
		{"no length", Time{Start: summerEnds.AddDate(0, 0, 5), End: summerEnds.AddDate(0, 0, 5), Zone: zagreb},
			[]string{"DTSTART;TZID=Europe/Zagreb:20261030T013000"}, "DTEND"},
		{"UTC", Time{Start: summerEnds, End: summerEnds.Add(time.Hour), Zone: time.UTC},
			[]string{"DTSTART:20261025T003000Z", "DTEND:20261025T013000Z"}, "TZID"},
		{"across the end of summer time", Time{Start: summerEnds.Add(-5 * time.Hour), End: summerEnds.Add(5 * time.Hour), Zone: zagreb},
			[]string{"DTSTART;TZID=Europe/Zagreb:20261024T213000", "DTEND;TZID=Europe/Zagreb:20261025T063000", "BEGIN:DAYLIGHT", "BEGIN:STANDARD"}, "00Z\r\nDTEND"},
		{"a zone without summer time", Time{Start: summerEnds, End: summerEnds.Add(time.Hour), Zone: zoneOf(t, "Asia/Kolkata")},
			[]string{"DTSTART;TZID=Asia/Kolkata:20261025T060000", "TZOFFSETTO:+0530"}, "DAYLIGHT"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			_, data := newEvent(t, Change{Title: ptr("x"), Time: &tt.time})
			for _, line := range tt.want {
				if !slices.Contains(unfold(data), line) {
					t.Errorf("no %q in\n%s", line, data)
				}
			}
			if strings.Contains(string(data), tt.not) {
				t.Errorf("%q in\n%s", tt.not, data)
			}
			reader := tt.time.Zone
			o := shown(t, data, reader)
			if tt.time.AllDay {
				if o.Start.Format(time.DateOnly) != tt.time.Start.Format(time.DateOnly) || o.End.Format(time.DateOnly) != tt.time.End.Format(time.DateOnly) {
					t.Errorf("reads back as %v to %v", o.Start, o.End)
				}
			} else if !o.Start.Equal(tt.time.Start) || !o.End.Equal(tt.time.End) {
				t.Errorf("reads back as %v to %v, want %v to %v", o.Start, o.End, tt.time.Start, tt.time.End)
			}
		})
	}

	// Both hours that the clock shows twice come back as they were.
	for _, start := range []time.Time{summerEnds, summerEnds.Add(time.Hour)} {
		_, data := newEvent(t, Change{Time: &Time{Start: start, End: start.Add(10 * time.Minute), Zone: zagreb}})
		if o := shown(t, data, zagreb); !o.Start.Equal(start) {
			t.Errorf("%v reads back as %v:\n%s", start, o.Start, data)
		}
	}
}

// googleEvent is an event as Google sends it, with things in it that
// HomeMail does not know.
var googleEvent = ics("CALSCALE:GREGORIAN", strings.ReplaceAll(outlookZone, "Central European Standard Time", "Europe/Zagreb"),
	"BEGIN:VEVENT",
	"DTSTART;TZID=Europe/Zagreb:20261222T093000",
	"DTEND;TZID=Europe/Zagreb:20261222T103000",
	"DTSTAMP:20261201T000000Z",
	"UID:abc123@google.com",
	"X-GOOGLE-CONFERENCE:https://meet.google.com/abc-defg-hij",
	"DESCRIPTION:<b>Bring</b> the card and a very long line of text that goes on ",
	"  and on",
	"LAST-MODIFIED:20261201T000000Z",
	"SEQUENCE:2",
	"STATUS:CONFIRMED",
	"SUMMARY;LANGUAGE=en:Dentist",
	"BEGIN:VALARM",
	"ACTION:DISPLAY",
	"DESCRIPTION:This is an event reminder",
	"SUMMARY:Not the event's",
	"TRIGGER:-P0DT0H30M0S",
	"END:VALARM",
	"END:VEVENT")

func TestEditLeavesTheRest(t *testing.T) {
	got := edited(t, googleEvent, Change{Title: ptr("Dentist, moved"), Location: ptr("Main Street 1")})
	lines := unfold(got)
	for _, want := range []string{`SUMMARY:Dentist\, moved`, "LOCATION:Main Street 1", "SEQUENCE:3", "DTSTAMP:20261221T100000Z", "LAST-MODIFIED:20261221T100000Z"} {
		if !slices.Contains(lines, want) {
			t.Errorf("no %q in\n%s", want, got)
		}
	}
	changed := []string{"SUMMARY;", `SUMMARY:Dentist\,`, "LOCATION", "SEQUENCE", "DTSTAMP", "LAST-MODIFIED"}
	if a, b := without(googleEvent, changed...), without(got, changed...); !slices.Equal(a, b) {
		t.Errorf("the rest changed:\n%q\nwant\n%q", b, a)
	}

	// Taking something away takes its line away, and not the reminder's.
	got = edited(t, got, Change{Title: ptr(" "), Description: ptr("")})
	lines = unfold(got)
	if o := shown(t, got, time.UTC); o.Title != "" || o.Description != "" || !slices.Contains(lines, "SUMMARY:Not the event's") ||
		!slices.Contains(lines, "DESCRIPTION:This is an event reminder") || !slices.Contains(lines, "SEQUENCE:4") {
		t.Errorf("emptied:\n%s", got)
	}
}

func TestEditTimes(t *testing.T) {
	zagreb, newYork := zoneOf(t, "Europe/Zagreb"), zoneOf(t, "America/New_York")
	july := time.Date(2027, 7, 1, 8, 0, 0, 0, time.UTC)
	for _, tt := range []struct {
		name  string
		event []byte
		to    Time
		want  []string
	}{
		{"keeps its zone", googleEvent, Time{Start: july, End: july.Add(time.Hour), Zone: newYork},
			[]string{"DTSTART;TZID=Europe/Zagreb:20270701T100000", "DTEND;TZID=Europe/Zagreb:20270701T110000", "BEGIN:DAYLIGHT"}},
		{"to whole days", googleEvent, Time{Start: july, End: july.AddDate(0, 0, 1), AllDay: true, Zone: zagreb},
			[]string{"DTSTART;VALUE=DATE:20270701", "DTEND;VALUE=DATE:20270702"}},
		{"from whole days", ics(vevent("DTSTART;VALUE=DATE:20261224")), Time{Start: july, End: july.Add(time.Hour), Zone: newYork},
			[]string{"DTSTART;TZID=America/New_York:20270701T040000", "TZOFFSETTO:-0400"}},
		{"a length instead of an end", ics(vevent("DTSTART:20261224T100000Z", "DURATION:PT1H")), Time{Start: july, End: july.Add(2 * time.Hour), Zone: zagreb},
			[]string{"DTSTART:20270701T080000Z", "DTEND:20270701T100000Z"}},
		{"a flight, each end in its zone", ics(vevent("DTSTART;TZID=Europe/Zagreb:20261224T100000", "DTEND;TZID=America/New_York:20261224T130000")),
			Time{Start: july, End: july.Add(9 * time.Hour), Zone: time.UTC},
			[]string{"DTSTART;TZID=Europe/Zagreb:20270701T100000", "DTEND;TZID=America/New_York:20270701T130000", "TZID:Europe/Zagreb", "TZID:America/New_York"}},
		{"a zone only described in it", ics(outlookZone, vevent("DTSTART;TZID=Central European Standard Time:20261224T100000")),
			Time{Start: july, End: july.Add(time.Hour), Zone: newYork},
			[]string{"DTSTART;TZID=Central European Standard Time:20270701T100000", "TZID:Central European Standard Time"}},
		{"no zone at all", ics(vevent("DTSTART:20261224T100000")), Time{Start: july, End: july.Add(time.Hour), Zone: zagreb},
			[]string{"DTSTART:20270701T100000", "DTEND:20270701T110000"}},
		{"a zone nobody knows", ics(vevent("DTSTART;TZID=Middle Earth:20261224T100000")), Time{Start: july, End: july.Add(time.Hour), Zone: zagreb},
			[]string{"DTSTART;TZID=Europe/Zagreb:20270701T100000"}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			got := edited(t, tt.event, Change{Time: &tt.to})
			for _, line := range tt.want {
				if !slices.Contains(unfold(got), line) {
					t.Errorf("no %q in\n%s", line, got)
				}
			}
			o := shown(t, got, tt.to.Zone)
			if o.AllDay != tt.to.AllDay || !tt.to.AllDay && (!o.Start.Equal(tt.to.Start) || !o.End.Equal(tt.to.End)) {
				t.Errorf("reads back as %v to %v, want %v to %v\n%s", o.Start, o.End, tt.to.Start, tt.to.End, got)
			}
			properties := map[string]int{}
			d, err := open(got)
			if err != nil {
				t.Fatal(err)
			}
			for i := range eventLines(d.main.lines) {
				properties[name(d.main.lines[i])]++
			}
			if properties["DTSTART"] != 1 || properties["DTEND"] != 1 || properties["DURATION"] != 0 {
				t.Errorf("want one beginning and one end:\n%s", got)
			}
		})
	}
}

func TestNotEditable(t *testing.T) {
	start := "DTSTART:20261224T100000Z"
	for _, tt := range []struct {
		name string
		ics  []byte
		want error
	}{
		{"repeats", ics(vevent(start, "RRULE:FREQ=DAILY")), ErrRepeats},
		{"a rule that makes no sense", ics(vevent(start, "RRULE:FREQ=SECONDLY")), ErrNotEditable},
		{"two rules", ics(vevent(start, "RRULE:FREQ=DAILY", "RRULE:FREQ=WEEKLY")), ErrNotEditable},
		{"days left out by a rule", ics(vevent(start, "RRULE:FREQ=DAILY", "EXRULE:FREQ=WEEKLY")), ErrNotEditable},
		{"more dates, with an end", ics(vevent(start, "RDATE;VALUE=PERIOD:20261225T100000Z/PT1H")), ErrNotEditable},
		{"one for all that follow", ics(vevent(start, "RRULE:FREQ=DAILY"), vevent(start, "RECURRENCE-ID;RANGE=THISANDFUTURE:20261225T100000Z")), ErrNotEditable},
		{"more dates", ics(vevent(start, "RDATE:20261225T100000Z")), ErrRepeats},
		{"one of several", ics(vevent(start, "RECURRENCE-ID:20261224T100000Z")), ErrNotEditable},
		{"guests", ics(vevent(start, "ORGANIZER:mailto:a@example.com", "ATTENDEE;PARTSTAT=ACCEPTED:mailto:b@example.com")), ErrGuests},
		{"guests of one of several", ics(vevent(start, "RRULE:FREQ=DAILY"), vevent(start, "RECURRENCE-ID:20261225T100000Z", "ATTENDEE:mailto:b@example.com")), ErrGuests},
		{"two events", ics(vevent(start), vevent(start)), ErrNotEditable},
		{"nothing", []byte("nothing"), ErrNotEditable},
	} {
		if _, err := Edit(tt.ics, Target{}, Change{Title: ptr("x")}, editedAt); !errors.Is(err, tt.want) {
			t.Errorf("%s: %v, want %v", tt.name, err, tt.want)
		}
		if _, err := Remove(tt.ics, Target{}, Person{}, editedAt); !errors.Is(err, tt.want) {
			t.Errorf("%s: Remove: %v, want %v", tt.name, err, tt.want)
		}
	}
	// The rules of a time zone are not the event's.
	if left, err := Remove(googleEvent, Target{}, Person{}, editedAt); err != nil || left != nil {
		t.Errorf("Google's event: %s, %v; want it gone", left, err)
	}
}

// A line break in a text cannot smuggle in a property.
func TestTextStaysText(t *testing.T) {
	_, data := newEvent(t, Change{
		Title: ptr("Hi\r\nATTENDEE:mailto:victim@example.com\rRRULE:FREQ=DAILY\x00"),
		Time:  &Time{Start: editedAt, End: editedAt, Zone: time.UTC},
	})
	if d, err := open(data); err != nil || d.object().repeats() {
		t.Errorf("%v\n%s", err, data)
	}
	if o := shown(t, data, time.UTC); o.Title != "Hi\nATTENDEE:mailto:victim@example.comRRULE:FREQ=DAILY" {
		t.Errorf("title %q", o.Title)
	}
}
