package calendar

import (
	"errors"
	"net/mail"
	"slices"
	"strings"
	"time"

	ical "github.com/emersion/go-ical"
)

// Person is someone an event names: who organizes it (ORGANIZER), or a guest
// (ATTENDEE).
type Person struct {
	Name  string
	Email string // lower case
	// Answer is what a guest said to the invitation; "" for the organizer,
	// and for one who is not asked, such as a room.
	Answer Answer
}

// Answer is what a guest says to an invitation (PARTSTAT).
type Answer string

const (
	NeedsAction Answer = "needs-action" // not yet
	Accepted    Answer = "accepted"
	Tentative   Answer = "tentative" // maybe
	Declined    Answer = "declined"
	Delegated   Answer = "delegated" // sent somebody else
)

// answers are those a user can give.
var answers = []Answer{Accepted, Tentative, Declined}

// CanAnswer says whether a is an answer a user can give.
func CanAnswer(a Answer) bool { return slices.Contains(answers, a) }

// maxGuests bounds how many guests of one event are read: an invitation can
// name thousands.
const maxGuests = 500

// ErrNotInvited is for an answer of someone the event does not name as a
// guest.
var ErrNotInvited = errors.New("you are not among the guests of this event")

// readPeople reads who the event names.
func readPeople(p ical.Props) (organizer *Person, guests []Person) {
	if v := p.Get("ORGANIZER"); v != nil {
		if email := address(v.Value); email != "" {
			organizer = &Person{Name: param(v.Params, "CN"), Email: email}
		}
	}
	for _, v := range p.Values("ATTENDEE") {
		if len(guests) == maxGuests {
			break
		}
		email := address(v.Value)
		if email == "" {
			continue
		}
		g := Person{Name: param(v.Params, "CN"), Email: email}
		switch strings.ToUpper(param(v.Params, "CUTYPE")) {
		case "ROOM", "RESOURCE":
			// A room answers for itself, if at all.
		default:
			g.Answer = answerOf(param(v.Params, "PARTSTAT"))
		}
		guests = append(guests, g)
	}
	return organizer, guests
}

func param(p ical.Params, name string) string {
	return strings.TrimSpace(strings.ToValidUTF8(p.Get(name), "\uFFFD"))
}

// answerOf reads a PARTSTAT. Without one a guest has not answered yet.
func answerOf(s string) Answer {
	a := Answer(strings.ToLower(strings.TrimSpace(s)))
	if slices.Contains([]Answer{Accepted, Tentative, Declined, Delegated}, a) {
		return a
	}
	return NeedsAction
}

// address reads the address of a person, written as mailto:jane@example.com.
// It is "" if there is none.
func address(value string) string {
	v := strings.TrimSpace(value)
	if len(v) >= len("mailto:") && strings.EqualFold(v[:len("mailto:")], "mailto:") {
		v = v[len("mailto:"):]
	}
	a, err := mail.ParseAddress(v)
	if err != nil || a.Address != v {
		return ""
	}
	return strings.ToLower(a.Address)
}

// SameAddress says whether two addresses are of the same mailbox. Gmail
// ignores dots and everything after a + in the name before the @, and
// googlemail.com is gmail.com.
func SameAddress(a, b string) bool {
	return a != "" && mailbox(a) == mailbox(b)
}

func mailbox(addr string) string {
	local, domain, ok := strings.Cut(strings.ToLower(strings.TrimSpace(addr)), "@")
	if !ok {
		return addr
	}
	if domain == "gmail.com" || domain == "googlemail.com" {
		local, _, _ = strings.Cut(local, "+")
		return strings.ReplaceAll(local, ".", "") + "@gmail.com"
	}
	return local + "@" + domain
}

// A line of an event, split into its name, parameters and value. Parameter
// values may be in quotes, with ; and : in them.
type line struct {
	name   string
	params []string // each as written: CN="Doe, Jane"
	value  string
}

func splitLine(s string) line {
	var l line
	quoted := false
	start := 0
	for i := 0; i < len(s); i++ {
		switch c := s[i]; {
		case c == '"':
			quoted = !quoted
		case quoted:
		case c == ';' || c == ':':
			if start == 0 {
				l.name = s[:i]
			} else {
				l.params = append(l.params, s[start:i])
			}
			start = i + 1
			if c == ':' {
				l.value = s[i+1:]
				return l
			}
		}
	}
	l.name = s // no value: not a property anyone could have meant
	return l
}

func (l line) String() string {
	return strings.Join(append([]string{l.name}, l.params...), ";") + ":" + l.value
}

// param returns the value of a parameter, without quotes, or "".
func (l line) param(name string) string {
	for _, p := range l.params {
		if n, v, _ := strings.Cut(p, "="); strings.EqualFold(n, name) {
			return strings.Trim(v, `"`)
		}
	}
	return ""
}

