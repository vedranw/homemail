package calendar

import (
	"slices"
	"strconv"
	"strings"
	"time"
)

// Repeat says how an event repeats, as far as this package can put it into
// a form: every so many days, weeks, months or years. The rules of calendars
// (RRULE) can say more, such as "the last Friday of the month".
type Repeat struct {
	Freq     Freq
	Interval int            // every so many of them; 0 is 1
	Days     []time.Weekday // of a week, if Weekly; none is the day it begins on
	// When it ends: at most one of the two, or neither for never.
	Until time.Time // the last day; only its date counts
	Count int       // after so many times
}

// Freq is what an event repeats every so many of.
type Freq string

const (
	Daily   Freq = "daily"
	Weekly  Freq = "weekly"
	Monthly Freq = "monthly"
	Yearly  Freq = "yearly"
	Never   Freq = "never" // in a Change: do not repeat any more
	// OtherRule is one that a Repeat cannot say. No Change has it.
	OtherRule Freq = "other"
)

const oneDay = 24 * time.Hour

// weekdays are the names of the days in a rule, by time.Weekday.
var weekdays = []string{"SU", "MO", "TU", "WE", "TH", "FR", "SA"}

// dateOf returns midnight of the day of t.
func dateOf(t time.Time) time.Time {
	y, m, d := t.Date()
	return time.Date(y, m, d, 0, 0, 0, 0, time.UTC)
}

// clockOf returns how long after midnight t is.
func clockOf(t time.Time) time.Duration { return asWall(t).Sub(dateOf(t)) }

// rule is a repeat rule, part by part ("FREQ=WEEKLY"), in the order they are
// written.
type rule []string

func parseRule(s string) rule {
	var r rule
	for part := range strings.SplitSeq(strings.ToUpper(s), ";") {
		if part = strings.TrimSpace(part); part != "" {
			r = append(r, part)
		}
	}
	return r
}

func (r rule) String() string { return strings.Join(r, ";") }

func (r rule) get(key string) string {
	for _, part := range r {
		if v, ok := strings.CutPrefix(part, key+"="); ok {
			return v
		}
	}
	return ""
}

// with returns the rule with this part. "" takes it away.
func (r rule) with(key, value string) rule {
	i := slices.IndexFunc(r, func(part string) bool { return strings.HasPrefix(part, key+"=") })
	r = slices.Clone(r)
	switch {
	case i < 0 && value != "":
		r = append(r, key+"="+value)
	case i >= 0 && value != "":
		r[i] = key + "=" + value
	case i >= 0:
		r = slices.Delete(r, i, i+1)
	}
	return r
}

// only says whether the rule has none of the parts that choose days and
// hours (BYDAY and the like) but these.
func (r rule) only(keys ...string) bool {
	for _, part := range r {
		key, _, _ := strings.Cut(part, "=")
		if strings.HasPrefix(key, "BY") && !slices.Contains(keys, key) {
			return false
		}
	}
	return true
}

// days returns the days of the week in BYDAY, or false if there is more in
// it, such as the first Monday (1MO).
func (r rule) days() ([]time.Weekday, bool) {
	var days []time.Weekday
	if r.get("BYDAY") == "" {
		return nil, true
	}
	for s := range strings.SplitSeq(r.get("BYDAY"), ",") {
		i := slices.Index(weekdays, strings.TrimPrefix(strings.TrimSpace(s), "+"))
		if i < 0 {
			return nil, false
		}
		days = append(days, time.Weekday(i))
	}
	return days, true
}

func writeDays(days []time.Weekday) string {
	names := make([]string, len(days))
	for i, d := range days {
		names[i] = weekdays[d]
	}
	return strings.Join(names, ",")
}

// sameDay says whether the rule is every month, or every year, on the day it
// begins on, whether it says so or not.
func (r rule) sameDay(start time.Time) bool {
	day, month := r.get("BYMONTHDAY"), r.get("BYMONTH")
	switch r.get("FREQ") {
	case "MONTHLY":
		return r.only("BYMONTHDAY") && (day == "" || day == strconv.Itoa(start.Day()))
	case "YEARLY":
		return r.only("BYMONTH", "BYMONTHDAY") && (month == "" && day == "" ||
			month == strconv.Itoa(int(start.Month())) && (day == "" || day == strconv.Itoa(start.Day())))
	}
	return false
}

// describeRepeat returns how the event repeats, or nil if it does not.
func (e *event) describeRepeat() *Repeat {
	if e.repeat == nil {
		if len(e.extra) > 0 {
			return &Repeat{Freq: OtherRule} // on days named one by one
		}
		return nil
	}
	r := parseRule(e.rule)
	days, plain := r.days()
	rep := &Repeat{Freq: Freq(strings.ToLower(r.get("FREQ"))), Interval: max(e.repeat.Interval, 1), Count: e.repeat.Count}
	switch rep.Freq {
	case Daily:
		plain = plain && r.only("BYDAY") && (days == nil || rep.Interval == 1)
		if days != nil { // every day that is a Monday is every Monday
			rep.Freq, rep.Days = Weekly, days
		}
	case Weekly:
		plain = plain && r.only("BYDAY")
		rep.Days = days
		if days == nil {
			rep.Days = []time.Weekday{e.start.Weekday()}
		}
	default:
		plain = r.sameDay(e.start)
	}
	if !plain {
		return &Repeat{Freq: OtherRule}
	}
	if until := e.repeat.Until; !until.IsZero() {
		rep.Until = dateOf(until)
		if clockOf(until) < clockOf(e.start) {
			rep.Until = rep.Until.Add(-oneDay) // too early for one on that day
		}
	}
	return rep
}

