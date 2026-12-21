package calendar

import (
	"slices"
	"strconv"
	"strings"
	"time"
)

// A repeating event is one VEVENT with a rule, days left out (EXDATE) and
// days added (RDATE), and one more VEVENT for each occurrence that differs,
// which names the time it replaces (RECURRENCE-ID). Changing one occurrence
// writes such a VEVENT; changing the following ones ends the series before
// them and begins a new one.

// draft is an event being changed: its text, and what it says.
type draft struct {
	head, tail []string // the lines before and after the events
	main       part
	changed    []part
}

// part is one VEVENT.
type part struct {
	lines  []string
	*event // as it was read; changes of the lines do not show in it
}

// occurrence is one time an event takes place.
type occurrence struct {
	wall    time.Time // when it begins, or would if it had not been changed
	changed *part     // nil if it was not
}

// open reads an event to change it. Its errors are ErrGuests and
// ErrNotEditable.
func open(ics []byte) (*draft, error) {
	obj, err := parse(ics)
	if err != nil {
		return nil, ErrNotEditable
	}
	d := &draft{}
	var events [][]string
	inside := false
	for _, line := range unfold(ics) {
		switch {
		case isLine(line, "BEGIN:VEVENT"):
			inside = true
			events = append(events, []string{line})
		case inside:
			events[len(events)-1] = append(events[len(events)-1], line)
			inside = !isLine(line, "END:VEVENT")
		case d.tail != nil || isLine(line, "END:VCALENDAR"):
			d.tail = append(d.tail, line)
		default:
			d.head = append(d.head, line)
		}
	}
	if len(events) != len(obj.written) {
		return nil, ErrNotEditable
	}
	for i, e := range obj.written {
		p := part{lines: events[i], event: e}
		switch {
		case !p.known():
			return nil, ErrNotEditable
		case e.replaces != nil:
			d.changed = append(d.changed, p)
		case d.main.event != nil:
			return nil, ErrNotEditable
		default:
			d.main = p
		}
	}
	if d.main.event == nil {
		return nil, ErrNotEditable
	}
	for _, e := range obj.written {
		if e.guests {
			return nil, ErrGuests
		}
	}
	return d, nil
}

// known says whether how the event repeats is written in a way this package
// understands.
func (p part) known() bool {
	rules := 0
	for i := range eventLines(p.lines) {
		line := p.lines[i]
		switch name(line) {
		case "RRULE":
			rules++
		case "EXRULE":
			return false
		case "RDATE":
			if _, dates, _ := strings.Cut(line, ":"); strings.Contains(dates, "/") {
				return false // a period, with a length of its own
			}
		case "RECURRENCE-ID":
			if strings.Contains(strings.ToUpper(line), ";RANGE=") {
				return false // for this occurrence and all after it
			}
		}
	}
	return rules == 0 || rules == 1 && p.repeat != nil
}

func (d *draft) ics() []byte {
	lines := slices.Concat(d.head, d.main.lines)
	for _, p := range d.changed {
		lines = append(lines, p.lines...)
	}
	return fold(append(lines, d.tail...))
}

func (d *draft) object() object {
	o := object{main: d.main.event, written: []*event{d.main.event}}
	for _, p := range d.changed {
		o.changed = append(o.changed, p.event)
		o.written = append(o.written, p.event)
	}
	return o
}

// find returns the occurrence with this ID.
func (d *draft) find(id string) (occurrence, error) {
	wall, err := time.Parse(dateTimeLayout, id)
	if d.main.allDay {
		wall, err = time.Parse(dateLayout, id)
	}
	if err != nil {
		return occurrence{}, ErrOccurrence
	}
	for i := range d.changed {
		if p := &d.changed[i]; d.main.wallOf(*p.replaces).Equal(wall) {
			if p.status == "CANCELLED" {
				return occurrence{}, ErrOccurrence
			}
			return occurrence{wall: wall, changed: p}, nil
		}
	}
	if !d.object().regular(wall) || !d.main.which(wall)[wall] {
		return occurrence{}, ErrOccurrence
	}
	return occurrence{wall: wall}, nil
}

// own is the zone the event's times are written in, under the name they have
// it.
func (e *event) own() clock { return clock{zone: e.zone, id: e.startID} }

// writeOwn writes one of the event's times as its beginning is written.
func (e *event) writeOwn(property string, wall time.Time) string {
	if e.allDay {
		return writeDate(property, wall)
	}
	return e.own().writeWall(property, wall)
}

