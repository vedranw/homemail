package main

import (
	"cmp"
	"context"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/vedranw/homemail/internal/caldav"
	"github.com/vedranw/homemail/internal/calendar"
)

// event is a made-up event, a number of days from today.
type event struct {
	title, location, description string
	day                          int    // from today
	at                           string // "09:30", or "" for all day
	lasts                        time.Duration
	repeat                       string // an RRULE
	tentative                    bool
	uid                          string   // "" for one made of the calendar and the place in it
	people                       []string // its ORGANIZER and ATTENDEE lines
}

// boardGames is an event Sam invites Jane to: in her calendar, as Google
// puts one there, and in the mail of the invitation.
var boardGames = event{
	title: "Board game night", location: "Sam's place", day: 2, at: "19:00", lasts: 3 * hour, uid: "board-games",
	people: []string{
		"ORGANIZER;CN=Sam Rivera:mailto:sam.rivera@example.com",
		"ATTENDEE;CN=Sam Rivera;PARTSTAT=ACCEPTED:mailto:sam.rivera@example.com",
		"ATTENDEE;CN=Jane Doe;PARTSTAT=NEEDS-ACTION;RSVP=TRUE:mailto:jane.doe@example.com",
		"ATTENDEE;CN=Tom Becker;PARTSTAT=ACCEPTED:mailto:tom.becker@example.net",
		"ATTENDEE;CN=Maria Lopez;PARTSTAT=TENTATIVE:mailto:maria.lopez@example.org",
	},
}

// calendars gives the account its calendars, through the same sync as real
// ones: demoCalendars plays the server.
func (d demo) calendars(ctx context.Context, account int64) error {
	_, err := calendar.Sync(ctx, demoCalendars{now: d.now}, d.st, account, slog.New(slog.DiscardHandler))
	return err
}

type demoCalendars struct{ now time.Time }

var calendarEvents = map[string][]event{
	"personal": {
		{title: "Morning run", location: "River path", day: -21, at: "07:00", lasts: 45 * time.Minute, repeat: "FREQ=WEEKLY;BYDAY=TU,TH,SA"},
		{title: "Dentist", location: "Dr. Patel's Office, Main Street 12", day: 2, at: "09:30", lasts: time.Hour,
			description: "Bring the insurance card.\nReschedule: https://clinic.example/appointments"},
		{title: "Dinner with Maria", location: "Casa do Alentejo", day: 0, at: "19:30", lasts: 2 * hour},
		{title: "Concert", location: "City Hall", day: 9, at: "20:00", lasts: 5 * hour, tentative: true},
		{title: "Lisbon", location: "Alfama", day: 24, lasts: 5 * day, description: "The flat is booked, the tickets are in the mail from Maria."},
		boardGames,
	},
	"work": {
		{title: "Standup", day: -60, at: "09:00", lasts: 15 * time.Minute, repeat: "FREQ=WEEKLY;BYDAY=MO,TU,WE,TH,FR",
			description: `Daily, <b>15 minutes</b>.<br><a href="https://meet.example/standup">Join the call</a>`},
		{title: "Quarterly review", location: "Room 4", day: 0, at: "14:00", lasts: 90 * time.Minute},
		{title: "Planning", location: "Room 2", day: 5, at: "11:00", lasts: 2 * hour, repeat: "FREQ=WEEKLY;INTERVAL=2"},
	},
	"family": {
		{title: "Anna's birthday", day: 3, lasts: day, repeat: "FREQ=YEARLY"},
		{title: "Rent", day: -70, lasts: day, repeat: "FREQ=MONTHLY;BYMONTHDAY=1"},
	},
}

func (demoCalendars) Calendars(context.Context) ([]caldav.Calendar, error) {
	return []caldav.Calendar{
		{URL: "personal", Name: "Jane Doe", Color: "#3b82f6"},
		{URL: "work", Name: "Work", Color: "#16a34a"},
		{URL: "family", Name: "Family", Color: "#f59e0b", ReadOnly: true},
	}, nil
}

func (demoCalendars) Changes(_ context.Context, url, _ string) (caldav.Changes, error) {
	ch := caldav.Changes{Full: true}
	for i := range calendarEvents[url] {
		ch.Changed = append(ch.Changed, caldav.Ref{Href: fmt.Sprint(i), ETag: "1"})
	}
	return ch, nil
}

func (c demoCalendars) Get(_ context.Context, url string, hrefs []string) ([]caldav.Object, []string, error) {
	var objects []caldav.Object
	for i, e := range calendarEvents[url] {
		uid := cmp.Or(e.uid, fmt.Sprintf("%s-%d", url, i))
		objects = append(objects, caldav.Object{Href: fmt.Sprint(i), ETag: "1", Data: e.ics(uid, "", c.now)})
	}
	return objects, nil, nil
}

// ics writes the event as a calendar server would hand it out, or with a
// method as a mail brings it (iTIP). Its times have no zone, so they are
// those of whoever looks; but those of one with people are in UTC, as
// invitations are.
func (e event) ics(uid, method string, now time.Time) []byte {
	date := now.AddDate(0, 0, e.day)
	start, end := ";VALUE=DATE:"+date.Format("20060102"), ";VALUE=DATE:"+date.Add(e.lasts).Format("20060102")
	if e.at != "" {
		at, err := time.Parse("2006-01-02 15:04", date.Format("2006-01-02 ")+e.at)
		if err != nil {
			panic(err) // a typo in the list above
		}
		layout := "20060102T150405"
		if len(e.people) > 0 {
			layout += "Z"
		}
		start, end = ":"+at.Format(layout), ":"+at.Add(e.lasts).Format(layout)
	}
	text := strings.NewReplacer(`\`, `\\`, ";", `\;`, ",", `\,`, "\n", `\n`)
	lines := []string{"BEGIN:VCALENDAR", "VERSION:2.0", "PRODID:-//HomeMail//demo//EN"}
	if method != "" {
		lines = append(lines, "METHOD:"+method)
	}
	lines = append(lines, "BEGIN:VEVENT",
		"UID:"+uid+"@example.com", "DTSTAMP:20260101T000000Z", "DTSTART"+start, "DTEND"+end,
		"SUMMARY:"+text.Replace(e.title),
	)
	lines = append(lines, e.people...)
	if e.location != "" {
		lines = append(lines, "LOCATION:"+text.Replace(e.location))
	}
	if e.description != "" {
		lines = append(lines, "DESCRIPTION:"+text.Replace(e.description))
	}
	if e.repeat != "" {
		lines = append(lines, "RRULE:"+e.repeat)
	}
	if e.tentative {
		lines = append(lines, "STATUS:TENTATIVE")
	}
	lines = append(lines, "END:VEVENT", "END:VCALENDAR", "")
	return []byte(strings.Join(lines, "\r\n"))
}
