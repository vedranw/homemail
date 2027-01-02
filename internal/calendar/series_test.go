package calendar

import (
	"errors"
	"fmt"
	"math/rand/v2"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/vedranw/homemail/internal/store"
)

// listed returns what takes place in the objects from one day to another, as
// a reader in Zagreb sees it: "12-22 09:00-10:00 Title", or for whole days
// "12-24..12-25 Title".
func listed(t *testing.T, from, to string, objects ...[]byte) []string {
	t.Helper()
	reader := zoneOf(t, "Europe/Zagreb")
	var events []store.CalendarEvent
	for _, o := range objects {
		if o != nil {
			events = append(events, store.CalendarEvent{ICS: o})
		}
	}
	day := func(s string) time.Time {
		d, err := time.ParseInLocation(time.DateOnly, s, reader)
		if err != nil {
			t.Fatal(err)
		}
		return d
	}
	list, skipped := List(events, day(from), day(to), reader)
	if skipped != 0 {
		t.Fatalf("%d events cannot be read:\n%s", skipped, slices.Concat(objects...))
	}
	var out []string
	for _, o := range list {
		if o.AllDay {
			out = append(out, fmt.Sprintf("%s..%s %s", o.Start.Format("01-02"), o.End.Format("01-02"), o.Title))
		} else {
			out = append(out, fmt.Sprintf("%s-%s %s", o.Start.Format("01-02 15:04"), o.End.Format("15:04"), o.Title))
		}
	}
	return out
}

// at is a time in Zagreb, such as "2026-12-22 09:00", for an hour.
func at(t *testing.T, s string) *Time {
	t.Helper()
	zagreb := zoneOf(t, "Europe/Zagreb")
	start, err := time.ParseInLocation("2006-01-02 15:04", s, zagreb)
	if err != nil {
		t.Fatal(err)
	}
	return &Time{Start: start, End: start.Add(time.Hour), Zone: zagreb}
}

func days(t *testing.T, from, to string) *Time {
	t.Helper()
	start, err1 := time.Parse(time.DateOnly, from)
	end, err2 := time.Parse(time.DateOnly, to)
	if err1 != nil || err2 != nil {
		t.Fatal(err1, err2)
	}
	return &Time{Start: start, End: end, AllDay: true, Zone: zoneOf(t, "Europe/Zagreb")}
}

