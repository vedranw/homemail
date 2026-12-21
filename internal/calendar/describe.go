package calendar

import (
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"
)

// RFC 5545 wants a description (VTIMEZONE) of every zone that an event
// names. The programs that know the zone by its name do without it, and most
// do.

// describe puts a description of the zone into the lines, in the place of
// one that may not be right: one that is from start to end, or for a series
// (end is zero) from start on for good.
//
// A zone we do not know by its name keeps the description it came with.
func describe(lines []string, c clock, start, end time.Time) []string {
	if c.zone.loc == nil || c.id == "" || c.id == "UTC" {
		return lines
	}
	lines = slices.Clone(lines)
	if first, last, ok := timezoneNamed(lines, c.id); ok {
		lines = slices.Delete(lines, first, last+1)
	}
	lines = append(lines, "BEGIN:VTIMEZONE", "TZID:"+c.id)
	if end.IsZero() {
		lines = append(lines, seasons(c.zone.loc, start)...)
	} else {
		first := seasonOf(start, c.zone.loc)
		lines = append(lines, first.write("")...)
		// Unless the end is in the same half of the year.
		if last := seasonOf(end, c.zone.loc); !last.began.Equal(first.began) {
			lines = append(lines, last.write("")...)
		}
	}
	return append(lines, "END:VTIMEZONE")
}

// describedFrom says whether the lines have a description of the zone that
// goes on for good, and begins early enough for this time on its clock.
func describedFrom(lines []string, id string, wall time.Time) bool {
	first, last, ok := timezoneNamed(lines, id)
	if !ok {
		return false
	}
	goesOn, begins := false, false
	for _, line := range lines[first:last] {
		_, v, _ := strings.Cut(line, ":")
		goesOn = goesOn || name(line) == "RRULE"
		begins = begins || name(line) == "DTSTART" && strings.TrimSpace(v) <= wall.Format(dateTimeLayout)
	}
	return goesOn && begins
}

// season is a time during which a zone is as far ahead of UTC: winter,
// summer, or since a country thought better of it.
type season struct {
	began    time.Time // zero: always
	from, to int       // seconds ahead of UTC before and since
	name     string
	summer   bool
}

func seasonOf(t time.Time, loc *time.Location) season {
	t = t.In(loc)
	s := season{summer: t.IsDST()}
	s.began, _ = t.ZoneBounds()
	s.name, s.to = t.Zone()
	s.from = s.to
	if !s.began.IsZero() {
		_, s.from = s.began.Add(-time.Second).Zone()
	}
	return s
}

// wall is when it began, by the clock that was right before.
func (s season) wall() time.Time {
	if s.began.IsZero() {
		return time.Date(1970, 1, 1, 0, 0, 0, 0, time.UTC)
	}
	return s.began.UTC().Add(time.Duration(s.from) * time.Second)
}

func (s season) write(repeat string) []string {
	kind := "STANDARD"
	if s.summer {
		kind = "DAYLIGHT"
	}
	lines := []string{"BEGIN:" + kind, "DTSTART:" + s.wall().Format(dateTimeLayout),
		"TZOFFSETFROM:" + formatOffset(s.from), "TZOFFSETTO:" + formatOffset(s.to), "TZNAME:" + s.name}
	if repeat != "" {
		lines = append(lines, "RRULE:"+repeat)
	}
	return append(lines, "END:"+kind)
}

// seasonYears is how far ahead the seasons of a zone are looked at.
const seasonYears = 10

// seasons describes the zone from start on. Where summer time begins and
// ends by the same rule every year, as nearly everywhere, it is given as
// that rule; else the seasons of the next years are, one by one.
func seasons(loc *time.Location, start time.Time) []string {
	list := []season{seasonOf(start, loc)}
	for next := start.In(loc); len(list) < 5*seasonYears; {
		_, end := next.ZoneBounds()
		if end.IsZero() || end.After(start.AddDate(seasonYears, 0, 0)) {
			break
		}
		next = end
		list = append(list, seasonOf(next, loc))
	}
	if len(list) == 1 {
		return list[0].write("")
	}
	var lines []string
	for half := range 2 {
		var same []season
		for i := half; i < len(list); i += 2 {
			same = append(same, list[i])
		}
		repeat, ok := yearlyRule(same)
		if !ok {
			lines = nil
			for _, s := range list {
				lines = append(lines, s.write("")...)
			}
			return lines
		}
		lines = append(lines, same[0].write(repeat)...)
	}
	return lines
}

// yearlyRule returns the rule by which these seasons begin, such as "on the
// last Sunday of March", if there is one.
func yearlyRule(list []season) (string, bool) {
	first := list[0]
	if len(list) < 3 || first.began.IsZero() {
		return "", false
	}
	begins := first.wall()
	for i, s := range list {
		w := s.wall()
		if s.from != first.from || s.to != first.to || s.name != first.name || w.Year() != begins.Year()+i ||
			w.Month() != begins.Month() || w.Weekday() != begins.Weekday() || clockOf(w) != clockOf(begins) {
			return "", false
		}
	}
	every := func(is func(time.Time) bool) bool {
		return !slices.ContainsFunc(list, func(s season) bool { return !is(s.wall()) })
	}
	nth := 0
	if every(func(w time.Time) bool { return w.AddDate(0, 0, 7).Month() != w.Month() }) {
		nth = -1
	} else if n := (begins.Day() + 6) / 7; every(func(w time.Time) bool { return (w.Day()+6)/7 == n }) {
		nth = n
	} else {
		return "", false
	}
	return fmt.Sprintf("FREQ=YEARLY;BYMONTH=%d;BYDAY=%s%s", begins.Month(), strconv.Itoa(nth), weekdays[begins.Weekday()]), true
}

// timezoneNamed returns the first and the last line of the description of
// this zone.
func timezoneNamed(lines []string, id string) (first, last int, ok bool) {
	named := false
	for i, line := range lines {
		switch {
		case isLine(line, "BEGIN:VTIMEZONE"):
			first, named = i, false
		case name(line) == "TZID":
			_, v, _ := strings.Cut(line, ":")
			named = strings.TrimSpace(v) == id
		case isLine(line, "END:VTIMEZONE") && named:
			return first, i, true
		}
	}
	return 0, 0, false
}

// formatOffset writes seconds ahead of UTC as "+0100".
func formatOffset(seconds int) string {
	sign := '+'
	if seconds < 0 {
		sign, seconds = '-', -seconds
	}
	s := fmt.Sprintf("%c%02d%02d", sign, seconds/3600, seconds/60%60)
	if seconds%60 != 0 {
		s += fmt.Sprintf("%02d", seconds%60)
	}
	return s
}
