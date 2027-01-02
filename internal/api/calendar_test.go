package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/vedranw/homemail/internal/caldav"
	"github.com/vedranw/homemail/internal/calendar"
	"github.com/vedranw/homemail/internal/store"
)

func (f *fakeStore) ListCalendars(context.Context, []int64) ([]store.Calendar, error) {
	return f.calendars, nil
}

func (f *fakeStore) EventsBetween(_ context.Context, accounts []int64, _, _ time.Time) ([]store.CalendarEvent, error) {
	f.calAccounts = accounts
	return f.calEvents, nil
}

func TestListCalendars(t *testing.T) {
	db := &fakeStore{calendars: []store.Calendar{
		{ID: 1, AccountID: testAccountID, CalendarInfo: store.CalendarInfo{URL: "https://example.com/secret", Name: "Jane", Color: "#112233"}, SyncedAt: time.Unix(0, 0)},
		{ID: 2, AccountID: testAccountID, CalendarInfo: store.CalendarInfo{Name: "Holidays", ReadOnly: true}},
	}}
	rec := do(t, db, nil, newRequest(http.MethodGet, "/api/calendars", ""))
	want := `{"calendars":[{"id":1,"account":7,"name":"Jane","color":"#112233","read_only":false,"synced_at":"1970-01-01T00:00:00Z"},` +
		`{"id":2,"account":7,"name":"Holidays","color":"","read_only":true,"synced_at":null}]}`
	if rec.Code != http.StatusOK || rec.Body.String() != want {
		t.Errorf("%d %s\nwant %s", rec.Code, rec.Body, want)
	}
}

func TestListEvents(t *testing.T) {
	event := func(lines ...string) []byte {
		return []byte("BEGIN:VCALENDAR\r\nBEGIN:VEVENT\r\n" + strings.Join(lines, "\r\n") + "\r\nEND:VEVENT\r\nEND:VCALENDAR\r\n")
	}
	db := &fakeStore{calEvents: []store.CalendarEvent{
		{ID: 1, CalendarID: 2, ETag: `"v7"`, ICS: event("DTSTART:20261221T080000Z", "DTEND:20261221T090000Z", "SUMMARY:Dentist", "LOCATION:Main Street 1", "STATUS:TENTATIVE", "ATTENDEE:mailto:bob@example.com")},
		{ID: 3, CalendarID: 2, ICS: event("DTSTART;VALUE=DATE:20241224", "RRULE:FREQ=YEARLY", "SUMMARY:Eve", "DESCRIPTION:Tree")},
	}}
	rec := do(t, db, nil, newRequest(http.MethodGet, "/api/calendar/events?from=2026-12-21&to=2026-12-28&tz=Europe/Zagreb", ""))
	want := `{"events":[{"event":1,"calendar":2,"title":"Dentist","description":"","location":"Main Street 1",` +
		`"start":"2026-12-21T09:00:00+01:00","end":"2026-12-21T10:00:00+01:00","all_day":false,"repeats":false,"guests":true,"tentative":true,"organizer":null,"attendees":[{"name":"","email":"bob@example.com","answer":"needs-action"}],"role":"","occurrence":"","repeat":null,"version":"\"v7\""},` +
		`{"event":3,"calendar":2,"title":"Eve","description":"Tree","location":"",` +
		`"start":"2026-12-24","end":"2026-12-25","all_day":true,"repeats":true,"guests":false,"tentative":false,"organizer":null,"attendees":[],"role":"","occurrence":"20261224","repeat":{"freq":"yearly","interval":1},"version":""}]}`
	if rec.Code != http.StatusOK || rec.Body.String() != want {
		t.Errorf("%d %s\nwant %s", rec.Code, rec.Body, want)
	}
	if !slices.Equal(db.calAccounts, []int64{testAccountID}) {
		t.Errorf("asked about the accounts %v, want the user's own", db.calAccounts)
	}

	for _, query := range []string{"", "from=2026-12-21", "from=2026-12-21&to=21.12.2026", "from=2026-12-21&to=2026-12-21",
		"from=2026-12-21&to=2028-12-21", "from=2026-12-21&to=2026-12-28&tz=Mars", "from=2026-12-21&to=2026-12-28&tz=Local"} {
		if rec := do(t, db, nil, newRequest(http.MethodGet, "/api/calendar/events?"+query, "")); rec.Code != http.StatusBadRequest {
			t.Errorf("?%s: %d, want 400", query, rec.Code)
		}
	}
}

