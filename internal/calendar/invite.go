package calendar

import (
	"bytes"
	"errors"
	"fmt"
	"strings"
	"time"

	ical "github.com/emersion/go-ical"
)

// Invitation is what an event sent by mail says (iTIP, RFC 5546): an
// invitation, that it is cancelled, a guest's answer, or only an event.
type Invitation struct {
	// Method is what the mail is for: REQUEST (an invitation, or a change
	// of one), CANCEL, REPLY (an answer), PUBLISH (only the event), ...; ""
	// if it does not say.
	Method   string
	UID      string
	Sequence int // the version of the event; a change counts it up

	Title       string
	Location    string
	Description string
	// Start and End in UTC. For an all-day event the days, at midnight UTC,
	// End the day after the last.
	Start, End time.Time
	AllDay     bool
	Repeats    bool
	Repeat     *Repeat
	Cancelled  bool

	Organizer *Person
	Guests    []Person
}

// maxInvitation is how long an event in a mail may be, in bytes.
const maxInvitation = 1 << 20

// ErrNoInvitation is for a part that is not an event this can read.
var ErrNoInvitation = errors.New("not an event")

// ReadInvitation reads the event a mail brings (text/calendar). Of one that
// repeats, with some occurrences changed, it is the event as a whole.
func ReadInvitation(data []byte) (inv Invitation, err error) {
	defer guard(&err)
	if len(data) > maxInvitation {
		return Invitation{}, fmt.Errorf("%w: too long", ErrNoInvitation)
	}
	cal, err := ical.NewDecoder(bytes.NewReader(data)).Decode()
	if err != nil {
		return Invitation{}, fmt.Errorf("%w: %v", ErrNoInvitation, err)
	}
	obj, err := parse(data)
	if err != nil {
		return Invitation{}, fmt.Errorf("%w: %v", ErrNoInvitation, err)
	}
	e := obj.main
	if e == nil {
		e = obj.changed[0] // one occurrence only
	}
	start, end := e.moment(e.start, time.UTC)
	inv = Invitation{
		Method:   strings.ToUpper(value(cal.Props, "METHOD")),
		UID:      e.uid,
		Sequence: e.sequence,

		Title:       e.summary,
		Location:    e.location,
		Description: e.description,
		Start:       start,
		End:         end,
		AllDay:      e.allDay,
		Repeats:     obj.repeats(),
		Cancelled:   e.status == "CANCELLED",

		Organizer: e.organizer,
		Guests:    e.guests,
	}
	if obj.main != nil {
		inv.Repeat = obj.main.describeRepeat()
	}
	return inv, nil
}

// Guest returns who among the guests the address is, or nil.
func (inv Invitation) Guest(email string) *Person {
	for i, g := range inv.Guests {
		if SameAddress(g.Email, email) {
			return &inv.Guests[i]
		}
	}
	return nil
}

// UIDOf returns the UID of a stored event, and its version, or "".
func UIDOf(ics []byte) (uid string, sequence int) {
	obj, err := parse(ics)
	if err != nil {
		return "", 0
	}
	e := obj.main
	if e == nil {
		e = obj.changed[0]
	}
	return e.uid, e.sequence
}

// ReplyTo returns the answer of who to an invitation, to send to its
// organizer by mail (iMIP, RFC 6047): METHOD:REPLY, the event's UID and
// version, and who alone as a guest, with the answer.
func ReplyTo(invitation []byte, who Person, a Answer, now time.Time) ([]byte, error) {
	if _, err := ReadInvitation(invitation); err != nil {
		return nil, err
	}
	out := []string{"BEGIN:VCALENDAR", "VERSION:2.0", "PRODID:-//HomeMail//HomeMail//EN", "METHOD:REPLY"}
	keep := map[string]bool{
		"UID": true, "SEQUENCE": true, "RECURRENCE-ID": true, "ORGANIZER": true, "SUMMARY": true,
		"DTSTART": true, "DTEND": true, "DURATION": true,
	}
	depth := 0
	var event []string
	for _, l := range unfold(invitation) {
		switch {
		case isLine(l, "BEGIN:VEVENT"):
			event = []string{l}
		case isLine(l, "END:VEVENT") && event != nil:
			out = append(out, replyEvent(event, who, a, now)...)
			event = nil
		case event != nil:
			// The event's own lines; not those of a reminder in it.
			switch {
			case name(l) == "BEGIN":
				depth++
			case name(l) == "END":
				depth--
			case depth == 0 && (keep[name(l)] || name(l) == "ATTENDEE"):
				event = append(event, l)
			}
		case isLine(l, "BEGIN:VTIMEZONE"):
			depth = 1
			out = append(out, l)
		case depth > 0:
			// A time zone: RECURRENCE-ID and DTSTART may name it.
			out = append(out, l)
			switch name(l) {
			case "BEGIN":
				depth++
			case "END":
				depth--
			}
		}
	}
	return fold(append(out, "END:VCALENDAR")), nil
}

// replyEvent is one VEVENT of a reply: who with the answer, instead of all
// the guests.
func replyEvent(lines []string, who Person, a Answer, now time.Time) []string {
	var out []string
	found := false
	for _, l := range lines {
		if name(l) != "ATTENDEE" {
			out = append(out, l)
			continue
		}
		if sp := splitLine(l); !found && SameAddress(address(sp.value), who.Email) {
			out = append(out, sp.with("PARTSTAT", strings.ToUpper(string(a))).with("RSVP", "").String())
			found = true
		}
	}
	if !found {
		out = append(out, personLine("ATTENDEE", who, "PARTSTAT="+strings.ToUpper(string(a))))
	}
	return append(out, "DTSTAMP:"+utc(now), "END:VEVENT")
}
