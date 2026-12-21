package calendar

import (
	"crypto/rand"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// Changing an event is done line by line on its text, as the server sent
// it: only the lines of what was changed are written anew. Everything else
// in it stays as it was, also what this package knows nothing about, such
// as reminders and the link to a video call.

// Why an event cannot be changed here.
var (
	ErrRepeats = errors.New("repeating events cannot be changed yet")
	// An event with guests is not only the user's: the server sends every
	// guest an e-mail about a change.
	ErrGuests = errors.New("events with guests cannot be changed yet")
	// ErrNotEditable is for one that is not as an event should be.
	ErrNotEditable = errors.New("this event cannot be changed")
)

// Change is what to change in an event. What is nil stays as it is.
type Change struct {
	Title       *string
	Location    *string
	Description *string // plain text
	Time        *Time
}

// Time is when an event takes place.
type Time struct {
	// For an all-day event only the dates count, and End is the day after
	// the last one.
	Start, End time.Time
	AllDay     bool
	// Zone is where the user is. The event's times are written in it, unless
	// they were in another zone before.
	Zone *time.Location
}

// NewEvent returns a new event with this in it, which must have a Time, and
// its UID, which no other event in the world has.
func NewEvent(ch Change, now time.Time) (uid string, ics []byte) {
	uid = newUID()
	lines := []string{
		"BEGIN:VCALENDAR",
		"VERSION:2.0",
		"PRODID:-//HomeMail//HomeMail//EN",
		"BEGIN:VEVENT",
		"UID:" + uid,
		"CREATED:" + utc(now),
		"END:VEVENT",
		"END:VCALENDAR",
	}
	here := clock{zone: zone{loc: ch.Time.Zone}, id: ch.Time.Zone.String()}
	return uid, fold(change(lines, ch, here, here, now))
}

// newUID makes a random UUID (version 4), as RFC 7986 asks for.
func newUID() string {
	var b [16]byte
	_, _ = rand.Read(b[:]) // never fails
	b[6] = b[6]&0x0f | 0x40
	b[8] = b[8]&0x3f | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[:4], b[4:6], b[6:8], b[8:10], b[10:])
}

// Edit returns the event with the change made. Its errors are ErrRepeats,
// ErrGuests and ErrNotEditable.
func Edit(ics []byte, ch Change, now time.Time) (edited []byte, err error) {
	defer guard(&err)
	obj, err := editable(ics)
	if err != nil {
		return nil, err
	}
	var start, end clock
	if ch.Time != nil {
		start, end = clocks(obj.main, ch.Time.Zone)
	}
	return fold(nextVersion(change(unfold(ics), ch, start, end, now))), nil
}

// Editable says why the event cannot be changed or deleted here, or nil if
// it can.
func Editable(ics []byte) (err error) {
	defer guard(&err)
	_, err = editable(ics)
	return err
}

func editable(ics []byte) (object, error) {
	obj, err := parse(ics)
	if err != nil {
		return object{}, ErrNotEditable
	}
	events := 0
	for _, line := range unfold(ics) {
		switch name(line) {
		case "RRULE", "RDATE":
			// Those of a time zone say when summer time begins.
			if events > 0 {
				return object{}, ErrRepeats
			}
		case "RECURRENCE-ID":
			return object{}, ErrRepeats
		case "BEGIN":
			if isLine(line, "BEGIN:VEVENT") {
				events++
			} else if isLine(line, "BEGIN:VTIMEZONE") && events > 0 {
				return object{}, ErrNotEditable // see above; nobody writes it there
			}
		}
	}
	if obj.main == nil || events != 1 {
		return object{}, ErrNotEditable
	}
	if obj.main.guests {
		return object{}, ErrGuests
	}
	return obj, nil
}

// clock is a zone to write times in, with the name it has in the event: ""
// for UTC, which is written with a Z, and for none (floating).
type clock struct {
	zone zone
	id   string
}

