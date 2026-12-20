package calendar

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/vedranw/homemail/internal/store"
)

// ics wraps the lines of one or more components into a calendar object.
func ics(lines ...string) []byte {
	return []byte("BEGIN:VCALENDAR\r\nVERSION:2.0\r\nPRODID:-//Test//EN\r\n" + strings.Join(lines, "\r\n") + "\r\nEND:VCALENDAR\r\n")
}

func vevent(lines ...string) string {
	return "BEGIN:VEVENT\r\nUID:1@example.com\r\n" + strings.Join(lines, "\r\n") + "\r\nEND:VEVENT"
}

func zoneOf(t *testing.T, name string) *time.Location {
	t.Helper()
	loc, err := time.LoadLocation(name)
	if err != nil {
		t.Fatal(err)
	}
	return loc
}

// outlookZone is how Outlook describes Central Europe, under a name of its
// own.
const outlookZone = `BEGIN:VTIMEZONE
TZID:Central European Standard Time
BEGIN:STANDARD
DTSTART:16010101T030000
TZOFFSETFROM:+0200
TZOFFSETTO:+0100
RRULE:FREQ=YEARLY;INTERVAL=1;BYDAY=-1SU;BYMONTH=10
END:STANDARD
BEGIN:DAYLIGHT
DTSTART:16010101T020000
TZOFFSETFROM:+0100
TZOFFSETTO:+0200
RRULE:FREQ=YEARLY;INTERVAL=1;BYDAY=-1SU;BYMONTH=3
END:DAYLIGHT
END:VTIMEZONE`

