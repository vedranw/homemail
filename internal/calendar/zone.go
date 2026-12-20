package calendar

import (
	"strconv"
	"strings"
	"time"

	ical "github.com/emersion/go-ical"
	"github.com/teambition/rrule-go"
)

// Times in an event are what a clock on the wall shows: 9:00 in Zagreb, 9:00
// wherever the reader is, or in UTC. A meeting every Monday at 9:00 stays at
// 9:00 when summer time begins, so repeats are counted in wall time, and
// each is turned into a moment after. A wall time is kept in a time.Time
// whose UTC fields are what the clock shows.

// zone says which moment a wall time is.
type zone struct {
	// loc is a time zone known by name, such as Europe/Zagreb.
	loc *time.Location
	// rules is one described in the calendar object itself (VTIMEZONE),
	// used when its name is not a known one: Outlook writes "Central
	// European Standard Time", and others make up names.
	rules []zoneRule
	// Neither: a floating time, in the zone of whoever reads it.
}

// zoneRule is the beginning of winter or summer time, one of those that
// make up a VTIMEZONE.
type zoneRule struct {
	start    time.Time      // wall time, the first time it began
	repeat   *rrule.ROption // when it begins again, or nil
	from, to time.Duration  // ahead of UTC before and after
}

func (z zone) floating() bool { return z.loc == nil && z.rules == nil }

// at returns the moment the wall time is. reader is the zone for floating
// ones.
func (z zone) at(wall time.Time, reader *time.Location) time.Time {
	if z.rules != nil {
		offset := z.offset(func(r zoneRule) time.Time { return wall })
		return wall.Add(-offset)
	}
	loc := z.loc
	if loc == nil {
		loc = reader
	}
	y, m, d := wall.Date()
	return time.Date(y, m, d, wall.Hour(), wall.Minute(), wall.Second(), 0, loc)
}

// wall returns what a clock in the zone shows at the moment.
func (z zone) wall(t time.Time, reader *time.Location) time.Time {
	if z.rules != nil {
		// Each rule began by the clock that was right before it.
		offset := z.offset(func(r zoneRule) time.Time { return t.UTC().Add(r.from) })
		return t.UTC().Add(offset)
	}
	loc := z.loc
	if loc == nil {
		loc = reader
	}
	return asWall(t.In(loc))
}

// offset is how far ahead of UTC the zone is, by the rule that began last
// before the time of until.
func (z zone) offset(until func(zoneRule) time.Time) time.Duration {
	var last time.Time
	offset := z.rules[0].from // before any of them began
	for _, r := range z.rules {
		if begin, ok := r.lastBefore(until(r)); ok && (last.IsZero() || begin.After(last)) {
			last, offset = begin, r.to
		}
	}
	return offset
}

// lastBefore returns the last time the rule began, at wall or before.
func (r zoneRule) lastBefore(wall time.Time) (time.Time, bool) {
	if r.start.After(wall) {
		return time.Time{}, false
	}
	last := r.start
	if r.repeat != nil {
		eachRepeat(r.start, *r.repeat, func(t time.Time) bool {
			if t.After(wall) {
				return false
			}
			last = t
			return true
		})
	}
	return last, true
}

// asWall drops the zone of t and keeps what its clock shows.
func asWall(t time.Time) time.Time {
	y, m, d := t.Date()
	return time.Date(y, m, d, t.Hour(), t.Minute(), t.Second(), 0, time.UTC)
}

// zones finds the time zones the times of one calendar object name.
type zones map[string]zone

// readZones reads the descriptions (VTIMEZONE) in the object.
func readZones(cal *ical.Calendar) zones {
	zs := zones{}
	for _, c := range cal.Children {
		if c.Name != ical.CompTimezone {
			continue
		}
		id := value(c.Props, "TZID")
		var z zone
		for _, rule := range c.Children { // STANDARD and DAYLIGHT
			start, err := time.Parse(dateTimeLayout, value(rule.Props, "DTSTART"))
			from, ok1 := parseOffset(value(rule.Props, "TZOFFSETFROM"))
			to, ok2 := parseOffset(value(rule.Props, "TZOFFSETTO"))
			if err != nil || !ok1 || !ok2 {
				continue
			}
			// Outlook begins its rules in 1601. The library that repeats them
			// counts in a time.Duration, which holds 292 years and no more.
			if y := start.Year(); y < 1900 {
				start = start.AddDate(1900-y, 0, 0)
			}
			r := zoneRule{start: start, from: from, to: to}
			if s := value(rule.Props, "RRULE"); s != "" {
				r.repeat = parseRepeat(s, func(t time.Time) time.Time { return t.Add(from) })
			}
			z.rules = append(z.rules, r)
		}
		if id != "" && z.rules != nil {
			zs[id] = z
		}
	}
	return zs
}

// named returns the zone a TZID means: the one known by that name, else the
// one described in the object, else none (floating).
func (zs zones) named(id string) zone {
	// "Local" is how Go calls the server's own zone; no calendar means it.
	if id != "" && id != "Local" {
		if loc, err := time.LoadLocation(id); err == nil {
			return zone{loc: loc}
		}
	}
	return zs[id]
}

// parseOffset reads "+0100", or "-053000" with seconds.
func parseOffset(s string) (time.Duration, bool) {
	s = strings.TrimSpace(s)
	if len(s) != 5 && len(s) != 7 || s[0] != '+' && s[0] != '-' {
		return 0, false
	}
	digits := s[1:] + "00"
	var n [3]int
	for i := range n {
		v, err := strconv.Atoi(digits[2*i : 2*i+2])
		if err != nil || v < 0 || v > 59 {
			return 0, false
		}
		n[i] = v
	}
	d := time.Duration(n[0])*time.Hour + time.Duration(n[1])*time.Minute + time.Duration(n[2])*time.Second
	if s[0] == '-' {
		d = -d
	}
	return d, true
}