// beginAt returns the event as it is when it begins at wall.
func (p part) beginAt(wall time.Time) part {
	e := *p.event
	e.start = wall
	lines := set(p.lines, "DTSTART", e.writeOwn("DTSTART", wall))
	if e.end != nil {
		end := *e.end
		if e.allDay {
			end.wall = wall.Add(e.length)
			lines = set(lines, "DTEND", writeDate("DTEND", end.wall))
		} else {
			// A floating time is as far from the beginning for every reader.
			begins := e.zone.at(wall, time.UTC)
			end.wall = end.zone.wall(begins.Add(e.length), time.UTC)
			lines = set(lines, "DTEND", clock{zone: end.zone, id: e.endID}.write("DTEND", begins.Add(e.length), time.UTC))
		}
		e.end = &end
	}
	return part{lines: lines, event: &e}
}

// alone returns the event without its repeats.
func (p part) alone() part {
	e := *p.event
	e.repeat, e.rule, e.extra, e.except, e.replaces = nil, "", nil, nil, nil
	lines := p.lines
	for _, property := range []string{"RRULE", "RDATE", "EXDATE", "RECURRENCE-ID"} {
		lines = set(lines, property)
	}
	return part{lines: lines, event: &e}
}

// changeOne changes one occurrence of a repeating event.
func (d *draft) changeOne(occ occurrence, ch Change, now time.Time) error {
	p := occ.changed
	if p == nil {
		one := d.main.alone().beginAt(occ.wall)
		one.replaces = &when{wall: occ.wall, zone: d.main.zone, date: d.main.allDay}
		one.lines = set(one.lines, "RECURRENCE-ID", d.main.writeOwn("RECURRENCE-ID", occ.wall))
		d.changed = append(d.changed, one)
		p = &d.changed[len(d.changed)-1]
	}
	p.edit(ch, now)
	if ch.Time != nil {
		return d.describeZones()
	}
	return nil
}

// edit makes the change in this VEVENT alone.
func (p *part) edit(ch Change, now time.Time) {
	var start, end clock
	if ch.Time != nil {
		start, end = clocks(p.event, ch.Time.Zone)
	}
	p.lines = change(p.lines, ch, start, end, now)
}

// leaveOut takes one occurrence out of a repeating event.
func (d *draft) leaveOut(occ occurrence, now time.Time) {
	if p := occ.changed; p != nil {
		d.changed = slices.DeleteFunc(d.changed, func(c part) bool { return c.event == p.event })
	}
	var out []string
	for i := range eventLines(d.main.lines) {
		if line := d.main.lines[i]; name(line) == "EXDATE" {
			out = append(out, line)
		}
	}
	d.main.lines = set(d.main.lines, "EXDATE", append(out, d.main.writeOwn("EXDATE", occ.wall))...)
	d.main.lines = touch(d.main.lines, now)
}

// setTimes writes the days left out (EXDATE) or added (RDATE), each on a
// line of its own.
func (p *part) setTimes(property string, times []when) {
	lines := make([]string, len(times))
	for i, w := range times {
		if w.date {
			lines[i] = writeDate(property, w.wall)
		} else {
			lines[i] = p.writeOwn(property, p.wallOf(w))
		}
	}
	p.lines = set(p.lines, property, lines...)
}