func TestEditSeries(t *testing.T) {
	inZagreb := func(property, wall string) string { return property + ";TZID=Europe/Zagreb:" + wall }
	run := func(lines ...string) string {
		return vevent(append([]string{inZagreb("DTSTART", "20261201T090000"), inZagreb("DTEND", "20261201T100000"), "SUMMARY:Run"}, lines...)...)
	}
	// Tuesdays, but not the 15th, and on the 22nd at another time.
	tuesdays := ics(run("RRULE:FREQ=WEEKLY", inZagreb("EXDATE", "20261215T090000")),
		vevent(inZagreb("RECURRENCE-ID", "20261222T090000"), inZagreb("DTSTART", "20261222T180000"), inZagreb("DTEND", "20261222T190000"), "SUMMARY:Run late"))
	third := func(freq string) []byte {
		return ics(vevent(inZagreb("DTSTART", "20260130T090000"), inZagreb("DTEND", "20260130T100000"), "SUMMARY:Rent", "RRULE:"+freq))
	}
	birthday := ics(vevent("DTSTART;VALUE=DATE:20201224", "SUMMARY:Ana", "RRULE:FREQ=YEARLY"))
	until := func(s string) time.Time { return days(t, s, s).Start }

	for _, tt := range []struct {
		name     string
		ics      []byte
		target   Target
		change   Change
		from, to string // 2026-12-01 to 2027-01-07 unless set
		want     []string
		lines    []string // among those written
		err      error
	}{
		{
			name: "one: the title", ics: tuesdays, target: Target{"20261208T090000", This}, change: Change{Title: ptr("Swim")},
			want:  []string{"12-01 09:00-10:00 Run", "12-08 09:00-10:00 Swim", "12-22 18:00-19:00 Run late", "12-29 09:00-10:00 Run", "01-05 09:00-10:00 Run"},
			lines: []string{"RECURRENCE-ID;TZID=Europe/Zagreb:20261208T090000"},
		},
		{
			name: "one: another day", ics: tuesdays, target: Target{"20261208T090000", This}, change: Change{Time: at(t, "2026-12-10 11:00")},
			want: []string{"12-01 09:00-10:00 Run", "12-10 11:00-12:00 Run", "12-22 18:00-19:00 Run late", "12-29 09:00-10:00 Run", "01-05 09:00-10:00 Run"},
		},
		{
			name: "one that was changed before", ics: tuesdays, target: Target{"20261222T090000", This}, change: Change{Time: at(t, "2026-12-23 20:00")},
			want: []string{"12-01 09:00-10:00 Run", "12-08 09:00-10:00 Run", "12-23 20:00-21:00 Run late", "12-29 09:00-10:00 Run", "01-05 09:00-10:00 Run"},
		},
		{
			name: "one: whole days", ics: tuesdays, target: Target{"20261208T090000", This}, change: Change{Time: days(t, "2026-12-08", "2026-12-10")},
			want: []string{"12-01 09:00-10:00 Run", "12-08..12-10 Run", "12-22 18:00-19:00 Run late", "12-29 09:00-10:00 Run", "01-05 09:00-10:00 Run"},
		},
		{name: "one that was left out", ics: tuesdays, target: Target{"20261215T090000", This}, change: Change{Title: ptr("x")}, err: ErrOccurrence},
		{name: "one there never was", ics: tuesdays, target: Target{"20261209T090000", This}, change: Change{Title: ptr("x")}, err: ErrOccurrence},
		{name: "nonsense", ics: tuesdays, target: Target{"tomorrow", This}, change: Change{Title: ptr("x")}, err: ErrOccurrence},
		{name: "not said which", ics: tuesdays, change: Change{Title: ptr("x")}, err: ErrRepeats},
		{name: "one cannot repeat", ics: tuesdays, target: Target{"20261208T090000", This}, change: Change{Repeat: &Repeat{Freq: Daily}}, err: ErrRepeats},

		{
			name: "all: the title, but not of the one with its own", ics: tuesdays, target: Target{"20261208T090000", All}, change: Change{Title: ptr("Swim")},
			want: []string{"12-01 09:00-10:00 Swim", "12-08 09:00-10:00 Swim", "12-22 18:00-19:00 Run late", "12-29 09:00-10:00 Swim", "01-05 09:00-10:00 Swim"},
		},
		{
			name: "all, seen from the one with its own", ics: tuesdays, target: Target{"20261222T090000", All}, change: Change{Title: ptr("Swim"), Time: at(t, "2026-12-22 20:00")},
			want: []string{"12-01 20:00-21:00 Swim", "12-08 20:00-21:00 Swim", "12-22 20:00-21:00 Swim", "12-29 20:00-21:00 Swim", "01-05 20:00-21:00 Swim"},
		},
		{
			name: "all: an hour later", ics: tuesdays, target: Target{"20261208T090000", All}, change: Change{Time: at(t, "2026-12-08 10:00")},
			want:  []string{"12-01 10:00-11:00 Run", "12-08 10:00-11:00 Run", "12-22 18:00-19:00 Run late", "12-29 10:00-11:00 Run", "01-05 10:00-11:00 Run"},
			lines: []string{"EXDATE;TZID=Europe/Zagreb:20261215T100000", "RECURRENCE-ID;TZID=Europe/Zagreb:20261222T100000", "RRULE:FREQ=WEEKLY"},
		},
		{
			name: "all: the day after", ics: tuesdays, target: Target{"20261229T090000", All}, change: Change{Time: at(t, "2026-12-30 09:00")},
			want: []string{"12-02 09:00-10:00 Run", "12-09 09:00-10:00 Run", "12-22 18:00-19:00 Run late", "12-30 09:00-10:00 Run", "01-06 09:00-10:00 Run"},
		},
		{
			name: "all: whole days", ics: tuesdays, target: Target{"20261208T090000", All}, change: Change{Time: days(t, "2026-12-07", "2026-12-08")},
			want:  []string{"12-07..12-08 Run", "12-22 18:00-19:00 Run late", "12-28..12-29 Run", "01-04..01-05 Run"},
			lines: []string{"EXDATE;VALUE=DATE:20261214", "RECURRENCE-ID;VALUE=DATE:20261221", "DTSTART;VALUE=DATE:20261130"},
		},
		{
			name: "all: other days of the week", ics: tuesdays, target: Target{"20261208T090000", All},
			change: Change{Repeat: &Repeat{Freq: Weekly, Interval: 2, Days: []time.Weekday{time.Friday, time.Monday}}},
			want:   []string{"12-04 09:00-10:00 Run", "12-14 09:00-10:00 Run", "12-18 09:00-10:00 Run", "12-28 09:00-10:00 Run", "01-01 09:00-10:00 Run"},
			lines:  []string{"RRULE:FREQ=WEEKLY;INTERVAL=2;BYDAY=MO,FR", "DTSTART;TZID=Europe/Zagreb:20261204T090000"},
		},
		{
			name: "all: until a day", ics: tuesdays, target: Target{"20261208T090000", All},
			change: Change{Repeat: &Repeat{Freq: Weekly, Until: until("2026-12-22")}},
			want:   []string{"12-01 09:00-10:00 Run", "12-08 09:00-10:00 Run", "12-22 18:00-19:00 Run late"},
			lines:  []string{"RRULE:FREQ=WEEKLY;UNTIL=20261222T225959Z"},
		},
		{
			name: "all: ends before it begins", ics: tuesdays, target: Target{"20261208T090000", All},
			change: Change{Repeat: &Repeat{Freq: Weekly, Until: until("2026-11-22")}}, err: ErrNever,
		},
		{
			name: "all: no more", ics: tuesdays, target: Target{"20261208T090000", All}, change: Change{Repeat: &Repeat{Freq: Never}},
			want: []string{"12-08 09:00-10:00 Run"},
		},
		{
			name: "all: no more, but the one with its own", ics: tuesdays, target: Target{"20261222T090000", All}, change: Change{Repeat: &Repeat{Freq: Never}, Location: ptr("Park")},
			want: []string{"12-22 18:00-19:00 Run late"}, lines: []string{"LOCATION:Park"},
		},

		{
			name: "following: the time", ics: tuesdays, target: Target{"20261208T090000", Following}, change: Change{Time: at(t, "2026-12-09 07:00")},
			want:  []string{"12-01 09:00-10:00 Run", "12-09 07:00-08:00 Run", "12-22 18:00-19:00 Run late", "12-30 07:00-08:00 Run", "01-06 07:00-08:00 Run"},
			lines: []string{"RRULE:FREQ=WEEKLY;UNTIL=20261207T225959Z", "RRULE:FREQ=WEEKLY", "EXDATE;TZID=Europe/Zagreb:20261216T070000"},
		},
		{
			name: "following the first is all", ics: tuesdays, target: Target{"20261201T090000", Following}, change: Change{Title: ptr("Swim")},
			want: []string{"12-01 09:00-10:00 Swim", "12-08 09:00-10:00 Swim", "12-22 18:00-19:00 Run late", "12-29 09:00-10:00 Swim", "01-05 09:00-10:00 Swim"},
		},
		{
			name: "following one with its own", ics: tuesdays, target: Target{"20261222T090000", Following}, change: Change{Title: ptr("Swim")},
			want: []string{"12-01 09:00-10:00 Run", "12-08 09:00-10:00 Run", "12-22 18:00-19:00 Swim", "12-29 09:00-10:00 Swim", "01-05 09:00-10:00 Swim"},
		},
		{
			name: "following: no more", ics: tuesdays, target: Target{"20261229T090000", Following}, change: Change{Repeat: &Repeat{Freq: Never}},
			want: []string{"12-01 09:00-10:00 Run", "12-08 09:00-10:00 Run", "12-22 18:00-19:00 Run late", "12-29 09:00-10:00 Run"},
		},
		{
			name: "following, of so many times", ics: ics(run("RRULE:FREQ=WEEKLY;COUNT=5")), target: Target{"20261215T090000", Following}, change: Change{Title: ptr("Swim")},
			want:  []string{"12-01 09:00-10:00 Run", "12-08 09:00-10:00 Run", "12-15 09:00-10:00 Swim", "12-22 09:00-10:00 Swim", "12-29 09:00-10:00 Swim"},
			lines: []string{"RRULE:FREQ=WEEKLY;UNTIL=20261214T225959Z", "RRULE:FREQ=WEEKLY;COUNT=3"},
		},
		{
			name: "following one of the days added", ics: ics(run("RRULE:FREQ=WEEKLY", inZagreb("RDATE", "20261210T120000,20261224T120000"))),
			target: Target{"20261210T120000", Following}, change: Change{Title: ptr("Swim")},
			want: []string{"12-01 09:00-10:00 Run", "12-08 09:00-10:00 Run", "12-10 12:00-13:00 Swim", "12-15 09:00-10:00 Swim", "12-22 09:00-10:00 Swim",
				"12-24 12:00-13:00 Swim", "12-29 09:00-10:00 Swim", "01-05 09:00-10:00 Swim"},
		},
		{
			name: "two a day, following the second", ics: ics(run("RRULE:FREQ=DAILY;BYHOUR=9,15;COUNT=6")), target: Target{"20261202T150000", Following}, change: Change{Title: ptr("Swim")},
			want: []string{"12-01 09:00-10:00 Run", "12-01 15:00-16:00 Run", "12-02 09:00-10:00 Run", "12-02 15:00-16:00 Swim", "12-03 09:00-10:00 Swim", "12-03 15:00-16:00 Swim"},
		},

		{
			name: "monthly on the 30th: to the 2nd", ics: third("FREQ=MONTHLY;BYMONTHDAY=30"), target: Target{"20261130T090000", All}, change: Change{Time: at(t, "2026-12-02 09:00")},
			from: "2026-01-01", to: "2026-06-01",
			want:  []string{"02-02 09:00-10:00 Rent", "03-02 09:00-10:00 Rent", "04-02 09:00-10:00 Rent", "05-02 09:00-10:00 Rent"},
			lines: []string{"RRULE:FREQ=MONTHLY;BYMONTHDAY=2"},
		},
		{
			name: "monthly on the 30th: to the 31st", ics: third("FREQ=MONTHLY"), target: Target{"20260330T080000", All}, change: Change{Time: at(t, "2026-03-31 09:00")},
			from: "2026-01-01", to: "2026-06-01", err: ErrOccurrence, // 8:00 is in UTC, it begins at 9:00
		},
		{
			name: "monthly: to the 31st", ics: third("FREQ=MONTHLY"), target: Target{"20260330T090000", All}, change: Change{Time: at(t, "2026-03-31 09:00")},
			from: "2026-01-01", to: "2026-06-01",
			want: []string{"01-31 09:00-10:00 Rent", "03-31 09:00-10:00 Rent", "05-31 09:00-10:00 Rent"},
		},
		{
			name: "the last Friday of the month: another hour", ics: third("FREQ=MONTHLY;BYDAY=-1FR"), target: Target{"20260227T090000", All}, change: Change{Time: at(t, "2026-02-27 10:00")},
			from: "2026-01-01", to: "2026-04-01",
			want: []string{"01-30 10:00-11:00 Rent", "02-27 10:00-11:00 Rent", "03-27 10:00-11:00 Rent"},
		},
		{
			name: "the last Friday of the month: another day", ics: third("FREQ=MONTHLY;BYDAY=-1FR"), target: Target{"20260227T090000", All}, change: Change{Time: at(t, "2026-02-26 09:00")},
			err: ErrRule,
		},
		{
			name: "the last Friday of the month: another day, and another rule", ics: third("FREQ=MONTHLY;BYDAY=-1FR"), target: Target{"20260227T090000", All},
			change: Change{Time: at(t, "2026-02-26 09:00"), Repeat: &Repeat{Freq: Monthly}}, from: "2026-01-01", to: "2026-04-01",
			want: []string{"01-29 09:00-10:00 Rent", "03-29 09:00-10:00 Rent"},
		},
		{
			name: "a birthday was wrong", ics: birthday, target: Target{"20261224", All}, change: Change{Time: days(t, "2026-12-26", "2026-12-27")},
			want: []string{"12-26..12-27 Ana"}, lines: []string{"DTSTART;VALUE=DATE:20201226"},
		},
		{
			name: "a birthday gets an hour", ics: birthday, target: Target{"20261224", This}, change: Change{Time: at(t, "2026-12-24 19:00")},
			want: []string{"12-24 19:00-20:00 Ana"}, lines: []string{"RECURRENCE-ID;VALUE=DATE:20261224"},
		},
		{
			name: "all birthdays get an hour", ics: birthday, target: Target{"20261224", All}, change: Change{Time: at(t, "2026-12-24 19:00")},
			want: []string{"12-24 19:00-20:00 Ana"}, lines: []string{"DTSTART;TZID=Europe/Zagreb:20201224T190000"},
		},
		{
			name: "a single one begins to repeat", ics: ics(run()), change: Change{Repeat: &Repeat{Freq: Daily, Interval: 10, Count: 3}},
			want: []string{"12-01 09:00-10:00 Run", "12-11 09:00-10:00 Run", "12-21 09:00-10:00 Run"}, lines: []string{"RRULE:FREQ=DAILY;INTERVAL=10;COUNT=3"},
		},
		{
			name: "a single one moves and repeats", ics: ics(run()), change: Change{Time: at(t, "2026-12-03 20:00"), Repeat: &Repeat{Freq: Weekly, Until: until("2026-12-17")}},
			want: []string{"12-03 20:00-21:00 Run", "12-10 20:00-21:00 Run", "12-17 20:00-21:00 Run"},
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			e, err := Edit(tt.ics, tt.target, tt.change, editedAt)
			if !errors.Is(err, tt.err) {
				t.Fatalf("%v, want %v", err, tt.err)
			}
			if err != nil {
				return
			}
			if tt.from == "" {
				tt.from, tt.to = "2026-12-01", "2027-01-07"
			}
			if got := listed(t, tt.from, tt.to, e.ICS, e.Rest); !slices.Equal(got, tt.want) {
				t.Errorf("got\n%s\nwant\n%s\n%s%s", strings.Join(got, "\n"), strings.Join(tt.want, "\n"), e.ICS, e.Rest)
			}
			for _, line := range tt.lines {
				if !slices.Contains(unfold(slices.Concat(e.ICS, e.Rest)), line) {
					t.Errorf("no %q in\n%s%s", line, e.ICS, e.Rest)
				}
			}
			if e.Rest != nil && (!strings.Contains(string(e.Rest), "UID:"+e.RestUID) || strings.Contains(string(e.Rest), "UID:1@example.com") || strings.Contains(string(e.ICS), e.RestUID)) {
				t.Errorf("the UIDs are wrong:\n%s%s", e.ICS, e.Rest)
			}
		})
	}
}

