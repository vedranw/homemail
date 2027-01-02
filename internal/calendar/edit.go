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
	// ErrRepeats is for a Target that does not say which occurrences of a
	// repeating event are meant.
	ErrRepeats = errors.New("this event repeats: say which of its occurrences to change")
	// ErrOccurrence is for one that names an occurrence there is not.
	ErrOccurrence = errors.New("the event does not take place then")
	// ErrRule is for a series that repeats by a rule that cannot be moved to
	// another day.
	ErrRule = errors.New("a series with this repeat rule cannot be moved to another day")
	// ErrNever is for a change after which nothing would be left.
	ErrNever = errors.New("the event would never take place")
	// ErrGuests is for an event with guests that somebody else organizes:
	// the user can only answer.
	ErrGuests = errors.New("only the organizer can change an event with guests")
	// ErrNotEditable is for one that is not as an event should be.
	ErrNotEditable = errors.New("this event cannot be changed")
)

// Change is what to change in an event. What is nil stays as it is.
type Change struct {
	Title       *string
	Location    *string
	Description *string // plain text
	Time        *Time
	// Repeat is how the event is to repeat, for a single one too. It is only
	// for a change of all occurrences, or of the following ones.
	Repeat *Repeat
	// Guests are who is to be invited, the organizer not among them; none
	// makes it an event of the user alone. The calendar server sends each an
	// e-mail about it, Google does.
	Guests *[]Person

	// By is the user who makes the change: only the organizer may change an
	// event with guests, and new guests are invited in their name.
	By Person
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

// Target is what of an event to change. For one that does not repeat it is
// empty.
type Target struct {
	Occurrence string // Occurrence.ID
	Scope      Scope
}

// Scope is how much of a repeating event to change.
type Scope string

const (
	This      Scope = "this"      // only this occurrence
	Following Scope = "following" // this one and all after it
	All       Scope = "all"
)

// Edited is an event after a change.
type Edited struct {
	ICS []byte
	// A change of the following occurrences splits the event in two: ICS has
	// those before, and Rest is a new event, with this UID, for the others.
	Rest    []byte
	RestUID string
}

// NewEvent returns a new event with this in it, which must have a Time, and
// its UID, which no other event in the world has. The error is ErrNever, for
// one that ends to repeat before it begins.
func NewEvent(ch Change, now time.Time) (uid string, ics []byte, err error) {
	uid = newUID()
	empty := []string{
		"BEGIN:VCALENDAR", "VERSION:2.0", "PRODID:-//HomeMail//HomeMail//EN",
		"BEGIN:VEVENT", "UID:" + uid, "CREATED:" + utc(now),
		// change replaces it.
		"DTSTART;VALUE=DATE:" + ch.Time.Start.Format(dateLayout),
		"END:VEVENT", "END:VCALENDAR",
	}
	d, err := open(fold(empty))
	if err != nil {
		return "", nil, err
	}
	if err := d.changeAll(occurrence{wall: d.main.start}, ch, now); err != nil {
		return "", nil, err
	}
	d.main.lines = set(d.main.lines, "SEQUENCE")
	return uid, d.ics(), nil
}

// newUID makes a random UUID (version 4), as RFC 7986 asks for.
func newUID() string {
	var b [16]byte
	_, _ = rand.Read(b[:]) // never fails
	b[6] = b[6]&0x0f | 0x40
	b[8] = b[8]&0x3f | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[:4], b[4:6], b[6:8], b[8:10], b[10:])
}

// Edit returns the event with the change made. Its errors are the ones
// above.
func Edit(ics []byte, at Target, ch Change, now time.Time) (e Edited, err error) {
	defer guard(&err)
	d, occ, err := aim(ics, &at, ch.By)
	if err != nil {
		return Edited{}, err
	}
	switch at.Scope {
	case This:
		if ch.Repeat != nil {
			return Edited{}, ErrRepeats // one alone does not
		}
		if err := d.changeOne(occ, ch, now); err != nil {
			return Edited{}, err
		}
	case Following:
		uid, rest, err := d.split(occ, now)
		if err != nil {
			return Edited{}, err
		}
		if occ, err = rest.find(at.Occurrence); err != nil {
			return Edited{}, err
		}
		if err := rest.changeAll(occ, ch, now); err != nil {
			return Edited{}, err
		}
		e.RestUID, e.Rest = uid, rest.ics()
	default:
		if err := d.changeAll(occ, ch, now); err != nil {
			return Edited{}, err
		}
	}
	e.ICS = d.ics()
	return e, nil
}