// split ends the series before an occurrence, which must not be the first,
// and returns a new one, with a new UID, that begins with it and has all that
// was changed after it.
func (d *draft) split(occ occurrence, now time.Time) (uid string, rest *draft, err error) {
	e, at := d.main.event, occ.wall
	before := func(w when) bool { return e.wallOf(w).Before(at) }
	since := func(w when) bool { return !before(w) }

	uid = newUID()
	next := d.main
	begin, r := at, rule(nil)
	if e.repeat != nil {
		last, after, n, ok := e.around(at)
		if !ok {
			return "", nil, ErrNotEditable
		}
		r = parseRule(e.rule)
		if last.Equal(at) {
			n--
		} else {
			// It is one of the days added. The rule goes on with its own.
			begin = after
		}
		if e.repeat.Count > 0 {
			r = r.with("COUNT", strconv.Itoa(max(e.repeat.Count-n, 0)))
		}
		if begin.IsZero() || e.repeat.Count > 0 && n >= e.repeat.Count || !e.repeat.Until.IsZero() && begin.After(e.repeat.Until) {
			begin, r = at, nil
		}
	}
	next = next.beginAt(begin)
	next.lines = set(next.lines, "RRULE")
	if r != nil {
		next.lines = set(next.lines, "RRULE", "RRULE:"+r.String())
	}
	next.setTimes("EXDATE", slices.DeleteFunc(slices.Clone(e.except), before))
	next.setTimes("RDATE", slices.DeleteFunc(slices.Clone(e.extra), before))
	rest = &draft{head: slices.Clone(d.head), tail: d.tail, main: next}
	for _, p := range d.changed {
		if since(*p.replaces) {
			rest.changed = append(rest.changed, p)
		}
	}
	for _, p := range append([]*part{&rest.main}, pointers(rest.changed)...) {
		p.lines = set(p.lines, "UID", "UID:"+uid)
		p.lines = set(p.lines, "CREATED", "CREATED:"+utc(now))
		p.lines = set(p.lines, "SEQUENCE")
	}
	if rest, err = open(rest.ics()); err != nil {
		return "", nil, err
	}

	if e.repeat != nil {
		r := parseRule(e.rule).with("COUNT", "")
		if last, _, _, _ := e.around(at.Add(-time.Second)); dateOf(last).Equal(dateOf(at)) {
			// More than one a day: until just before this one.
			r = r.with("UNTIL", e.own().untilTime(at.Add(-time.Second)))
		} else {
			r = r.with("UNTIL", e.own().until(dateOf(at).Add(-oneDay), e.allDay))
		}
		d.main.lines = set(d.main.lines, "RRULE", "RRULE:"+r.String())
	}
	d.main.setTimes("EXDATE", slices.DeleteFunc(slices.Clone(e.except), since))
	d.main.setTimes("RDATE", slices.DeleteFunc(slices.Clone(e.extra), since))
	d.changed = slices.DeleteFunc(slices.Clone(d.changed), func(p part) bool { return since(*p.replaces) })
	d.main.lines = touch(d.main.lines, now)
	return uid, rest, nil
}

func pointers(parts []part) []*part {
	list := make([]*part, len(parts))
	for i := range parts {
		list[i] = &parts[i]
	}
	return list
}

// changeAll changes a whole event, of which the user has seen this
// occurrence. What was different in an occurrence before stays different.
func (d *draft) changeAll(occ occurrence, ch Change, now time.Time) error {
	if ch.Repeat != nil && ch.Repeat.Freq == Never {
		// What is left is the occurrence the user has seen.
		one := d.main.alone().beginAt(occ.wall)
		if occ.changed != nil {
			one = occ.changed.alone()
			one.lines = set(one.lines, "SEQUENCE", "SEQUENCE:"+strconv.Itoa(max(version(one.lines), version(d.main.lines))))
		}
		d.main, d.changed = one, nil
		ch.Repeat = nil
		occ = occurrence{wall: one.start}
	}

	old := d.object()
	series := old.repeats() || ch.Repeat != nil
	for i := range d.changed {
		p := &d.changed[i]
		text := Change{Title: ch.Title, Location: ch.Location, Description: ch.Description}
		if p != occ.changed {
			if p.summary != d.main.summary {
				text.Title = nil
			}
			if p.location != d.main.location {
				text.Location = nil
			}
			if p.description != d.main.description {
				text.Description = nil
			}
		}
		if text != (Change{}) {
			p.edit(text, now)
		}
	}
	moved := false
	if tm := ch.Time; tm != nil && series {
		var err error
		if moved, err = d.move(occ, *tm, ch.Repeat == nil, now); err != nil {
			return err
		}
		ch.Time = nil
	}
	d.main.edit(ch, now)
	if ch.Time != nil {
		return d.describeZones()
	}
	if ch.Repeat == nil && !moved {
		return nil
	}

	err := d.reopen()
	if err != nil {
		return err
	}
	if ch.Repeat != nil {
		d.main.lines = set(d.main.lines, "RRULE", "RRULE:"+ch.Repeat.write(d.main.allDay, d.main.own()).String())
		if err := d.reopen(); err != nil {
			return err
		}
		// A series begins on one of its own days.
		if first, ok := d.main.first(); !ok {
			return ErrNever
		} else if !first.Equal(d.main.start) {
			d.main = d.main.beginAt(first)
		}
	}
	d.forgetOthers()
	if err := d.describeZones(); err != nil {
		return err
	}
	if !d.object().takesPlace(time.Time{}) {
		return ErrNever
	}
	return nil
}