func TestRemove(t *testing.T) {
	series := ics(vevent("DTSTART:20261201T080000Z", "DTEND:20261201T090000Z", "SUMMARY:Run", "RRULE:FREQ=WEEKLY;COUNT=4", "EXDATE:20261215T080000Z"),
		vevent("RECURRENCE-ID:20261222T080000Z", "DTSTART:20261223T080000Z", "SUMMARY:Late"))
	for _, tt := range []struct {
		target Target
		want   []string
		lines  []string
	}{
		{Target{"20261208T080000", This}, []string{"12-01 09:00-10:00 Run", "12-23 09:00-09:00 Late"}, []string{"EXDATE:20261215T080000Z", "EXDATE:20261208T080000Z"}},
		{Target{"20261222T080000", This}, []string{"12-01 09:00-10:00 Run", "12-08 09:00-10:00 Run"}, nil},
		{Target{"20261222T080000", Following}, []string{"12-01 09:00-10:00 Run", "12-08 09:00-10:00 Run"}, []string{"RRULE:FREQ=WEEKLY;UNTIL=20261221T235959Z"}},
		{Target{"20261201T080000", Following}, nil, nil},
		{Target{"20261208T080000", All}, nil, nil},
	} {
		left, err := Remove(series, tt.target, Person{}, editedAt)
		if err != nil {
			t.Fatalf("%v: %v", tt.target, err)
		}
		if got := listed(t, "2026-12-01", "2027-02-01", left); !slices.Equal(got, tt.want) || (left == nil) != (tt.want == nil) {
			t.Errorf("%v: got %q, want %q\n%s", tt.target, got, tt.want, left)
		}
		for _, line := range tt.lines {
			if !slices.Contains(unfold(left), line) {
				t.Errorf("%v: no %q in\n%s", tt.target, line, left)
			}
		}
	}

	// One after the other: with the last one nothing is left.
	left := series
	for _, id := range []string{"20261201T080000", "20261222T080000", "20261208T080000"} {
		if left == nil {
			t.Fatalf("gone before %s", id)
		}
		var err error
		if left, err = Remove(left, Target{id, This}, Person{}, editedAt); err != nil {
			t.Fatal(err)
		}
	}
	if left != nil {
		t.Errorf("left:\n%s", left)
	}
}