// Remove returns the event without these occurrences, or nil if none is
// left. by is the user, who must organize it if it has guests. Its errors
// are the ones above.
func Remove(ics []byte, at Target, by Person, now time.Time) (left []byte, err error) {
	defer guard(&err)
	d, occ, err := aim(ics, &at, by)
	if err != nil {
		return nil, err
	}
	switch at.Scope {
	case This:
		d.leaveOut(occ, now)
	case Following:
		_, _, err = d.split(occ, now)
	default:
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	// Read again: the text counts, not what this package thinks it wrote.
	if d, err = open(d.ics()); err != nil {
		return nil, err
	}
	if !d.object().takesPlace(time.Time{}) {
		return nil, nil
	}
	return d.ics(), nil
}

// aim reads an event that by is to change and finds the occurrence. It puts
// the scope right: what does not repeat, or not before this occurrence, is
// changed as a whole.
func aim(ics []byte, at *Target, by Person) (*draft, occurrence, error) {
	d, err := open(ics)
	if err != nil {
		return nil, occurrence{}, err
	}
	if !d.organizedBy(by) {
		return nil, occurrence{}, ErrGuests
	}
	if !d.object().repeats() {
		at.Scope = All
		return d, occurrence{wall: d.main.start}, nil
	}
	if at.Scope != This && at.Scope != Following && at.Scope != All {
		return nil, occurrence{}, ErrRepeats
	}
	occ, err := d.find(at.Occurrence)
	if err != nil {
		return nil, occurrence{}, err
	}
	if at.Scope == Following && !d.object().takesPlace(occ.wall) {
		at.Scope = All
	}
	return d, occ, nil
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
	return c.writeWall(property, wall)
}

// writeWall writes the property with what a clock in the zone shows.
func (c clock) writeWall(property string, wall time.Time) string {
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
	return property + ":" + wall.Format(dateTimeLayout+"Z")
}

func writeDate(property string, day time.Time) string {
	return property + ";VALUE=DATE:" + day.Format(dateLayout)
}

func utc(t time.Time) string { return t.UTC().Format(dateTimeLayout + "Z") }

// change makes the change in the lines of an event, all but how it repeats.
// start and end are the zones for the new times.
func change(lines []string, ch Change, start, end clock, now time.Time) []string {
	if s := ch.Title; s != nil {
		lines = set(lines, "SUMMARY", textLine("SUMMARY", *s))
	}
	if s := ch.Location; s != nil {
		lines = set(lines, "LOCATION", textLine("LOCATION", *s))
	}
	if s := ch.Description; s != nil {
		lines = set(lines, "DESCRIPTION", textLine("DESCRIPTION", *s))
		lines = set(lines, "X-ALT-DESC") // the same as HTML, from Outlook
	}
	if tm := ch.Time; tm != nil {
		begins := writeDate("DTSTART", tm.Start)
		if !tm.AllDay {
			begins = start.write("DTSTART", tm.Start, tm.Zone)
		}
		lines = setTimes(lines, begins, *tm, end)
	}
	if g := ch.Guests; g != nil {
		lines = setGuests(lines, *g, ch.By)
	}
	return touch(lines, now)
}

// setTimes writes the beginning, and the end of tm.
func setTimes(lines []string, begins string, tm Time, end clock) []string {
	ends := ""
	if tm.AllDay {
		ends = writeDate("DTEND", tm.End)
	} else if tm.End.After(tm.Start) { // else it has no length, and no end either
		ends = end.write("DTEND", tm.End, tm.Zone)
	}
	lines = set(lines, "DTSTART", begins)
	lines = set(lines, "DTEND", ends)
	return set(lines, "DURATION") // the other way to say the end
}

// touch says in an event that it was changed now. It counts its version up,
// by which programs that have it know which of two is newer; none is version
// 0.
func touch(lines []string, now time.Time) []string {
	lines = set(lines, "DTSTAMP", "DTSTAMP:"+utc(now))
	lines = set(lines, "LAST-MODIFIED", "LAST-MODIFIED:"+utc(now))
	return set(lines, "SEQUENCE", "SEQUENCE:"+strconv.Itoa(version(lines)+1))
}

func version(lines []string) int {
	version := 0
	for i := range eventLines(lines) {
		if name(lines[i]) == "SEQUENCE" {
			_, v, _ := strings.Cut(lines[i], ":")
			version, _ = strconv.Atoi(strings.TrimSpace(v))
		}
	}
	return version
}

// eventLines yields the numbers of the lines of an event (from BEGIN:VEVENT
// to END:VEVENT) that are its own, and not of the reminders in it.
func eventLines(lines []string) func(yield func(int) bool) {
	return func(yield func(int) bool) {
		depth := 0
		for i, line := range lines {
			switch {
			case isLine(line, "BEGIN:VEVENT"), isLine(line, "END:VEVENT"):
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

// set replaces a property of the event by the lines, or adds them. Without
// one, or with "", the property goes away.
func set(lines []string, property string, values ...string) []string {
	at := 1 // after BEGIN:VEVENT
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
	values = slices.DeleteFunc(values, func(v string) bool { return v == "" })
	return slices.Insert(lines, at, values...)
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