// reopen reads the event as it is written by now.
func (d *draft) reopen() error {
	again, err := open(d.ics())
	if err == nil {
		*d = *again
	}
	return err
}

// describeZones brings the descriptions of the zones up to date, after the
// times changed.
func (d *draft) describeZones() error {
	if err := d.reopen(); err != nil {
		return err
	}
	type use struct {
		clock
		start, end time.Time
	}
	var uses []use
	for _, p := range append([]part{d.main}, d.changed...) {
		if p.allDay {
			continue
		}
		start, end := p.moment(p.start, time.UTC)
		clocks := []clock{p.own()}
		if p.end != nil && p.endID != p.startID {
			clocks = append(clocks, clock{zone: p.end.zone, id: p.endID})
		}
		for _, c := range clocks {
			i := slices.IndexFunc(uses, func(u use) bool { return u.id == c.id })
			if i < 0 {
				uses = append(uses, use{c, start, end})
				continue
			}
			if start.Before(uses[i].start) {
				uses[i].start = start
			}
			if end.After(uses[i].end) {
				uses[i].end = end
			}
		}
	}
	for _, u := range uses {
		if d.object().repeats() {
			if describedFrom(d.head, u.id, u.zone.wall(u.start, time.UTC)) {
				continue
			}
			u.end = time.Time{}
		}
		d.head = describe(d.head, u.clock, u.start, u.end)
	}
	return nil
}

// move moves a series so that the occurrence the user has seen takes place at
// tm, and the others by as much. The rule moves along if it is to stay. moved
// is false if only the end is another.
//
// By as much is so many days and hours by the clock on the wall. In a series
// of every month or year, though, a new day is a new day of the month: from
// the 30th to the 2nd is a month and that day.
func (d *draft) move(occ occurrence, tm Time, withRule bool, now time.Time) (moved bool, err error) {
	old := d.main.event
	start, end := clocks(old, tm.Zone)
	here := start.zone // whose days and hours are counted
	if tm.AllDay {
		here = zone{loc: tm.Zone}
	}
	seen := func(e *event, wall time.Time) time.Time {
		if e.allDay {
			return wall
		}
		return here.wall(e.zone.at(wall, tm.Zone), tm.Zone)
	}
	to, length := dateOf(tm.Start), dateOf(tm.End).Sub(dateOf(tm.Start))
	if !tm.AllDay {
		to, length = here.wall(tm.Start, tm.Zone), tm.End.Sub(tm.Start)
	}
	from := seen(old, occ.wall)
	fromDay := dateOf(from)
	if p := occ.changed; p != nil {
		fromDay = dateOf(seen(p.event, p.start))
	}
	step := old.stepTo(fromDay, dateOf(to))
	place := func(wall time.Time, skip int) (time.Time, bool) {
		w := seen(old, wall)
		day, ok := step(dateOf(w), skip)
		switch {
		case tm.AllDay:
		case old.allDay:
			day = day.Add(clockOf(to))
		default:
			day = day.Add(clockOf(w) + clockOf(to) - clockOf(from))
		}
		return day, ok
	}
	begin, ok := place(old.start, 0)
	for skip := 1; !ok; skip++ {
		if skip > 50 {
			return false, ErrRule
		}
		begin, ok = place(old.start, skip) // its month has no such day
	}

	// The event as it will be.
	e := *old
	e.start, e.allDay, e.zone, e.startID = begin, tm.AllDay, start.zone, start.id
	at := func(wall time.Time) Time {
		if e.allDay {
			return Time{Start: wall, End: wall.Add(length), AllDay: true, Zone: tm.Zone}
		}
		t := e.zone.at(wall, tm.Zone)
		return Time{Start: t, End: t.Add(length), Zone: tm.Zone}
	}
	moved = !begin.Equal(old.start) || e.allDay != old.allDay || !e.allDay && e.startID != old.startID

	var changed []part
	for _, p := range d.changed {
		regular := old.wallOf(*p.replaces)
		wall, ok := place(regular, 0)
		if !ok {
			continue // a day there is not
		}
		if occ.changed != nil && p.event == occ.changed.event {
			p.edit(Change{Time: &tm}, now)
		} else if p.follows(old, regular) {
			t := at(wall)
			p.edit(Change{Time: &t}, now)
		}
		if moved {
			p.lines = set(p.lines, "RECURRENCE-ID", e.writeOwn("RECURRENCE-ID", wall))
		}
		changed = append(changed, p)
	}
	d.changed = changed

	d.main = part{lines: setTimes(d.main.lines, e.writeOwn("DTSTART", begin), at(begin), end), event: &e}
	if !moved {
		return false, nil
	}
	for property, times := range map[string][]when{"EXDATE": old.except, "RDATE": old.extra} {
		var list []when
		for _, w := range times {
			if w.date && !old.allDay { // the whole day, whatever the hour
				if day, ok := step(w.wall, 0); ok {
					list = append(list, when{wall: day, date: true})
				}
			} else if wall, ok := place(old.wallOf(w), 0); ok {
				list = append(list, when{wall: wall, zone: e.zone, date: e.allDay})
			}
		}
		d.main.setTimes(property, list)
	}
	if !withRule || old.repeat == nil {
		return true, nil
	}

	r, err := parseRule(old.rule).moved(old.start, begin)
	if err != nil {
		return false, err
	}
	hourly := r.get("FREQ") == "HOURLY"
	if hourly && e.allDay != old.allDay {
		return false, ErrRule
	}
	if until := old.repeat.Until; !until.IsZero() {
		if hourly {
			r = r.with("UNTIL", e.own().untilTime(until.Add(begin.Sub(old.start))))
		} else {
			last, next, n, ok := old.around(until)
			if !ok {
				return false, ErrRule
			}
			// On the same day still, unless there would be one more by then.
			day := dateOf(until)
			if n > 0 {
				if wall, _ := place(last, 0); dateOf(wall) != dateOf(last) || dateOf(next).Equal(day) {
					day = dateOf(wall)
				}
			}
			r = r.with("UNTIL", e.own().until(day, e.allDay))
		}
	}
	d.main.lines = set(d.main.lines, "RRULE", "RRULE:"+r.String())
	return true, nil
}