// write returns the rule for an event whose times are written like this.
func (rep *Repeat) write(allDay bool, c clock) rule {
	r := rule{"FREQ=" + strings.ToUpper(string(rep.Freq))}
	if rep.Interval > 1 {
		r = r.with("INTERVAL", strconv.Itoa(rep.Interval))
	}
	if rep.Freq == Weekly && len(rep.Days) > 0 {
		days := slices.Clone(rep.Days)
		slices.SortFunc(days, func(a, b time.Weekday) int { return int(a+6)%7 - int(b+6)%7 }) // from Monday on
		r = r.with("BYDAY", writeDays(slices.Compact(days)))
	}
	switch {
	case !rep.Until.IsZero():
		r = r.with("UNTIL", c.until(rep.Until, allDay))
	case rep.Count > 0:
		r = r.with("COUNT", strconv.Itoa(rep.Count))
	}
	return r
}

// until writes the last day of a rule: as a day for an all-day event, else
// as its last second, in UTC unless the event has no zone.
func (c clock) until(day time.Time, allDay bool) string {
	if allDay {
		return day.Format(dateLayout)
	}
	return c.untilTime(dateOf(day).Add(oneDay - time.Second))
}

func (c clock) untilTime(wall time.Time) string {
	if c.zone.floating() {
		return wall.Format(dateTimeLayout)
	}
	return utc(c.zone.at(wall, time.UTC))
}

// moved returns the rule for a series that began at old and now begins at
// start, both by the clock on the wall. ErrRule: it cannot be told what the
// rule should be, such as when the last Friday of the month moves by a day.
func (r rule) moved(old, start time.Time) (rule, error) {
	if clockOf(old) != clockOf(start) && (r.get("BYHOUR") != "" || r.get("BYMINUTE") != "" || r.get("BYSECOND") != "") {
		return nil, ErrRule
	}
	by := int(dateOf(start).Sub(dateOf(old)) / oneDay)
	if by == 0 {
		return r, nil
	}
	switch freq := r.get("FREQ"); freq {
	case "DAILY", "WEEKLY":
		days, ok := r.days()
		if !ok || !r.only("BYDAY") {
			return nil, ErrRule
		}
		if days == nil {
			return r, nil
		}
		move := func(d time.Weekday) time.Weekday { return time.Weekday(((int(d)+by)%7 + 7) % 7) }
		for i := range days {
			days[i] = move(days[i])
		}
		r = r.with("BYDAY", writeDays(days))
		if freq == "WEEKLY" && (r.get("INTERVAL") != "" || r.get("WKST") != "") {
			// The week moves along: Monday and Friday every other week must
			// not end up in two different ones.
			first := time.Monday
			if i := slices.Index(weekdays, r.get("WKST")); i >= 0 {
				first = time.Weekday(i)
			}
			r = r.with("WKST", weekdays[move(first)])
		}
		return r, nil
	case "MONTHLY", "YEARLY":
		if !r.sameDay(old) {
			return nil, ErrRule
		}
		if r.get("BYMONTHDAY") != "" {
			r = r.with("BYMONTHDAY", strconv.Itoa(start.Day()))
		}
		if r.get("BYMONTH") != "" {
			r = r.with("BYMONTH", strconv.Itoa(int(start.Month())))
		}
		return r, nil
	}
	if !r.only() {
		return nil, ErrRule
	}
	return r, nil
}

// around returns the last time of the rule until wall, and the first after
// it, as if the rule had no end. Each is zero if there is none. n is how many
// there are until wall. ok is false if there are too many to look at.
func (e *event) around(wall time.Time) (last, next time.Time, n int, ok bool) {
	endless := *e.repeat
	endless.Until, endless.Count = time.Time{}, 0
	ok = eachRepeat(e.start, endless, func(t time.Time) bool {
		if t.After(wall) {
			next = t
			return false
		}
		last = t
		n++
		return true
	})
	return last, next, n, ok
}

// which says which of these times the event takes place at, or would if it
// had not been left out or changed.
func (e *event) which(walls ...time.Time) map[time.Time]bool {
	found := map[time.Time]bool{}
	if len(walls) == 0 {
		return found
	}
	wanted := map[time.Time]bool{}
	for _, w := range walls {
		wanted[w] = true
	}
	last := slices.MaxFunc(walls, time.Time.Compare)
	look := func(t time.Time) {
		if wanted[t] {
			found[t] = true
		}
	}
	for _, w := range e.extra {
		look(e.wallOf(w))
	}
	if e.repeat == nil {
		look(e.start)
		return found
	}
	eachRepeat(e.start, *e.repeat, func(t time.Time) bool {
		look(t)
		return t.Before(last)
	})
	return found
}

// takesPlace says whether the event takes place at all, or before some time
// (by its own clock) if that is not zero.
func (o object) takesPlace(before time.Time) bool {
	e := o.main
	early := func(wall time.Time) bool { return before.IsZero() || wall.Before(before) }
	for _, c := range o.changed {
		if c.status != "CANCELLED" && early(e.wallOf(*c.replaces)) {
			return true
		}
	}
	for _, w := range e.extra {
		if wall := e.wallOf(w); early(wall) && o.regular(wall) {
			return true
		}
	}
	if e.repeat == nil {
		return early(e.start) && o.regular(e.start)
	}
	found := false
	eachRepeat(e.start, *e.repeat, func(t time.Time) bool {
		found = early(t) && o.regular(t)
		return early(t) && !found
	})
	return found
}

// id names the occurrence that begins at wall, or would if it had not been
// changed.
func (e *event) id(wall time.Time) string {
	if e.allDay {
		return wall.Format(dateLayout)
	}
	return wall.Format(dateTimeLayout)
}
