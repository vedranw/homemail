package api

import (
	"context"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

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
		{ID: 1, CalendarID: 2, ICS: event("DTSTART:20261221T080000Z", "DTEND:20261221T090000Z", "SUMMARY:Dentist", "LOCATION:Main Street 1", "STATUS:TENTATIVE")},
		{ID: 3, CalendarID: 2, ICS: event("DTSTART;VALUE=DATE:20241224", "RRULE:FREQ=YEARLY", "SUMMARY:Eve", "DESCRIPTION:Tree")},
	}}
	rec := do(t, db, nil, newRequest(http.MethodGet, "/api/calendar/events?from=2026-12-21&to=2026-12-28&tz=Europe/Zagreb", ""))
	want := `{"events":[{"event":1,"calendar":2,"title":"Dentist","description":"","location":"Main Street 1",` +
		`"start":"2026-12-21T09:00:00+01:00","end":"2026-12-21T10:00:00+01:00","all_day":false,"repeats":false,"tentative":true},` +
		`{"event":3,"calendar":2,"title":"Eve","description":"Tree","location":"",` +
		`"start":"2026-12-24","end":"2026-12-25","all_day":true,"repeats":true,"tentative":false}]}`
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
	for _, path := range []string{"/api/calendars", "/api/calendar/events?from=2026-12-21&to=2026-12-28"} {
		if rec := do(t, &fakeStore{noTestLogin: true}, nil, newRequest(http.MethodGet, path, "")); rec.Code != http.StatusUnauthorized {
			t.Errorf("%s: %d, want 401", path, rec.Code)
		}
	}
}
