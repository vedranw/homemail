package store

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestCalendars(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	jane, err := s.UpsertAccount(ctx, "jane@example.com", "imap.gmail.com")
	if err != nil {
		t.Fatal(err)
	}
	bob, err := s.UpsertAccount(ctx, "bob@example.com", "imap.gmail.com")
	if err != nil {
		t.Fatal(err)
	}
	save := func(account int64, list ...CalendarInfo) []Calendar {
		t.Helper()
		got, err := s.SaveCalendars(ctx, account, list)
		if err != nil {
			t.Fatal(err)
		}
		return got
	}

	// Those to write to come first, then by name.
	cals := save(jane, CalendarInfo{URL: "/h", Name: "Holidays", ReadOnly: true}, CalendarInfo{URL: "/w", Name: "work", Color: "#112233"}, CalendarInfo{URL: "/j", Name: "Jane"})
	var names []string
	for _, c := range cals {
		names = append(names, c.Name)
	}
	if want := []string{"Jane", "work", "Holidays"}; !slices.Equal(names, want) {
		t.Fatalf("calendars %q, want %q", names, want)
	}
	home, work := cals[0], cals[1]
	if work.Color != "#112233" || !cals[2].ReadOnly || !work.SyncedAt.IsZero() {
		t.Errorf("stored %+v", cals)
	}
	bobs := save(bob, CalendarInfo{URL: "/j", Name: "Bob"})[0]

	at := func(day int) time.Time { return time.Date(2026, 12, day, 12, 0, 0, 0, time.UTC) }
	events := []EventData{
		{Href: "/j/1", ETag: "v1", ICS: []byte("one"), Start: at(1), End: at(2)},
		{Href: "/j/2", ETag: "v1", ICS: []byte("long"), Start: at(1), End: at(20)},
		{Href: "/j/3", ETag: "v1", ICS: []byte("forever"), Start: at(5)},
		{Href: "/j/4", ETag: "v1", ICS: []byte("later"), Start: at(15), End: at(16)},
		{Href: "/j/5", ETag: "v1", ICS: []byte("unreadable \x00\xff")},
	}
	if err := s.SaveEvents(ctx, home.ID, events); err != nil {
		t.Fatal(err)
	}
	if err := s.SaveEvents(ctx, bobs.ID, []EventData{{Href: "/j/1", ETag: "b", ICS: []byte("bob's"), Start: at(1), End: at(30)}}); err != nil {
		t.Fatal(err)
	}
	between := func(accounts []int64, from, to time.Time) []string {
		t.Helper()
		list, err := s.EventsBetween(ctx, accounts, from, to)
		if err != nil {
			t.Fatal(err)
		}
		var got []string
		for _, e := range list {
			got = append(got, string(e.ICS))
		}
		return got
	}
	if got, want := between([]int64{jane}, at(10), at(14)), []string{"long", "forever"}; !slices.Equal(got, want) {
		t.Errorf("10 to 14: %q, want %q", got, want)
	}
	if got, want := between([]int64{jane, bob}, at(16), at(17)), []string{"long", "forever", "later", "bob's"}; !slices.Equal(got, want) {
		t.Errorf("16 to 17 of both: %q, want %q", got, want)
	}
	if got := between(nil, at(1), at(30)); got != nil {
		t.Errorf("without an account: %q", got)
	}

	// A new version takes the place of the old one.
	if err := s.SaveEvents(ctx, home.ID, []EventData{{Href: "/j/1", ETag: "v2", ICS: []byte("moved"), Start: at(12), End: at(13)}}); err != nil {
		t.Fatal(err)
	}
	if n, err := s.DeleteEvents(ctx, home.ID, []string{"/j/2", "/j/5", "/j/none"}); err != nil || n != 2 {
		t.Errorf("deleted %d, %v, want 2", n, err)
	}
	etags, err := s.EventETags(ctx, home.ID)
	if err != nil || len(etags) != 3 || etags["/j/1"] != "v2" {
		t.Errorf("etags %v, %v", etags, err)
	}

	// How far the sync got is kept, also when the name changes; the gone
	// calendar goes with its events, and Bob's stays.
	if err := s.CalendarSynced(ctx, home, "c1", "t1"); err != nil {
		t.Fatal(err)
	}
	cals = save(jane, CalendarInfo{URL: "/j", Name: "Home"})
	if len(cals) != 1 || cals[0].ID != home.ID || cals[0].Name != "Home" || cals[0].CTag != "c1" || cals[0].SyncToken != "t1" || cals[0].SyncedAt.IsZero() {
		t.Errorf("after the sync: %+v", cals)
	}
	if list, err := s.ListCalendars(ctx, []int64{jane, bob}); err != nil || len(list) != 2 {
		t.Errorf("both accounts: %+v, %v", list, err)
	}

	// A second sync that began before the first one ended does not know
	// whose events were stored last: the next one starts over.
	if err := s.CalendarSynced(ctx, home, "c0", "t0"); err != nil {
		t.Fatal(err)
	}
	if list, err := s.ListCalendars(ctx, []int64{jane}); err != nil || list[0].CTag != "" || list[0].SyncToken != "" {
		t.Errorf("after two syncs at once: %+v, %v", list, err)
	}

	if err := s.DeleteAccount(ctx, bob); err != nil {
		t.Fatal(err)
	}
	var n int
	if err := s.pool.QueryRow(ctx, `SELECT count(*) FROM calendar_events WHERE calendar_id = $1`, bobs.ID).Scan(&n); err != nil || n != 0 {
		t.Errorf("%d events of a removed account left, %v", n, err)
	}
}

