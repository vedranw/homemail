package calendar

import (
	"errors"
	"slices"
	"strings"
	"testing"
	"time"
)

var (
	organizer = Person{Email: "ana@example.com"}
	guest     = Person{Email: "bob@example.com"}
)

// googleMeeting is an event with guests, as Google writes one into the
// organizer's calendar: the organizer is a guest too, and so is a room.
var googleMeeting = ics(vevent(
	"DTSTART:20261228T090000Z", "DTEND:20261228T100000Z", "SUMMARY:Planning", "SEQUENCE:2",
	`ORGANIZER;CN="Novak, Ana":mailto:ana@example.com`,
	"ATTENDEE;CUTYPE=INDIVIDUAL;ROLE=REQ-PARTICIPANT;PARTSTAT=ACCEPTED;CN=Ana Novak:mailto:ana@example.com",
	"ATTENDEE;CUTYPE=INDIVIDUAL;ROLE=REQ-PARTICIPANT;PARTSTAT=NEEDS-ACTION;RSVP=TRUE;CN=Bob:mailto:Bob@Example.com",
	"ATTENDEE;CUTYPE=RESOURCE;PARTSTAT=ACCEPTED;CN=Room 4:mailto:room4@resource.example.com",
	"BEGIN:VALARM", "ACTION:DISPLAY", "TRIGGER:-PT10M", "END:VALARM",
))

func TestPeople(t *testing.T) {
	o := shown(t, googleMeeting, time.UTC)
	if !o.Guests || o.Organizer == nil || *o.Organizer != (Person{Name: "Novak, Ana", Email: "ana@example.com"}) {
		t.Fatalf("organizer = %+v, guests %v", o.Organizer, o.Guests)
	}
	want := []Person{
		{Name: "Ana Novak", Email: "ana@example.com", Answer: Accepted},
		{Name: "Bob", Email: "bob@example.com", Answer: NeedsAction},
		{Name: "Room 4", Email: "room4@resource.example.com"}, // asks nobody
	}
	if !slices.Equal(o.People, want) {
		t.Errorf("people = %+v\nwant %+v", o.People, want)
	}
}

func TestSameAddress(t *testing.T) {
	for _, tt := range []struct {
		a, b string
		want bool
	}{
		{"Jane.Doe@Gmail.com", "janedoe@gmail.com", true},
		{"jane.doe+news@gmail.com", "janedoe@googlemail.com", true},
		{"jane.doe@example.com", "janedoe@example.com", false}, // only Gmail ignores dots
		{"jane@example.com", "JANE@example.com", true},
		{"", "", false},
	} {
		if got := SameAddress(tt.a, tt.b); got != tt.want {
			t.Errorf("SameAddress(%q, %q) = %v, want %v", tt.a, tt.b, got, tt.want)
		}
	}
}

func TestSplitLine(t *testing.T) {
	l := splitLine(`ATTENDEE;CN="Doe; Jane: Boss";PARTSTAT=ACCEPTED:mailto:jane@example.com`)
	if l.name != "ATTENDEE" || l.value != "mailto:jane@example.com" || l.param("CN") != "Doe; Jane: Boss" || l.param("partstat") != "ACCEPTED" {
		t.Errorf("splitLine = %+v", l)
	}
	if got := l.with("PARTSTAT", "DECLINED").String(); got != `ATTENDEE;CN="Doe; Jane: Boss";PARTSTAT=DECLINED:mailto:jane@example.com` {
		t.Errorf("with = %s", got)
	}
}

func TestReply(t *testing.T) {
	got, err := Reply(googleMeeting, Person{Email: "bob@example.com"}, Declined, editedAt)
	if err != nil {
		t.Fatal(err)
	}
	text := string(got)
	for _, want := range []string{
		"ATTENDEE;CUTYPE=INDIVIDUAL;ROLE=REQ-PARTICIPANT;CN=Bob;PARTSTAT=DECLINED:mailto:Bob@Example.com",
		"PARTSTAT=ACCEPTED;CN=Ana Novak:mailto:ana@example.com", // the others' answers stay
		"SEQUENCE:2", // an answer is not a new version
		"DTSTAMP:20261221T100000Z",
		"TRIGGER:-PT10M",
	} {
		if !strings.Contains(strings.ReplaceAll(text, "\r\n ", ""), want) {
			t.Errorf("want %q in\n%s", want, text)
		}
	}
	if o := shown(t, got, time.UTC); o.People[1].Answer != Declined {
		t.Errorf("reads back as %+v", o.People[1])
	}
	if _, err := Reply(googleMeeting, Person{Email: "eve@example.com"}, Accepted, editedAt); !errors.Is(err, ErrNotInvited) {
		t.Errorf("a stranger's answer: %v, want ErrNotInvited", err)
	}
}