func TestCalendarNeedsLogin(t *testing.T) {
	for _, req := range []string{"GET /api/calendars", "GET /api/calendar/events?from=2026-12-21&to=2026-12-28",
		"POST /api/calendar/events", "PATCH /api/calendar/events/1", "DELETE /api/calendar/events/1"} {
		method, path, _ := strings.Cut(req, " ")
		if rec := do(t, &fakeStore{noTestLogin: true}, nil, newRequest(method, path, "{}")); rec.Code != http.StatusUnauthorized {
			t.Errorf("%s: %d, want 401", req, rec.Code)
		}
	}
}

func (f *fakeStore) GetCalendar(_ context.Context, id int64) (store.Calendar, error) {
	for _, c := range f.calendars {
		if c.ID == id {
			return c, nil
		}
	}
	return store.Calendar{}, store.ErrNotFound
}

func (f *fakeStore) GetEvent(ctx context.Context, id int64) (store.CalendarEvent, store.Calendar, error) {
	for _, e := range f.calEvents {
		if e.ID == id {
			c, err := f.GetCalendar(ctx, e.CalendarID)
			return e, c, err
		}
	}
	return store.CalendarEvent{}, store.Calendar{}, store.ErrNotFound
}

func (f *fakeStore) EventsWithUID(_ context.Context, accountID int64, uid string) ([]store.CalendarEvent, error) {
	var list []store.CalendarEvent
	for _, e := range f.calEvents {
		for _, c := range f.calendars {
			if c.ID == e.CalendarID && c.AccountID == accountID && strings.Contains(string(e.ICS), "UID:"+uid) {
				list = append(list, e)
			}
		}
	}
	return list, nil
}

// fakeCalendar writes down the changes it is asked for.
type fakeCalendar struct {
	did []string
	err error
}

func (f *fakeCalendar) Answer(_ context.Context, _ store.Calendar, e store.CalendarEvent, a calendar.Answer) error {
	return f.note("answer "+string(a), e.ID, calendar.Change{})
}

func (f *fakeCalendar) note(what string, id int64, ch calendar.Change) error {
	for _, field := range []struct {
		name string
		text *string
	}{{"title", ch.Title}, {"location", ch.Location}, {"description", ch.Description}} {
		if field.text != nil {
			what += fmt.Sprintf(" %s=%q", field.name, *field.text)
		}
	}
	if ch.Repeat != nil {
		what += fmt.Sprintf(" %s/%d%v until %s or %d", ch.Repeat.Freq, ch.Repeat.Interval, ch.Repeat.Days, ch.Repeat.Until.Format(time.DateOnly), ch.Repeat.Count)
	}
	if tm := ch.Time; tm != nil {
		what += fmt.Sprintf(" %s..%s %v %s", tm.Start.UTC().Format(time.RFC3339), tm.End.UTC().Format(time.RFC3339), tm.AllDay, tm.Zone)
	}
	if ch.Guests != nil {
		var emails []string
		for _, g := range *ch.Guests {
			emails = append(emails, strings.TrimSpace(g.Name+" "+g.Email))
		}
		what += " guests=[" + strings.Join(emails, ", ") + "]"
	}
	f.did = append(f.did, fmt.Sprintf("%d: %s", id, what))
	return f.err
}

func (f *fakeCalendar) Create(_ context.Context, c store.Calendar, ch calendar.Change) error {
	return f.note("create", c.ID, ch)
}

func (f *fakeCalendar) Change(_ context.Context, _ store.Calendar, e store.CalendarEvent, at calendar.Target, ch calendar.Change) error {
	return f.note(strings.TrimSpace("change "+string(at.Scope)+" "+at.Occurrence), e.ID, ch)
}

func (f *fakeCalendar) Delete(_ context.Context, _ store.Calendar, e store.CalendarEvent, at calendar.Target) error {
	return f.note(strings.TrimSpace("delete "+string(at.Scope)+" "+at.Occurrence), e.ID, calendar.Change{})
}

