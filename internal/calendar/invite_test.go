package calendar

import (
	"errors"
	"strings"
	"testing"
	"time"
)

// googleInvitation is an invitation as Gmail sends it, in short.
var googleInvitation = []byte(strings.ReplaceAll(`BEGIN:VCALENDAR
PRODID:-//Google Inc//Google Calendar 70.9054//EN
VERSION:2.0
CALSCALE:GREGORIAN
METHOD:REQUEST
BEGIN:VTIMEZONE
TZID:Europe/Zagreb
BEGIN:STANDARD
TZOFFSETFROM:+0200
TZOFFSETTO:+0100
DTSTART:19701025T030000
RRULE:FREQ=YEARLY;BYMONTH=10;BYDAY=-1SU
END:STANDARD
END:VTIMEZONE
BEGIN:VEVENT
DTSTART;TZID=Europe/Zagreb:20270105T120000
DTEND;TZID=Europe/Zagreb:20270105T130000
DTSTAMP:20261221T090000Z
ORGANIZER;CN=Ana Novak:mailto:ana@example.com
UID:4vq2@google.com
ATTENDEE;CUTYPE=INDIVIDUAL;ROLE=REQ-PARTICIPANT;PARTSTAT=ACCEPTED;CN=Ana No
 vak;X-NUM-GUESTS=0:mailto:ana@example.com
ATTENDEE;CUTYPE=INDIVIDUAL;ROLE=REQ-PARTICIPANT;PARTSTAT=NEEDS-ACTION;RSVP=
 TRUE;CN=me@gmail.com;X-NUM-GUESTS=0:mailto:me@gmail.com
DESCRIPTION:Bring the plans.
LOCATION:Cafe Central
SEQUENCE:1
STATUS:CONFIRMED
SUMMARY:Team lunch
BEGIN:VALARM
ACTION:DISPLAY
TRIGGER:-P0DT0H30M0S
END:VALARM
END:VEVENT
END:VCALENDAR
`, "\n", "\r\n"))

func TestReadInvitation(t *testing.T) {
	inv, err := ReadInvitation(googleInvitation)
	if err != nil {
		t.Fatal(err)
	}
	if inv.Method != "REQUEST" || inv.UID != "4vq2@google.com" || inv.Sequence != 1 || inv.Title != "Team lunch" ||
		inv.Location != "Cafe Central" || inv.Repeats || inv.Cancelled {
		t.Errorf("invitation = %+v", inv)
	}
	if want := time.Date(2027, 1, 5, 11, 0, 0, 0, time.UTC); !inv.Start.Equal(want) || !inv.End.Equal(want.Add(time.Hour)) {
		t.Errorf("from %v to %v, want %v for an hour", inv.Start, inv.End, want)
	}
	if inv.Organizer == nil || inv.Organizer.Email != "ana@example.com" || len(inv.Guests) != 2 {
		t.Errorf("organizer %+v, guests %+v", inv.Organizer, inv.Guests)
	}
	if g := inv.Guest("M.E@gmail.com"); g == nil || g.Answer != NeedsAction {
		t.Errorf("Guest = %+v, want me, not answered yet", g)
	}
	if inv.Guest("eve@example.com") != nil {
		t.Error("a stranger is a guest")
	}
	for _, bad := range [][]byte{[]byte("nothing"), ics(), []byte(strings.Repeat("X", maxInvitation+1))} {
		if _, err := ReadInvitation(bad); !errors.Is(err, ErrNoInvitation) {
			t.Errorf("%.20q: %v, want ErrNoInvitation", bad, err)
		}
	}
}

func TestReplyTo(t *testing.T) {
	got, err := ReplyTo(googleInvitation, Person{Email: "me@gmail.com"}, Tentative, editedAt)
	if err != nil {
		t.Fatal(err)
	}
	text := strings.ReplaceAll(string(got), "\r\n ", "")
	for _, want := range []string{
		"METHOD:REPLY", "UID:4vq2@google.com", "SEQUENCE:1", "ORGANIZER;CN=Ana Novak:mailto:ana@example.com",
		"ATTENDEE;CUTYPE=INDIVIDUAL;ROLE=REQ-PARTICIPANT;CN=me@gmail.com;X-NUM-GUESTS=0;PARTSTAT=TENTATIVE:mailto:me@gmail.com",
		"DTSTART;TZID=Europe/Zagreb:20270105T120000", "TZID:Europe/Zagreb", "RRULE:FREQ=YEARLY;BYMONTH=10;BYDAY=-1SU",
		"DTSTAMP:20261221T100000Z", "END:VCALENDAR",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("want %q in\n%s", want, got)
		}
	}
	for _, not := range []string{"ana@example.com;", "X-NUM-GUESTS=0:mailto:ana", "VALARM", "Cafe Central", "METHOD:REQUEST", "DTSTAMP:20261221T090000Z"} {
		if strings.Contains(text, not) {
			t.Errorf("%q should not be in\n%s", not, got)
		}
	}
	inv, err := ReadInvitation(got)
	if err != nil || inv.Method != "REPLY" || len(inv.Guests) != 1 || inv.Guests[0].Answer != Tentative {
		t.Errorf("reads back as %+v, %v", inv, err)
	}
}