// clocks returns the zones to write the new beginning and end of e in: those
// they are in now. An event that had none, since it took whole days, or one
// nobody knows, gets the user's.
func clocks(e *event, user *time.Location) (start, end clock) {
	here := clock{zone: zone{loc: user}, id: user.String()}
	pick := func(w when, id string) clock {
		if w.date || w.zone.floating() && id != "" {
			return here
		}
		if w.zone.loc == time.UTC && id == "" {
			return clock{zone: w.zone}
		}
		return clock{zone: w.zone, id: id}
	}
	start = pick(when{zone: e.zone, date: e.allDay}, e.startID)
	end = start
	if e.end != nil {
		end = pick(*e.end, e.endID)
	}
	return start, end
}

// write writes the property with this time. user is the zone of the user,
// for floating times.
func (c clock) write(property string, t time.Time, user *time.Location) string {
	wall := c.zone.wall(t, user)
	if !c.zone.at(wall, user).Equal(t) {
		// The hour that is there twice when summer time ends: only UTC says
		// which of the two is meant.
		return property + ":" + utc(t)
	}
	switch {
	case c.id != "" && c.id != "UTC":
		id := c.id
		if strings.ContainsAny(id, ":;,") {
			id = `"` + id + `"`
		}
		return property + ";TZID=" + id + ":" + wall.Format(dateTimeLayout)
	case c.zone.floating():
		return property + ":" + wall.Format(dateTimeLayout)
	}
	return property + ":" + utc(t)
}

func utc(t time.Time) string { return t.UTC().Format(dateTimeLayout + "Z") }

// change makes the change in the lines of an object with one event. start
// and end are the zones for the new times.
func change(lines []string, ch Change, start, end clock, now time.Time) []string {
	if s := ch.Title; s != nil {
		lines = set(lines, "SUMMARY", textLine("SUMMARY", *s))
	}
	if s := ch.Location; s != nil {
		lines = set(lines, "LOCATION", textLine("LOCATION", *s))
	}
	if s := ch.Description; s != nil {
		lines = set(lines, "DESCRIPTION", textLine("DESCRIPTION", *s))
		lines = set(lines, "X-ALT-DESC", "") // the same as HTML, from Outlook
	}
	if tm := ch.Time; tm != nil {
		begins, ends := "", ""
		if tm.AllDay {
			begins = "DTSTART;VALUE=DATE:" + tm.Start.Format(dateLayout)
			ends = "DTEND;VALUE=DATE:" + tm.End.Format(dateLayout)
		} else {
			begins = start.write("DTSTART", tm.Start, tm.Zone)
			if tm.End.After(tm.Start) { // else it has no length, and no end either
				ends = end.write("DTEND", tm.End, tm.Zone)
			}
			for _, c := range []clock{start, end} {
				lines = describe(lines, c, tm.Start, tm.End)
			}
		}
		lines = set(lines, "DTSTART", begins)
		lines = set(lines, "DTEND", ends)
		lines = set(lines, "DURATION", "") // the other way to say the end
	}
	lines = set(lines, "DTSTAMP", "DTSTAMP:"+utc(now))
	return set(lines, "LAST-MODIFIED", "LAST-MODIFIED:"+utc(now))
}

// nextVersion counts the event's version up, by which programs that have it
// know which of two is newer. None is version 0.
func nextVersion(lines []string) []string {
	version := 0
	for i := range eventLines(lines) {
		if name(lines[i]) == "SEQUENCE" {
			_, v, _ := strings.Cut(lines[i], ":")
			version, _ = strconv.Atoi(strings.TrimSpace(v))
		}
	}
	return set(lines, "SEQUENCE", "SEQUENCE:"+strconv.Itoa(version+1))
}