// TestSeriesAtRandom changes made-up series and compares what is listed with
// what should be, worked out from the list before the change.
func TestSeriesAtRandom(t *testing.T) {
	zagreb, newYork := zoneOf(t, "Europe/Zagreb"), zoneOf(t, "America/New_York")
	rnd := rand.New(rand.NewPCG(1, 2))
	pick := func(list ...string) string { return list[rnd.IntN(len(list))] }
	from := time.Date(2025, 12, 1, 0, 0, 0, 0, zagreb)
	to := from.AddDate(5, 0, 0)
	list := func(objects ...[]byte) []Occurrence {
		var events []store.CalendarEvent
		for _, o := range objects {
			if o != nil {
				events = append(events, store.CalendarEvent{ICS: o})
			}
		}
		l, skipped := List(events, from, to, zagreb)
		if skipped > 0 {
			t.Fatalf("cannot be read:\n%s", slices.Concat(objects...))
		}
		return l
	}
	text := func(o Occurrence) string {
		return fmt.Sprintf("%s %s %s", o.Start.Format("2006-01-02 15:04"), o.End.Sub(o.Start), o.Title)
	}
	texts := func(l []Occurrence) []string {
		var out []string
		for _, o := range l {
			out = append(out, text(o))
		}
		slices.Sort(out)
		return out
	}

	for round := range 400 {
		// A series of some months in 2026, in one of three ways to write times.
		start := time.Date(2026, time.Month(1+rnd.IntN(6)), 1+rnd.IntN(28), 7+rnd.IntN(12), 0, 0, 0, time.UTC)
		tz := pick(";TZID=Europe/Zagreb:", ";TZID=America/New_York:", "UTC")
		write := func(property string, wall time.Time) string {
			if tz == "UTC" {
				return property + ":" + wall.Format(dateTimeLayout) + "Z"
			}
			return property + tz + wall.Format(dateTimeLayout)
		}
		rule := "RRULE:FREQ=" + pick("DAILY", "WEEKLY", "WEEKLY;BYDAY=MO,TH,SA", "WEEKLY;BYDAY=SU,TU;WKST=SU") + ";INTERVAL=" + pick("1", "2", "3")
		rule += ";" + pick("COUNT=12", "COUNT=30", "UNTIL="+start.AddDate(0, 5, 3).Format(dateLayout)+"T225959Z")
		data := ics(vevent(write("DTSTART", start), write("DTEND", start.Add(90*time.Minute)), "SUMMARY:A", rule))
		before := list(data)
		// Some of them left out, and some changed.
		for range rnd.IntN(4) {
			if len(before) < 3 {
				break
			}
			o := before[rnd.IntN(len(before))]
			if rnd.IntN(2) == 0 {
				left, err := Remove(data, Target{o.ID, This}, Person{}, editedAt)
				if err != nil {
					t.Fatal(err)
				}
				data = left
			} else {
				e, err := Edit(data, Target{o.ID, This}, Change{Title: ptr("B"), Time: &Time{Start: o.Start.Add(26 * time.Hour), End: o.End.Add(27 * time.Hour), Zone: zagreb}}, editedAt)
				if err != nil {
					t.Fatal(err)
				}
				data = e.ICS
			}
			before = list(data)
		}
		if len(before) == 0 {
			continue
		}

		o := before[rnd.IntN(len(before))]
		scope := Scope(pick("this", "following", "all"))
		days, hours := rnd.IntN(9)-4, rnd.IntN(5)-2
		length := time.Duration(30+rnd.IntN(90)) * time.Minute
		moved := func(o Occurrence) Occurrence {
			o.Start = time.Date(o.Start.Year(), o.Start.Month(), o.Start.Day()+days, o.Start.Hour()+hours, 0, 0, 0, zagreb)
			o.End, o.Title = o.Start.Add(length), "C"
			return o
		}
		to := moved(o)
		ch := Change{Title: ptr("C"), Time: &Time{Start: to.Start, End: to.End, Zone: zagreb}}
		if o.Title == "B" && scope != This {
			continue // what the others are to do is not said by how far it moves
		}
		e, err := Edit(data, Target{o.ID, scope}, ch, editedAt)
		if err != nil {
			t.Fatalf("round %d: %v\n%s", round, err, data)
		}
		// The hours of the clock in Zagreb are those of the series, except
		// in the weeks in which only one of the two has summer time.
		sameClock := func(t time.Time) bool {
			ny := t.In(newYork)
			_, a := t.Zone()
			_, b := ny.Zone()
			_, a0 := o.Start.Zone()
			_, b0 := o.Start.In(newYork).Zone()
			return a-b == a0-b0 && a == a0
		}
		want := slices.Clone(before)
		skip := false
		for i, w := range want {
			if w.ID == o.ID || w.Title == "A" && (scope == All || scope == Following && w.ID > o.ID) {
				want[i] = moved(w)
				if tz != ";TZID=Europe/Zagreb:" && (!sameClock(w.Start) || !sameClock(want[i].Start)) {
					skip = true
				}
			}
		}
		if skip {
			continue
		}
		if got, want := texts(list(e.ICS, e.Rest)), texts(want); !slices.Equal(got, want) {
			t.Fatalf("round %d, %s of %s, %d days %d hours:\ngot\n%s\nwant\n%s\nfrom\n%s\nto\n%s%s", round, scope, o.ID, days, hours,
				strings.Join(got, "\n"), strings.Join(want, "\n"), data, e.ICS, e.Rest)
		}
		// What is taken away from here on is what was split off.
		if scope == Following {
			left, err := Remove(data, Target{o.ID, Following}, Person{}, editedAt)
			if err != nil {
				t.Fatal(err)
			}
			if got, want := texts(list(left)), texts(slices.DeleteFunc(slices.Clone(before), func(w Occurrence) bool { return w.ID >= o.ID })); !slices.Equal(got, want) {
				t.Fatalf("round %d, removed from %s on: got %q, want %q", round, o.ID, got, want)
			}
		}
	}
}