// with returns the line with this parameter, instead of the one it had.
func (l line) with(name, value string) line {
	l.params = slices.DeleteFunc(slices.Clone(l.params), func(p string) bool {
		n, _, _ := strings.Cut(p, "=")
		return strings.EqualFold(n, name)
	})
	if value != "" {
		l.params = append(l.params, name+"="+value)
	}
	return l
}

// paramValue writes a parameter value, in quotes if need be (RFC 5545,
// 3.2). Quotes themselves cannot be written.
func paramValue(s string) string {
	s = strings.Map(func(r rune) rune {
		if r == '"' || r < ' ' || r == 0x7f {
			return -1
		}
		return r
	}, strings.ToValidUTF8(s, ""))
	if strings.ContainsAny(s, ";:,") {
		return `"` + s + `"`
	}
	return s
}

// personLine writes a person: ORGANIZER;CN=Jane Doe:mailto:jane@example.com.
func personLine(property string, p Person, params ...string) string {
	l := line{name: property, value: "mailto:" + p.Email}
	if p.Name != "" {
		l.params = append(l.params, "CN="+paramValue(p.Name))
	}
	l.params = append(l.params, params...)
	return l.String()
}

// organizedBy says whether the event is by who: whether they may change it.
// One without guests is anybody's who can write in the calendar.
func (d *draft) organizedBy(who Person) bool {
	for _, p := range d.parts() {
		if len(p.guests) == 0 {
			continue
		}
		if p.organizer == nil || !SameAddress(p.organizer.Email, who.Email) {
			return false
		}
	}
	return true
}

// parts returns the main event and its changed occurrences.
func (d *draft) parts() []*part {
	return append([]*part{&d.main}, pointers(d.changed)...)
}

// setGuests writes the guests of an event: those of the list stay as they
// are, with what they answered, the others go, and the new ones are asked.
// The organizer and whoever is not asked (a room) stay. Without guests the
// event is by nobody in particular any more.
func setGuests(lines []string, guests []Person, by Person) []string {
	organizer := ""
	for i := range eventLines(lines) {
		if l := splitLine(lines[i]); strings.EqualFold(l.name, "ORGANIZER") {
			organizer = address(l.value)
		}
	}
	switch {
	case len(guests) == 0:
		lines = set(lines, "ORGANIZER")
	case organizer == "":
		// Before the guests, which come at the end.
		lines = set(lines, "ORGANIZER", personLine("ORGANIZER", by))
	}
	var keep []string
	have := map[string]bool{}
	for i := range eventLines(lines) {
		if l := splitLine(lines[i]); strings.EqualFold(l.name, "ATTENDEE") {
			email := address(l.value)
			if slices.ContainsFunc(guests, func(g Person) bool { return SameAddress(g.Email, email) }) {
				keep = append(keep, lines[i])
				have[mailbox(email)] = true
			} else if cutype := strings.ToUpper(l.param("CUTYPE")); len(guests) > 0 &&
				(SameAddress(email, organizer) || cutype == "ROOM" || cutype == "RESOURCE") {
				keep = append(keep, lines[i]) // the organizer, or a room or resource
			}
		}
	}
	for _, g := range guests {
		if !have[mailbox(g.Email)] {
			have[mailbox(g.Email)] = true
			keep = append(keep, personLine("ATTENDEE", g, "ROLE=REQ-PARTICIPANT", "PARTSTAT=NEEDS-ACTION", "RSVP=TRUE"))
		}
	}
	return set(lines, "ATTENDEE", keep...)
}

// Reply returns the event with who's answer in it, for every occurrence who
// is a guest of. The version does not change: a guest's answer is not a
// change of the event (RFC 5546, 2.1.4). The error is ErrNotInvited if who is
// not a guest, and the errors of open.
func Reply(ics []byte, who Person, a Answer, now time.Time) (out []byte, err error) {
	defer guard(&err)
	d, err := open(ics)
	if err != nil {
		return nil, err
	}
	found := false
	for _, p := range d.parts() {
		changed := false
		for i := range eventLines(p.lines) {
			l := splitLine(p.lines[i])
			if !strings.EqualFold(l.name, "ATTENDEE") || !SameAddress(address(l.value), who.Email) {
				continue
			}
			p.lines = slices.Clone(p.lines)
			p.lines[i] = l.with("PARTSTAT", strings.ToUpper(string(a))).with("RSVP", "").String()
			changed = true
		}
		if changed {
			found = true
			p.lines = set(p.lines, "DTSTAMP", "DTSTAMP:"+utc(now))
		}
	}
	if !found {
		return nil, ErrNotInvited
	}
	return d.ics(), nil
}
