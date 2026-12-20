package api

import (
	"bufio"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/vedranw/homemail/internal/events"
)

// openStream connects to /api/events on a real test server and returns its
// lines as they come.
func openStream(t *testing.T, b *events.Broker) (*http.Response, <-chan string) {
	t.Helper()
	// Account 3 is the logged-in user's; 4 is another user's.
	accts := &fakeAccounts{list: []*Account{{ID: 3, Owner: testUser.ID}, {ID: 4, Owner: testUser.ID + 1}}}
	srv := httptest.NewServer(testEnv{broker: b, accounts: accts}.router())
	t.Cleanup(srv.Close)

	req, err := http.NewRequest(http.MethodGet, srv.URL+"/api/events", nil)
	if err != nil {
		t.Fatal(err)
	}
	req.AddCookie(&http.Cookie{Name: sessionCookie, Value: testToken}) // logged in
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { resp.Body.Close() })

	lines := make(chan string)
	go func() {
		defer close(lines)
		sc := bufio.NewScanner(resp.Body)
		for sc.Scan() {
			lines <- sc.Text()
		}
	}()
	return resp, lines
}

// next returns the next line, or fails if none comes soon.
func next(t *testing.T, lines <-chan string) string {
	t.Helper()
	select {
	case line, ok := <-lines:
		if !ok {
			t.Fatal("the stream ended")
		}
		return line
	case <-time.After(5 * time.Second):
		t.Fatal("no line within 5 s")
		return ""
	}
}

func TestEventStream(t *testing.T) {
	b := &events.Broker{}
	resp, lines := openStream(t, b)

	if ct := resp.Header.Get("Content-Type"); ct != "text/event-stream" {
		t.Errorf("Content-Type = %q, want text/event-stream", ct)
	}
	// The first lines come at once, before any event: the browser knows it is
	// connected.
	if line := next(t, lines); line != "retry: 3000" {
		t.Errorf("first line = %q, want the retry setting", line)
	}
	next(t, lines) // the blank line that ends it

	// Another user's mail is none of this one's business: only the second
	// event comes.
	b.Publish(events.Event{Name: "sync", Data: events.SyncDone{Account: 4, New: 5}})
	b.Publish(events.Event{Name: "sync", Data: events.SyncDone{Account: 3, New: 2, Updated: 1}})

	if line := next(t, lines); line != "event: sync" {
		t.Errorf("line = %q, want event: sync", line)
	}
	if line, want := next(t, lines), `data: {"account":3,"new":2,"updated":1,"removed":0,"failed":false}`; line != want {
		t.Errorf("line = %q, want %q", line, want)
	}
	if line := next(t, lines); line != "" {
		t.Errorf("line = %q, want the blank line that ends an event", line)
	}
}

// Every kind of event about an account goes to its owner only. A kind that
// eventAccount does not know would go to everybody.
func TestEventsAreAboutAnAccount(t *testing.T) {
	for _, data := range []any{
		events.SyncDone{Account: 4}, events.MailboxSynced{Account: 4}, events.CalendarSynced{Account: 4},
	} {
		if id, about := eventAccount(events.Event{Data: data}); !about || id != 4 {
			t.Errorf("eventAccount(%T) = %d, %v; want 4, true", data, id, about)
		}
	}
}

func TestEventStreamEndsWhenTheServerStops(t *testing.T) {
	b := &events.Broker{}
	_, lines := openStream(t, b)
	next(t, lines)
	next(t, lines)

	b.Close() // what the server does on shutdown

	select {
	case line, ok := <-lines:
		if ok {
			t.Errorf("got %q, want the stream to end", line)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the stream is still open 5 s after the broker closed; Shutdown would hang on it")
	}
}

func TestNoEventsRouteWithoutBroker(t *testing.T) {
	rec := testEnv{}.do(t, newRequest(http.MethodGet, "/api/events", ""))
	if rec.Code != http.StatusNotFound || !strings.Contains(rec.Body.String(), "not found") {
		t.Errorf("status = %d, want 404 without a broker", rec.Code)
	}
}