func TestChangeEvents(t *testing.T) {
	const other = testAccountID + 1 // of nobody here
	db := &fakeStore{
		calendars: []store.Calendar{
			{ID: 1, AccountID: testAccountID},
			{ID: 2, AccountID: testAccountID, CalendarInfo: store.CalendarInfo{ReadOnly: true}},
			{ID: 3, AccountID: other},
		},
		calEvents: []store.CalendarEvent{
			{ID: 11, CalendarID: 1, ETag: `"v7"`}, {ID: 12, CalendarID: 2}, {ID: 13, CalendarID: 3},
		},
	}
	const events = "/api/calendar/events"
	const at = `"start":"2026-12-21T09:00:00+01:00","end":"2026-12-21T10:00:00+01:00"`
	for _, tt := range []struct {
		req, body string
		err       error // of the calendar
		status    int
		code      string // of the error
		did       string
	}{
		{"POST " + events, `{"calendar":1,"title":"Dentist","location":"Main Street 1",` + at + `,"tz":"Europe/Zagreb"}`, nil, 201, "",
			`1: create title="Dentist" location="Main Street 1" 2026-12-21T08:00:00Z..2026-12-21T09:00:00Z false Europe/Zagreb`},
		{"POST " + events, `{"calendar":1,"title":"Trip","all_day":true,"start":"2026-12-24","end":"2026-12-26"}`, nil, 201, "",
			`1: create title="Trip" 2026-12-24T00:00:00Z..2026-12-26T00:00:00Z true UTC`},
		{"POST " + events, `{"calendar":1,"title":"Trip"}`, nil, 400, "", ""},
		{"POST " + events, `{"calendar":1,"start":"2026-12-24","end":"2026-12-26"}`, nil, 400, "", ""},
		{"POST " + events, `{"calendar":1,"all_day":true,"start":"2026-12-24","end":"2026-12-24"}`, nil, 400, "event_ends_before", ""},
		{"POST " + events, `{"calendar":1,"start":"2026-12-21T09:00:00+01:00","end":"2026-12-21T08:30:00+01:00"}`, nil, 400, "event_ends_before", ""},
		{"POST " + events, `{"calendar":1,"tz":"Mars",` + at + `}`, nil, 400, "", ""},
		{"POST " + events, `{"calendar":2,` + at + `}`, nil, 409, "calendar_read_only", ""},
		{"POST " + events, `{"calendar":3,` + at + `}`, nil, 404, "calendar_not_found", ""},
		{"POST " + events, `{"calendar":4,` + at + `}`, nil, 404, "calendar_not_found", ""},
		{"POST " + events, `{"calendar":1,` + at + `}`, &caldav.StatusError{Method: "PUT", Code: 403}, 502, "calendar_refused", `1: create 2026-12-21T08:00:00Z..2026-12-21T09:00:00Z false UTC`},

		{"POST " + events, `{"calendar":1,` + at + `,"repeat":{"freq":"weekly","interval":2,"days":["MO","SU"],"until":"2027-06-30"}}`, nil, 201, "",
			`1: create weekly/2[Monday Sunday] until 2027-06-30 or 0 2026-12-21T08:00:00Z..2026-12-21T09:00:00Z false UTC`},
		{"POST " + events, `{"calendar":1,` + at + `,"repeat":{"freq":"never"}}`, nil, 201, "", `1: create 2026-12-21T08:00:00Z..2026-12-21T09:00:00Z false UTC`},
		{"POST " + events, `{"calendar":1,` + at + `,"repeat":{"freq":"other"}}`, nil, 400, "", ""},
		{"POST " + events, `{"calendar":1,` + at + `,"repeat":{"freq":"weekly","days":["Monday"]}}`, nil, 400, "", ""},
		{"POST " + events, `{"calendar":1,` + at + `,"repeat":{"freq":"daily","days":["MO"]}}`, nil, 400, "", ""},
		{"POST " + events, `{"calendar":1,` + at + `,"repeat":{"freq":"daily","interval":1000}}`, nil, 400, "", ""},
		{"POST " + events, `{"calendar":1,` + at + `,"repeat":{"freq":"daily","count":-1}}`, nil, 400, "", ""},
		{"POST " + events, `{"calendar":1,` + at + `,"repeat":{"freq":"daily","count":3,"until":"2027-06-30"}}`, nil, 400, "", ""},
		{"POST " + events, `{"calendar":1,` + at + `,"repeat":{"freq":"daily","until":"2020-06-30"}}`, calendar.ErrNever, 400, "event_never",
			`1: create daily/0[] until 2020-06-30 or 0 2026-12-21T08:00:00Z..2026-12-21T09:00:00Z false UTC`},

		{"PATCH " + events + "/11", `{"title":"x","occurrence":"20261222T080000","scope":"this"}`, nil, 204, "", `11: change this 20261222T080000 title="x"`},
		{"PATCH " + events + "/11", `{"repeat":{"freq":"never"},"occurrence":"20261222T080000","scope":"following"}`, nil, 204, "",
			`11: change following 20261222T080000 never/0[] until 0001-01-01 or 0`},
		{"PATCH " + events + "/11", `{"repeat":{"freq":"daily"},"occurrence":"20261222T080000","scope":"this"}`, nil, 400, "", ""},
		{"PATCH " + events + "/11", `{"title":"x","scope":"some"}`, nil, 400, "", ""},
		{"PATCH " + events + "/11", `{"occurrence":"20261222T080000","scope":"this"}`, nil, 400, "", ""},
		{"PATCH " + events + "/11", `{"title":"x"}`, calendar.ErrOccurrence, 404, "event_not_found", `11: change title="x"`},
		{"PATCH " + events + "/11", `{"title":"x"}`, calendar.ErrRule, 409, "event_rule", `11: change title="x"`},
		{"PATCH " + events + "/11", `{"title":"","version":"\"v7\""}`, nil, 204, "", `11: change title=""`},
		{"PATCH " + events + "/11", `{"description":"Bring the card",` + at + `}`, nil, 204, "",
			`11: change description="Bring the card" 2026-12-21T08:00:00Z..2026-12-21T09:00:00Z false UTC`},
		{"PATCH " + events + "/11", `{"title":"x","version":"\"v6\""}`, nil, 409, "event_changed", ""},
		{"PATCH " + events + "/11", `{}`, nil, 400, "", ""},
		{"PATCH " + events + "/11", `{"calendar":2}`, nil, 400, "", ""},
		{"PATCH " + events + "/11", `{"start":"2026-12-21T09:00:00+01:00"}`, nil, 400, "", ""},
		{"PATCH " + events + "/12", `{"title":"x"}`, nil, 409, "calendar_read_only", ""},
		{"PATCH " + events + "/13", `{"title":"x"}`, nil, 404, "event_not_found", ""},
		{"PATCH " + events + "/14", `{"title":"x"}`, nil, 404, "event_not_found", ""},
		{"PATCH " + events + "/x", `{"title":"x"}`, nil, 400, "", ""},
		{"PATCH " + events + "/11", `{"title":"x"}`, caldav.ErrChanged, 409, "event_changed", `11: change title="x"`},
		{"PATCH " + events + "/11", `{"title":"x"}`, caldav.ErrGone, 404, "event_not_found", `11: change title="x"`},
		{"PATCH " + events + "/11", `{"title":"x"}`, calendar.ErrRepeats, 409, "event_repeats", `11: change title="x"`},
		{"PATCH " + events + "/11", `{"title":"x"}`, calendar.ErrGuests, 409, "event_guests", `11: change title="x"`},
		{"PATCH " + events + "/11", `{"title":"x"}`, calendar.ErrNotEditable, 409, "event_not_editable", `11: change title="x"`},
		{"PATCH " + events + "/11", `{"title":"x"}`, caldav.ErrRefused, 502, "calendar_refused", `11: change title="x"`},
		{"PATCH " + events + "/11", `{"title":"x"}`, context.DeadlineExceeded, 502, "calendar_no_answer", `11: change title="x"`},

		{"DELETE " + events + "/11", "", nil, 204, "", "11: delete"},
		{"DELETE " + events + "/11?occurrence=20261222T080000&scope=following", "", nil, 204, "", "11: delete following 20261222T080000"},
		{"DELETE " + events + "/11?scope=some", "", nil, 400, "", ""},
		{"DELETE " + events + "/11?version=%22v7%22", "", nil, 204, "", "11: delete"},
		{"DELETE " + events + "/11?version=%22v6%22", "", nil, 409, "event_changed", ""},
		{"DELETE " + events + "/12", "", nil, 409, "calendar_read_only", ""},
		{"DELETE " + events + "/13", "", nil, 404, "event_not_found", ""},
	} {
		method, path, _ := strings.Cut(tt.req, " ")
		cal := &fakeCalendar{err: tt.err}
		rec := testEnv{db: db, calendar: cal}.do(t, newRequest(method, path, tt.body))
		var answer errorResponse
		_ = json.Unmarshal(rec.Body.Bytes(), &answer)
		if did := strings.Join(cal.did, "; "); rec.Code != tt.status || answer.Code != tt.code || did != tt.did {
			t.Errorf("%s %s:\n%d %s, did %q\nwant %d %s, %q", tt.req, tt.body, rec.Code, rec.Body, did, tt.status, tt.code, tt.did)
		}
	}

	// An account without a calendar server, such as one that was moved.
	rec := testEnv{db: db}.do(t, newRequest(http.MethodDelete, events+"/11", ""))
	if rec.Code != http.StatusConflict {
		t.Errorf("no calendar server: %d %s, want 409", rec.Code, rec.Body)
	}
}