// follows says whether a changed occurrence is still at its regular time.
func (e *event) follows(main *event, regular time.Time) bool {
	if e.allDay != main.allDay || e.length != main.length {
		return false
	}
	if e.allDay {
		return e.start.Equal(regular)
	}
	return e.zone.at(e.start, time.UTC).Equal(main.zone.at(regular, time.UTC))
}

// stepTo returns the function that moves the days of the series, by as much
// as it is between two days, or skip repeats further. If there is no such
// day in a month, it is the last one, and ok is false.
func (e *event) stepTo(from, to time.Time) func(day time.Time, skip int) (moved time.Time, ok bool) {
	months := 0
	if e.repeat != nil && !from.Equal(to) && parseRule(e.rule).sameDay(e.start) {
		months = max(e.repeat.Interval, 1)
		if parseRule(e.rule).get("FREQ") == "YEARLY" {
			months *= 12
		}
	}
	if months == 0 {
		return func(day time.Time, skip int) (time.Time, bool) { return day.Add(to.Sub(from)), skip == 0 }
	}
	count := func(t time.Time) int { return t.Year()*12 + int(t.Month()) }
	by := count(to) - count(from)
	return func(day time.Time, skip int) (time.Time, bool) {
		month := time.Date(day.Year(), day.Month()+time.Month(by+skip*months), 1, 0, 0, 0, 0, time.UTC)
		last := month.AddDate(0, 1, -1)
		return month.AddDate(0, 0, min(to.Day(), last.Day())-1), to.Day() <= last.Day()
	}
}

// first returns the first time of the rule.
func (e *event) first() (first time.Time, ok bool) {
	eachRepeat(e.start, *e.repeat, func(t time.Time) bool {
		first, ok = t, true
		return false
	})
	return first, ok
}

// forgetOthers takes out the changed occurrences and the days left out that
// belong to none of the series any more.
func (d *draft) forgetOthers() {
	e := d.main.event
	var walls []time.Time
	for _, p := range d.changed {
		walls = append(walls, e.wallOf(*p.replaces))
	}
	for _, w := range e.except {
		walls = append(walls, e.wallOf(w))
	}
	found := e.which(walls...)
	d.changed = slices.DeleteFunc(d.changed, func(p part) bool { return !found[e.wallOf(*p.replaces)] })
	kept := slices.DeleteFunc(slices.Clone(e.except), func(w when) bool { return !w.date && !found[e.wallOf(w)] })
	if len(kept) < len(e.except) {
		d.main.setTimes("EXDATE", kept)
	}
}