func TestOnlyTheOrganizerChanges(t *testing.T) {
	if _, err := Edit(googleMeeting, Target{}, Change{Title: ptr("x"), By: guest}, editedAt); !errors.Is(err, ErrGuests) {
		t.Errorf("a guest changes it: %v, want ErrGuests", err)
	}
	if _, err := Remove(googleMeeting, Target{}, guest, editedAt); !errors.Is(err, ErrGuests) {
		t.Errorf("a guest deletes it: %v, want ErrGuests", err)
	}
	// Gmail's dots do not count.
	if _, err := Edit(googleMeeting, Target{}, Change{Title: ptr("x"), By: Person{Email: "a.na@example.com"}}, editedAt); !errors.Is(err, ErrGuests) {
		t.Errorf("another address changes it: %v, want ErrGuests", err)
	}
	e, err := Edit(googleMeeting, Target{}, Change{Title: ptr("Planning 2027"), By: organizer}, editedAt)
	if err != nil || !strings.Contains(string(e.ICS), "SUMMARY:Planning 2027") {
		t.Errorf("the organizer changes it: %v\n%s", err, e.ICS)
	}
	if left, err := Remove(googleMeeting, Target{}, organizer, editedAt); err != nil || left != nil {
		t.Errorf("the organizer deletes it: %s, %v", left, err)
	}
}

// guestLines returns the ORGANIZER and ATTENDEE lines of an event.
func guestLines(t *testing.T, data []byte) []string {
	t.Helper()
	var out []string
	for _, l := range unfold(data) {
		if n := name(l); n == "ORGANIZER" || n == "ATTENDEE" {
			out = append(out, l)
		}
	}
	return out
}

func TestSetGuests(t *testing.T) {
	carol := Person{Name: "Carol, C.", Email: "carol@example.com"}
	// Bob stays as he is, Carol is asked; Ana and the room stay.
	e, err := Edit(googleMeeting, Target{}, Change{Guests: &[]Person{{Email: "bob@example.com"}, carol}, By: organizer}, editedAt)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{
		`ORGANIZER;CN="Novak, Ana":mailto:ana@example.com`,
		"ATTENDEE;CUTYPE=INDIVIDUAL;ROLE=REQ-PARTICIPANT;PARTSTAT=ACCEPTED;CN=Ana Novak:mailto:ana@example.com",
		"ATTENDEE;CUTYPE=INDIVIDUAL;ROLE=REQ-PARTICIPANT;PARTSTAT=NEEDS-ACTION;RSVP=TRUE;CN=Bob:mailto:Bob@Example.com",
		"ATTENDEE;CUTYPE=RESOURCE;PARTSTAT=ACCEPTED;CN=Room 4:mailto:room4@resource.example.com",
		`ATTENDEE;CN="Carol, C.";ROLE=REQ-PARTICIPANT;PARTSTAT=NEEDS-ACTION;RSVP=TRUE:mailto:carol@example.com`,
	}
	if got := guestLines(t, e.ICS); !slices.Equal(got, want) {
		t.Errorf("guests:\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	if !strings.Contains(string(e.ICS), "SEQUENCE:3") {
		t.Errorf("want a new version:\n%s", e.ICS)
	}

	// Without guests it is the user's alone.
	e, err = Edit(googleMeeting, Target{}, Change{Guests: &[]Person{}, By: organizer}, editedAt)
	if got := guestLines(t, e.ICS); err != nil || len(got) != 0 {
		t.Errorf("no guests: %v\n%s", err, strings.Join(got, "\n"))
	}

	// A new event with guests is by the user.
	_, data := newEvent(t, Change{
		Title: ptr("Lunch"), Guests: &[]Person{carol}, By: Person{Email: "me@example.com"},
		Time: &Time{Start: editedAt, End: editedAt.Add(time.Hour), Zone: time.UTC},
	})
	want = []string{
		"ORGANIZER:mailto:me@example.com",
		`ATTENDEE;CN="Carol, C.";ROLE=REQ-PARTICIPANT;PARTSTAT=NEEDS-ACTION;RSVP=TRUE:mailto:carol@example.com`,
	}
	if got := guestLines(t, data); !slices.Equal(got, want) {
		t.Errorf("new event:\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	if o := shown(t, data, time.UTC); o.Organizer == nil || o.Organizer.Email != "me@example.com" || len(o.People) != 1 {
		t.Errorf("reads back as %+v, %+v", o.Organizer, o.People)
	}
}

// Every occurrence of a series gets the guests, also one that was changed.
func TestSeriesGuests(t *testing.T) {
	data := ics(
		vevent("DTSTART:20261228T090000Z", "RRULE:FREQ=DAILY;COUNT=3", "SUMMARY:Standup"),
		vevent("DTSTART:20261229T100000Z", "RECURRENCE-ID:20261229T090000Z", "SUMMARY:Standup"),
	)
	e, err := Edit(data, Target{"20261228T090000", All}, Change{Guests: &[]Person{guest}, By: organizer}, editedAt)
	if err != nil {
		t.Fatal(err)
	}
	if n := strings.Count(strings.Join(unfold(e.ICS), "\n"), "mailto:bob@example.com"); n != 2 {
		t.Errorf("bob is there %d times, want in both:\n%s", n, e.ICS)
	}
}

func TestPersonLineQuotes(t *testing.T) {
	got := personLine("ATTENDEE", Person{Name: `Bob "B" Brown: boss`, Email: "bob@example.com"})
	if got != `ATTENDEE;CN="Bob B Brown: boss":mailto:bob@example.com` {
		t.Errorf("personLine = %s", got)
	}
}