func TestDescribeRepeat(t *testing.T) {
	start := "DTSTART;TZID=Europe/Zagreb:20261222T090000" // a Tuesday
	for rule, want := range map[string]string{
		"FREQ=DAILY":                                    "daily 1 [] 0",
		"FREQ=DAILY;INTERVAL=3;COUNT=5":                 "daily 3 [] 5",
		"FREQ=DAILY;BYDAY=MO,TU,WE,TH,FR":               "weekly 1 [Monday Tuesday Wednesday Thursday Friday] 0",
		"FREQ=WEEKLY":                                   "weekly 1 [Tuesday] 0",
		"FREQ=WEEKLY;WKST=MO;INTERVAL=2;BYDAY=TU,TH":    "weekly 2 [Tuesday Thursday] 0",
		"FREQ=WEEKLY;UNTIL=20270131T225959Z":            "weekly 1 [Tuesday] 0 until 2027-01-31",
		"FREQ=WEEKLY;UNTIL=20270126T000000Z":            "weekly 1 [Tuesday] 0 until 2027-01-25",
		"FREQ=WEEKLY;UNTIL=20270126":                    "weekly 1 [Tuesday] 0 until 2027-01-26",
		"FREQ=MONTHLY":                                  "monthly 1 [] 0",
		"FREQ=MONTHLY;BYMONTHDAY=22":                    "monthly 1 [] 0",
		"FREQ=MONTHLY;BYMONTHDAY=-1":                    "other",
		"FREQ=MONTHLY;BYDAY=4TU":                        "other",
		"FREQ=YEARLY":                                   "yearly 1 [] 0",
		"FREQ=YEARLY;BYMONTH=12;BYMONTHDAY=22":          "yearly 1 [] 0",
		"FREQ=YEARLY;BYMONTHDAY=22":                     "other", // of every month
		"FREQ=WEEKLY;BYDAY=TU;BYHOUR=9,15":              "other",
		"FREQ=HOURLY;COUNT=3":                           "other",
		"FREQ=MONTHLY;BYDAY=MO,TU,WE,TH,FR;BYSETPOS=-1": "other",
	} {
		list, _ := List([]store.CalendarEvent{{ICS: ics(vevent(start, "RRULE:"+rule))}},
			time.Date(2026, 12, 22, 0, 0, 0, 0, time.UTC), time.Date(2027, 12, 31, 0, 0, 0, 0, time.UTC), zoneOf(t, "Europe/Zagreb"))
		if len(list) == 0 || list[0].Repeat == nil {
			t.Errorf("%s: not listed as a repeat", rule)
			continue
		}
		r := list[0].Repeat
		got := string(r.Freq)
		if r.Freq != OtherRule {
			got = fmt.Sprintf("%s %d %v %d", r.Freq, r.Interval, r.Days, r.Count)
			if !r.Until.IsZero() {
				got += " until " + r.Until.Format(time.DateOnly)
			}
		}
		if got != want {
			t.Errorf("%s: %s, want %s", rule, got, want)
		}
	}
	// Tuesday evening in New York is Wednesday here.
	list, _ := List([]store.CalendarEvent{{ICS: ics(vevent("DTSTART;TZID=America/New_York:20261222T200000", "RRULE:FREQ=WEEKLY"))}},
		editedAt, editedAt.AddDate(0, 0, 7), zoneOf(t, "Europe/Zagreb"))
	if len(list) != 1 || list[0].Repeat.Freq != OtherRule || list[0].ID != "20261222T200000" {
		t.Errorf("from New York: %+v", list)
	}
}