func TestGetEvent(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	account, err := s.UpsertAccount(ctx, "jane@example.com", "imap.gmail.com")
	if err != nil {
		t.Fatal(err)
	}
	cals, err := s.SaveCalendars(ctx, account, []CalendarInfo{{URL: "/j", Name: "Jane", ReadOnly: true}})
	if err != nil {
		t.Fatal(err)
	}
	at := time.Date(2026, 12, 21, 9, 0, 0, 0, time.UTC)
	if err := s.SaveEvents(ctx, cals[0].ID, []EventData{{Href: "/j/1", ETag: "v1", ICS: []byte("one"), Start: at, End: at}}); err != nil {
		t.Fatal(err)
	}
	list, err := s.EventsBetween(ctx, []int64{account}, at, at.Add(time.Hour))
	if err != nil || len(list) != 1 || list[0].Href != "/j/1" || list[0].ETag != "v1" {
		t.Fatalf("EventsBetween = %+v, %v", list, err)
	}

	e, c, err := s.GetEvent(ctx, list[0].ID)
	if err != nil || e.CalendarID != cals[0].ID || e.Href != "/j/1" || e.ETag != "v1" || string(e.ICS) != "one" ||
		c.AccountID != account || c.URL != "/j" || !c.ReadOnly {
		t.Errorf("GetEvent = %+v in %+v, %v", e, c, err)
	}
	if _, _, err := s.GetEvent(ctx, list[0].ID+100); !errors.Is(err, ErrNotFound) {
		t.Errorf("GetEvent of none: %v, want ErrNotFound", err)
	}
	if _, err := s.GetCalendar(ctx, cals[0].ID+100); !errors.Is(err, ErrNotFound) {
		t.Errorf("GetCalendar of none: %v, want ErrNotFound", err)
	}
}

func TestEventsWithUID(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	account, err := s.UpsertAccount(ctx, "jane@example.com", "imap.gmail.com")
	if err != nil {
		t.Fatal(err)
	}
	other, err := s.UpsertAccount(ctx, "bob@example.com", "imap.gmail.com")
	if err != nil {
		t.Fatal(err)
	}
	cals, err := s.SaveCalendars(ctx, account, []CalendarInfo{{URL: "/j/holidays", Name: "Holidays", ReadOnly: true}, {URL: "/j/home", Name: "Jane"}})
	if err != nil {
		t.Fatal(err)
	}
	byURL := map[string]int64{}
	for _, c := range cals {
		byURL[c.URL] = c.ID
	}
	bobs, err := s.SaveCalendars(ctx, other, []CalendarInfo{{URL: "/b", Name: "Bob"}})
	if err != nil {
		t.Fatal(err)
	}
	at := time.Date(2027, 1, 5, 11, 0, 0, 0, time.UTC)
	long := "UID:" + strings.Repeat("x", 70) + "@google.com"
	event := func(href, uid string) EventData {
		return EventData{Href: href, ETag: "v1", ICS: []byte("BEGIN:VEVENT\r\n" + uid + "\r\nEND:VEVENT\r\n"), Start: at, End: at}
	}
	// A long UID goes on over the next line, after 75 bytes.
	folded := long[:75] + "\r\n " + long[75:]
	if err := s.SaveEvents(ctx, byURL["/j/home"], []EventData{event("/j/home/1", "UID:lunch@example.com"), event("/j/home/2", folded)}); err != nil {
		t.Fatal(err)
	}
	if err := s.SaveEvents(ctx, byURL["/j/holidays"], []EventData{event("/j/holidays/1", "UID:lunch@example.com")}); err != nil {
		t.Fatal(err)
	}
	if err := s.SaveEvents(ctx, bobs[0].ID, []EventData{event("/b/1", "UID:lunch@example.com")}); err != nil {
		t.Fatal(err)
	}

	list, err := s.EventsWithUID(ctx, account, "lunch@example.com")
	if err != nil || len(list) != 2 || list[0].Href != "/j/home/1" || list[1].Href != "/j/holidays/1" {
		t.Errorf("EventsWithUID = %+v, %v; want Jane's two, the one that can be changed first", list, err)
	}
	if list, err := s.EventsWithUID(ctx, account, strings.TrimPrefix(long, "UID:")); err != nil || len(list) != 1 || list[0].Href != "/j/home/2" {
		t.Errorf("a long UID: %+v, %v", list, err)
	}
	for _, uid := range []string{"", "dinner@example.com"} {
		if list, err := s.EventsWithUID(ctx, account, uid); err != nil || len(list) != 0 {
			t.Errorf("EventsWithUID(%q) = %+v, %v", uid, list, err)
		}
	}
}