// Each occurrence is written "2026-12-21 09:00-10:00 Title", as the reader
// sees it, and an all-day one "2026-12-24..2026-12-25 Title".
func TestList(t *testing.T) {
	const day = "2006-01-02"
	tests := []struct {
		name     string
		ics      []byte
		from, to string
		reader   string // Europe/Zagreb unless set
		want     []string
	}{
		{
			name: "an event in another zone",
			ics: ics(vevent("DTSTART;TZID=America/New_York:20261221T090000", "DTEND;TZID=America/New_York:20261221T100000",
				`SUMMARY:Call\, with  "J"\nand K`)),
			from: "2026-12-21", to: "2026-12-22",
			want: []string{"2026-12-21 15:00-16:00 Call, with  \"J\"\nand K"},
		},
		{
			name: "in UTC, with a duration, around midnight",
			ics:  ics(vevent("DTSTART:20261221T223000Z", "DURATION:PT2H", "SUMMARY:Late")),
			from: "2026-12-22", to: "2026-12-23",
			want: []string{"2026-12-21 23:30-01:30 Late"},
		},
		{
			name: "ended at midnight is not on the next day",
			ics:  ics(vevent("DTSTART:20261221T210000Z", "DTEND:20261221T230000Z", "SUMMARY:Film")),
			from: "2026-12-22", to: "2026-12-23",
		},
		{
			name: "without a length, at midnight",
			ics:  ics(vevent("DTSTART:20261221T230000Z", "SUMMARY:Reminder")),
			from: "2026-12-22", to: "2026-12-23",
			want: []string{"2026-12-22 00:00-00:00 Reminder"},
		},
		{
			name: "floating: nine o'clock wherever the reader is",
			ics:  ics(vevent("DTSTART:20261221T090000", "DTEND:20261221T093000", "SUMMARY:Pill")),
			from: "2026-12-21", to: "2026-12-22", reader: "Asia/Tokyo",
			want: []string{"2026-12-21 09:00-09:30 Pill"},
		},
		{
			name: "all day, for a reader far away",
			ics:  ics(vevent("DTSTART;VALUE=DATE:20261224", "DTEND;VALUE=DATE:20261227", "SUMMARY:Holidays")),
			from: "2026-12-26", to: "2026-12-27", reader: "Pacific/Auckland",
			want: []string{"2026-12-24..2026-12-26 Holidays"},
		},
		{
			name: "all day is over the day after",
			ics:  ics(vevent("DTSTART;VALUE=DATE:20261224", "SUMMARY:Eve")),
			from: "2026-12-25", to: "2026-12-26",
		},
		{
			// Summer time ends on 25 October: still nine on the wall.
			name: "every week over the end of summer time",
			ics: ics(vevent("DTSTART;TZID=Europe/Zagreb:20261005T090000", "DTEND;TZID=Europe/Zagreb:20261005T093000",
				"RRULE:FREQ=WEEKLY;BYDAY=MO;UNTIL=20261102T080000Z", "SUMMARY:Standup")),
			from: "2026-10-12", to: "2026-12-01",
			want: []string{"2026-10-12 09:00-09:30 Standup", "2026-10-19 09:00-09:30 Standup",
				"2026-10-26 09:00-09:30 Standup", "2026-11-02 09:00-09:30 Standup"},
		},
		{
			name: "a zone only the event describes",
			ics: ics(strings.ReplaceAll(outlookZone, "\n", "\r\n"), vevent("DTSTART;TZID=Central European Standard Time:20261020T090000",
				"DTEND;TZID=Central European Standard Time:20261020T100000", "RRULE:FREQ=WEEKLY;COUNT=3", "SUMMARY:Outlook")),
			from: "2026-10-01", to: "2026-12-01", reader: "UTC",
			want: []string{"2026-10-20 07:00-08:00 Outlook", "2026-10-27 08:00-09:00 Outlook", "2026-11-03 08:00-09:00 Outlook"},
		},
		{
			name: "one moved, one cancelled, one skipped, one more",
			ics: ics(
				vevent("DTSTART;TZID=Europe/Zagreb:20261201T180000", "DTEND;TZID=Europe/Zagreb:20261201T190000",
					"RRULE:FREQ=DAILY;COUNT=5", "EXDATE;TZID=Europe/Zagreb:20261202T180000",
					"RDATE;TZID=Europe/Zagreb:20261210T200000", "SUMMARY:Gym"),
				vevent("RECURRENCE-ID:20261203T170000Z", "DTSTART;TZID=Europe/Zagreb:20261203T200000",
					"DTEND;TZID=Europe/Zagreb:20261203T210000", "SUMMARY:Gym (later)"),
				vevent("RECURRENCE-ID;TZID=Europe/Zagreb:20261204T180000", "DTSTART;TZID=Europe/Zagreb:20261204T180000",
					"STATUS:CANCELLED", "SUMMARY:Gym")),
			from: "2026-12-01", to: "2027-01-01",
			want: []string{"2026-12-01 18:00-19:00 Gym", "2026-12-03 20:00-21:00 Gym (later)",
				"2026-12-05 18:00-19:00 Gym", "2026-12-10 20:00-21:00 Gym"},
		},
		{
			name: "a birthday every year, but for one",
			ics: ics(vevent("DTSTART;VALUE=DATE:19800301", "RRULE:FREQ=YEARLY", "EXDATE;VALUE=DATE:20260301",
				"SUMMARY:Birthday")),
			from: "2025-01-01", to: "2028-01-01",
			want: []string{"2025-03-01..2025-03-01 Birthday", "2027-03-01..2027-03-01 Birthday"},
		},
		{
			name: "only one occurrence was shared",
			ics: ics(vevent("RECURRENCE-ID:20261203T170000Z", "DTSTART:20261203T170000Z", "DTEND:20261203T180000Z",
				"SUMMARY:Guest")),
			from: "2026-12-03", to: "2026-12-04",
			want: []string{"2026-12-03 18:00-19:00 Guest"},
		},
		{
			name: "cancelled",
			ics:  ics(vevent("DTSTART:20261203T170000Z", "STATUS:CANCELLED", "SUMMARY:No")),
			from: "2026-12-03", to: "2026-12-04",
		},
		{
			name: "a rule that makes no sense: shown once",
			ics:  ics(vevent("DTSTART:20261203T170000Z", "RRULE:FREQ=SOMETIMES", "SUMMARY:Odd")),
			from: "2026-12-01", to: "2027-01-01",
			want: []string{"2026-12-03 18:00-18:00 Odd"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			reader := zoneOf(t, "Europe/Zagreb")
			if tt.reader != "" {
				reader = zoneOf(t, tt.reader)
			}
			from, err1 := time.ParseInLocation(day, tt.from, reader)
			to, err2 := time.ParseInLocation(day, tt.to, reader)
			if err1 != nil || err2 != nil {
				t.Fatal(err1, err2)
			}

			list, skipped := List([]store.CalendarEvent{{ID: 3, CalendarID: 4, ICS: tt.ics}}, from, to, reader)

			var got []string
			for _, o := range list {
				if o.EventID != 3 || o.CalendarID != 4 {
					t.Errorf("ids %d and %d, want 3 and 4", o.EventID, o.CalendarID)
				}
				if o.AllDay {
					got = append(got, fmt.Sprintf("%s..%s %s", o.Start.Format(day), o.End.AddDate(0, 0, -1).Format(day), o.Title))
				} else {
					got = append(got, fmt.Sprintf("%s-%s %s", o.Start.Format(day+" 15:04"), o.End.Format("15:04"), o.Title))
				}
			}
			if skipped != 0 || !slices.Equal(got, tt.want) {
				t.Errorf("got %d skipped and\n%s\nwant\n%s", skipped, strings.Join(got, "\n"), strings.Join(tt.want, "\n"))
			}

			// The database picks events by their span, so it must cover
			// every occurrence, for this reader too.
			start, end, err := spanOf(tt.ics)
			if err != nil {
				t.Fatal(err)
			}
			for _, o := range list {
				if o.Start.Before(start) || (!end.IsZero() && o.End.After(end)) {
					t.Errorf("%v to %v is outside of the span %v to %v", o.Start, o.End, start, end)
				}
			}
		})
	}
}