// The description of a zone, read under a name nobody knows, gives the same
// times as the zone itself.
func TestDescribeZone(t *testing.T) {
	for _, name := range []string{"Europe/Zagreb", "America/New_York", "Australia/Sydney", "America/Santiago", "Asia/Kolkata", "Africa/Casablanca", "Europe/Dublin", "Asia/Tehran", "Europe/Istanbul"} {
		loc := zoneOf(t, name)
		for _, start := range []time.Time{time.Date(2015, 5, 5, 10, 0, 0, 0, time.UTC), time.Date(2026, 12, 21, 10, 0, 0, 0, time.UTC)} {
			lines := describe(nil, clock{zone: zone{loc: loc}, id: name}, start, time.Time{})
			text := strings.Replace(strings.Join(lines, "\r\n"), "TZID:"+name, "TZID:Nowhere", 1)
			d := ics(text, vevent("DTSTART;TZID=Nowhere:"+start.Format(dateTimeLayout)))
			obj, err := parse(d)
			if err != nil {
				t.Fatal(err)
			}
			for at := start; at.Before(start.AddDate(9, 0, 0)); at = at.Add(61 * time.Hour) {
				if got, want := obj.main.zone.wall(at, time.UTC), asWall(at.In(loc)); !got.Equal(want) {
					t.Errorf("%s from %d: %v is %v, want %v\n%s", name, start.Year(), at, got, want, text)
					break
				}
			}
			if (name == "Europe/Zagreb" || name == "America/New_York") && len(lines) != 17 {
				t.Errorf("%s takes %d lines:\n%s", name, len(lines), text)
			}
		}
	}
}