// describe puts a description of the zone (VTIMEZONE) that is right from
// start to end into the object, in the place of one that may not be. RFC
// 5545 wants one for every zone named. The programs that know the zone by
// its name do without it, so what it says of other years does not matter.
//
// A zone we do not know by its name keeps the description it came with.
func describe(lines []string, c clock, start, end time.Time) []string {
	if c.zone.loc == nil || c.id == "" || c.id == "UTC" {
		return lines
	}
	if first, last, ok := timezoneNamed(lines, c.id); ok {
		lines = slices.Delete(slices.Clone(lines), first, last+1)
	}
	description := []string{"BEGIN:VTIMEZONE", "TZID:" + c.id}
	var described time.Time
	for i, t := range []time.Time{start, end} {
		t = t.In(c.zone.loc)
		began, _ := t.ZoneBounds()
		if i > 0 && began.Equal(described) {
			continue // the end is in the same half of the year
		}
		described = began
		zoneName, to := t.Zone()
		from := to
		since := time.Date(1970, 1, 1, 0, 0, 0, 0, time.UTC)
		if !began.IsZero() {
			_, from = began.Add(-time.Second).Zone()
			// By the clock that was right before it.
			since = began.UTC().Add(time.Duration(from) * time.Second)
		}
		kind := "STANDARD"
		if t.IsDST() {
			kind = "DAYLIGHT"
		}
		description = append(description, "BEGIN:"+kind, "DTSTART:"+since.Format(dateTimeLayout),
			"TZOFFSETFROM:"+formatOffset(from), "TZOFFSETTO:"+formatOffset(to), "TZNAME:"+zoneName, "END:"+kind)
	}
	description = append(description, "END:VTIMEZONE")
	at := slices.IndexFunc(lines, func(l string) bool { return isLine(l, "BEGIN:VEVENT") })
	return slices.Insert(slices.Clone(lines), at, description...)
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

// eventLines yields the numbers of the lines of the event itself, without
// those of the reminders in it.
func eventLines(lines []string) func(yield func(int) bool) {
	return func(yield func(int) bool) {
		in, depth := false, 0
		for i, line := range lines {
			switch {
			case isLine(line, "BEGIN:VEVENT"):
				in, depth = true, 0
			case !in:
			case isLine(line, "END:VEVENT"):
				return
			case name(line) == "BEGIN":
				depth++
			case name(line) == "END":
				depth--
			case depth == 0:
				if !yield(i) {
					return
				}
			}
		}
	}
}

// set replaces a property of the event by the line, or adds it. With "" the
// property goes away.
func set(lines []string, property, line string) []string {
	at := slices.IndexFunc(lines, func(l string) bool { return isLine(l, "BEGIN:VEVENT") }) + 1
	var old []int
	for i := range eventLines(lines) {
		at = i + 1 // a new one goes to the end
		if name(lines[i]) == property {
			old = append(old, i)
		}
	}
	if len(old) > 0 {
		at = old[0]
	}
	lines = slices.Clone(lines)
	for _, i := range slices.Backward(old) {
		lines = slices.Delete(lines, i, i+1)
	}
	if line != "" {
		lines = slices.Insert(lines, at, line)
	}
	return lines
}

// textLine writes a property that is text, or "" for an empty one.
func textLine(property, s string) string {
	s = strings.ReplaceAll(strings.ToValidUTF8(s, "\uFFFD"), "\r\n", "\n")
	s = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) && r != '\n' && r != '\t' {
			return -1
		}
		return r
	}, s)
	s = strings.TrimSpace(s)
	if s == "" {
		return ""
	}
	return property + ":" + strings.NewReplacer(`\`, `\\`, ";", `\;`, ",", `\,`, "\n", `\n`).Replace(s)
}

// name is the name of the property a line is of.
func name(line string) string {
	if i := strings.IndexAny(line, ";:"); i >= 0 {
		line = line[:i]
	}
	return strings.ToUpper(line)
}

func isLine(line, want string) bool {
	return strings.EqualFold(strings.TrimSpace(line), want)
}

// unfold returns the lines of an object. A long one is written in several,
// each after the first beginning with a space.
func unfold(ics []byte) []string {
	var lines []string
	for line := range strings.Lines(string(ics)) {
		line = strings.TrimRight(line, "\r\n")
		switch {
		case line == "":
		case (line[0] == ' ' || line[0] == '\t') && len(lines) > 0:
			lines[len(lines)-1] += line[1:]
		default:
			lines = append(lines, line)
		}
	}
	return lines
}

// maxLine is how many bytes a line may have (RFC 5545, 3.1).
const maxLine = 75

// fold is the reverse of unfold.
func fold(lines []string) []byte {
	var b strings.Builder
	for _, line := range lines {
		room := maxLine
		for len(line) > room {
			cut := room
			for cut > 1 && !utf8.RuneStart(line[cut]) { // not through a letter
				cut--
			}
			b.WriteString(line[:cut] + "\r\n ")
			line = line[cut:]
			room = maxLine - 1 // the space
		}
		b.WriteString(line + "\r\n")
	}
	return []byte(b.String())
}