func TestListOrder(t *testing.T) {
	ev := func(id int64, start, title string) store.CalendarEvent {
		return store.CalendarEvent{ID: id, ICS: ics(vevent("DTSTART"+start, "SUMMARY:"+title))}
	}
	events := []store.CalendarEvent{
		ev(1, ":20261222T000000Z", "midnight"), ev(2, ";VALUE=DATE:20261222", "all day"),
		ev(3, ":20261221T100000Z", "before"), {ID: 4, ICS: []byte("nonsense")}, {ID: 5, ICS: ics(vevent("SUMMARY:No beginning"))},
	}
	from := time.Date(2026, 12, 21, 0, 0, 0, 0, time.UTC)
	list, skipped := List(events, from, from.AddDate(0, 0, 7), time.UTC)
	var got []string
	for _, o := range list {
		got = append(got, o.Title)
	}
	if want := []string{"before", "all day", "midnight"}; !slices.Equal(got, want) || skipped != 2 {
		t.Errorf("got %q and %d skipped, want %q and 2", got, skipped, want)
	}
}

func TestSpan(t *testing.T) {
	at := func(s string) time.Time {
		if s == "" {
			return time.Time{}
		}
		v, err := time.Parse(time.RFC3339, s)
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	tests := []struct {
		name       string
		lines      []string
		start, end string
	}{
		{"one", []string{"DTSTART:20261203T170000Z", "DTEND:20261203T180000Z"}, "2026-12-03T17:00:00Z", "2026-12-03T18:00:00Z"},
		{"forever", []string{"DTSTART:20261203T170000Z", "RRULE:FREQ=DAILY"}, "2026-12-03T17:00:00Z", ""},
		{"counted", []string{"DTSTART:20261203T170000Z", "DURATION:PT1H", "RRULE:FREQ=DAILY;COUNT=10"}, "2026-12-03T17:00:00Z", "2026-12-12T18:00:00Z"},
		{"until", []string{"DTSTART:20261203T170000Z", "RRULE:FREQ=DAILY;UNTIL=20261210T170000Z"}, "2026-12-03T17:00:00Z", "2026-12-10T17:00:00Z"},
		{"all day", []string{"DTSTART;VALUE=DATE:20261203"}, "2026-12-02T10:00:00Z", "2026-12-04T14:00:00Z"},
	}
	for _, tt := range tests {
		start, end, err := spanOf(ics(vevent(tt.lines...)))
		if err != nil || !start.Equal(at(tt.start)) || !end.Equal(at(tt.end)) {
			t.Errorf("%s: %v to %v, %v, want %s to %s", tt.name, start, end, err, tt.start, tt.end)
		}
	}
}

// Anyone can send an invitation, so an absurd event must not stop the
// server or keep it busy.
func TestHostileEvents(t *testing.T) {
	all := func(n int) string {
		s := make([]string, n)
		for i := range s {
			s[i] = fmt.Sprint(i)
		}
		return strings.Join(s, ",")
	}
	from := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	for _, lines := range [][]string{
		{"DTSTART:19700101T000000Z", "RRULE:FREQ=SECONDLY"},
		{"DTSTART:19700101T000000Z", "RRULE:FREQ=SECONDLY;COUNT=2000000000"},
		{"DTSTART:19700101T000000Z", "RRULE:FREQ=DAILY;COUNT=2000000000;BYHOUR=" + all(24) + ";BYMINUTE=" + all(60) + ";BYSECOND=" + all(60)},
		{"DTSTART:20261201T000000Z", "RRULE:FREQ=DAILY;BYHOUR=" + all(24) + ";BYMINUTE=" + all(60)},
		{"DTSTART:00010101T000000Z", "RRULE:FREQ=HOURLY"},
		{"DTSTART:20261201T000000Z", "RRULE:FREQ=DAILY;BYMONTH=2;BYMONTHDAY=30"},
		{"DTSTART:20261201T000000Z", "RRULE:FREQ=DAILY;INTERVAL=-5"},
		{"DTSTART:20261201T000000Z", "DURATION:P99999999999999999W"},
		{"DTSTART:20261201T000000Z", "DTEND:19700101T000000Z"},
		{"DTSTART;TZID=../../etc/passwd:20261201T000000"},
		{"DTSTART;TZID=\"Local\":20261201T000000"},
	} {
		began := time.Now()
		object := ics(vevent(lines...))
		_, _, _ = spanOf(object)
		list, _ := List([]store.CalendarEvent{{ID: 1, ICS: object}}, from, from.AddDate(0, 1, 0), time.UTC)
		if took := time.Since(began); took > 3*time.Second || len(list) > maxOccurrences {
			t.Errorf("%.60q took %v for %d occurrences", lines, took, len(list))
		}
	}
}
