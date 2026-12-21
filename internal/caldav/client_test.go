package caldav

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
)

// server answers requests with what the test wrote down for them: the key
// is "METHOD path depth", and may go on with a part of the body.
type server struct {
	t       *testing.T
	answers map[string]string
	asked   []string
}

func (s *server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if user, pass, _ := r.BasicAuth(); user != "jane@example.com" || pass != "app-password" {
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	body, _ := io.ReadAll(r.Body)
	line := strings.TrimSpace(fmt.Sprintf("%s %s %s", r.Method, r.URL.EscapedPath(), r.Header.Get("Depth")))
	s.asked = append(s.asked, line)
	for key, answer := range s.answers {
		rest, ok := strings.CutPrefix(key, line)
		if !ok || !strings.Contains(string(body), strings.TrimSpace(rest)) {
			continue
		}
		if to, ok := strings.CutPrefix(answer, "redirect "); ok {
			w.Header().Set("Location", to)
			w.WriteHeader(http.StatusMovedPermanently)
			return
		}
		var code int
		if _, err := fmt.Sscanf(answer, "status %d", &code); err == nil {
			w.WriteHeader(code)
			return
		}
		w.WriteHeader(http.StatusMultiStatus)
		// As Google writes it: prefixes of its own for the namespaces.
		fmt.Fprintf(w, `<?xml version="1.0" encoding="UTF-8"?>
			<D:multistatus xmlns:D="DAV:" xmlns:caldav="urn:ietf:params:xml:ns:caldav"
				xmlns:cs="http://calendarserver.org/ns/" xmlns:ical="http://apple.com/ns/ical/">%s</D:multistatus>`, answer)
		return
	}
	s.t.Errorf("unexpected request %s\n%s", line, body)
	w.WriteHeader(http.StatusTeapot)
}

func start(t *testing.T, path string, answers map[string]string) (*Client, *server, string) {
	t.Helper()
	s := &server{t: t, answers: answers}
	srv := httptest.NewServer(s)
	t.Cleanup(srv.Close)
	c, err := New(Server{URL: srv.URL + path, Username: "jane@example.com", Password: "app-password"})
	if err != nil {
		t.Fatal(err)
	}
	return c, s, srv.URL
}

// found is a response with properties the server has.
func found(href, props string) string {
	return `<D:response><D:href>` + href + `</D:href><D:propstat><D:status>HTTP/1.1 200 OK</D:status><D:prop>` + props + `</D:prop></D:propstat>` +
		`<D:propstat><D:status>HTTP/1.1 404 Not Found</D:status><D:prop><D:nothing/></D:prop></D:propstat></D:response>`
}

func missing(href string) string {
	return `<D:response><D:href>` + href + `</D:href><D:status>HTTP/1.1 404 Not Found</D:status></D:response>`
}

const isCalendar = `<D:resourcetype><D:collection/><caldav:calendar/></D:resourcetype>`

func TestCalendars(t *testing.T) {
	const mayWrite = `<D:current-user-privilege-set><D:privilege><D:read/></D:privilege><D:privilege><D:write/></D:privilege></D:current-user-privilege-set>`
	const mayRead = `<D:current-user-privilege-set><D:privilege><D:read/></D:privilege></D:current-user-privilege-set>`
	c, _, base := start(t, "/dav/jane@example.com/user", map[string]string{
		"PROPFIND /dav/jane@example.com/user 0": found("/dav/jane%40example.com/user",
			`<caldav:calendar-home-set><D:href>/dav/jane%40example.com/</D:href></caldav:calendar-home-set>`),
		"PROPFIND /dav/jane%40example.com/ 1": found("/dav/jane%40example.com/", `<D:resourcetype><D:collection/></D:resourcetype>`) +
			found("/dav/jane%40example.com/events/", isCalendar+mayWrite+
				`<D:displayname>Jane</D:displayname><cs:getctag>"63"</cs:getctag><ical:calendar-color>#9FE1E7FF</ical:calendar-color>
				 <caldav:supported-calendar-component-set><caldav:comp name="VEVENT"/></caldav:supported-calendar-component-set>`) +
			found("/dav/holidays/events/", isCalendar+mayRead+`<D:displayname>Holidays</D:displayname><D:sync-token>t1</D:sync-token>`) +
			found("/dav/jane%40example.com/tasks/", isCalendar+
				`<caldav:supported-calendar-component-set><caldav:comp name="VTODO"/></caldav:supported-calendar-component-set>`),
	})

	got, err := c.Calendars(t.Context())

	want := []Calendar{
		{URL: base + "/dav/jane%40example.com/events/", Name: "Jane", Color: "#9fe1e7", CTag: `"63"`},
		{URL: base + "/dav/holidays/events/", Name: "Holidays", ReadOnly: true, CTag: "t1"},
	}
	if err != nil || !slices.Equal(got, want) {
		t.Errorf("Calendars() = %+v, %v\nwant %+v", got, err, want)
	}
}

// Other servers name the principal first, and may redirect on the way.
func TestCalendarsThroughPrincipal(t *testing.T) {
	c, _, base := start(t, "/.well-known/caldav", map[string]string{
		"PROPFIND /.well-known/caldav 0": "redirect /dav/",
		"PROPFIND /dav/ 0":               found("/dav/", `<D:current-user-principal><D:href>/dav/principals/jane/</D:href></D:current-user-principal>`),
		"PROPFIND /dav/principals/jane/ 0": found("/dav/principals/jane/",
			`<caldav:calendar-home-set><D:href>/dav/calendars/jane/</D:href></caldav:calendar-home-set>`),
		"PROPFIND /dav/calendars/jane/ 1": found("/dav/calendars/jane/home/", isCalendar),
	})
	got, err := c.Calendars(t.Context())
	if err != nil || len(got) != 1 || got[0].URL != base+"/dav/calendars/jane/home/" {
		t.Errorf("Calendars() = %+v, %v", got, err)
	}
}

func TestLoginGoesNowhereElse(t *testing.T) {
	other := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		t.Errorf("the other server was asked, with Authorization %q", r.Header.Get("Authorization"))
	}))
	defer other.Close()
	for name, answer := range map[string]string{
		"redirect":  "redirect " + other.URL + "/",
		"home":      found("/", `<caldav:calendar-home-set><D:href>`+other.URL+`/home/</D:href></caldav:calendar-home-set>`),
		"principal": found("/", `<D:current-user-principal><D:href>`+other.URL+`/me/</D:href></D:current-user-principal>`),
	} {
		c, _, _ := start(t, "/", map[string]string{"PROPFIND / 0": answer})
		if _, err := c.Calendars(t.Context()); err == nil || !strings.Contains(err.Error(), "another server") {
			t.Errorf("%s: error %v, want one about another server", name, err)
		}
	}
}

func TestErrors(t *testing.T) {
	c, _, base := start(t, "/user/jane@example.com/", nil)
	c.server.Password = "wrong"
	if _, err := c.Calendars(t.Context()); !errors.Is(err, ErrRefused) {
		t.Errorf("wrong password: %v, want ErrRefused", err)
	}
	if _, err := c.Changes(t.Context(), base+"/cal/", "t1"); !errors.Is(err, ErrRefused) {
		t.Errorf("wrong password: %v, want ErrRefused", err)
	}

	// Errors go into the log, and the address has the user's name in it.
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := c.Calendars(ctx); !errors.Is(err, context.Canceled) || strings.Contains(err.Error(), "jane") {
		t.Errorf("cancelled: %v, want context.Canceled without the address", err)
	}
	if _, err := New(Server{URL: "file:///etc/passwd"}); err == nil {
		t.Error("New took a file")
	}
}

func sorted(ch Changes) Changes {
	slices.SortFunc(ch.Changed, func(a, b Ref) int { return strings.Compare(a.Href, b.Href) })
	slices.Sort(ch.Gone)
	return ch
}

func equal(a, b Changes) bool {
	return a.Full == b.Full && a.Token == b.Token && slices.Equal(a.Changed, b.Changed) && slices.Equal(a.Gone, b.Gone)
}

func TestChanges(t *testing.T) {
	etag := func(s string) string { return `<D:getetag>` + s + `</D:getetag>` }
	const token = `<D:sync-token>%s</D:sync-token>`
	full := found("/cal/", etag("self")) + found("/cal/a.ics", etag(`"1"`)) + found("/cal/b.ics", etag(`"2"`)) + fmt.Sprintf(token, "t5")

	tests := []struct {
		name    string
		token   string
		answers map[string]string
		want    Changes
	}{
		{
			name:    "everything",
			answers: map[string]string{"REPORT /cal/ <sync-token xmlns=\"DAV:\"></sync-token>": full},
			want:    Changes{Full: true, Token: "t5", Changed: []Ref{{"/cal/a.ics", `"1"`}, {"/cal/b.ics", `"2"`}}},
		},
		{
			name:  "since a token",
			token: "t5",
			answers: map[string]string{"REPORT /cal/ >t5<": found("/cal/a.ics", etag(`"3"`)) +
				missing("/cal/b.ics") + fmt.Sprintf(token, "t6")},
			want: Changes{Token: "t6", Changed: []Ref{{"/cal/a.ics", `"3"`}}, Gone: []string{"/cal/b.ics"}},
		},
		{
			// 507 for the calendar itself: there is more. b is deleted
			// between the pages and a comes back.
			name:  "in pages",
			token: "t5",
			answers: map[string]string{
				"REPORT /cal/ >t5<": found("/cal/b.ics", etag(`"2"`)) + missing("/cal/a.ics") +
					`<D:response><D:href>/cal/</D:href><D:status>HTTP/1.1 507 Insufficient Storage</D:status></D:response>` + fmt.Sprintf(token, "t6"),
				"REPORT /cal/ >t6<": missing("/cal/b.ics") + found("/cal/a.ics", etag(`"4"`)) + fmt.Sprintf(token, "t7"),
			},
			want: Changes{Token: "t7", Changed: []Ref{{"/cal/a.ics", `"4"`}}, Gone: []string{"/cal/b.ics"}},
		},
		{
			name:  "a token the server forgot",
			token: "old",
			answers: map[string]string{
				"REPORT /cal/ >old<": "status 403",
				"REPORT /cal/ <sync-token xmlns=\"DAV:\"></sync-token>": full,
			},
			want: Changes{Full: true, Token: "t5", Changed: []Ref{{"/cal/a.ics", `"1"`}, {"/cal/b.ics", `"2"`}}},
		},
		{
			name: "a server without sync-collection",
			answers: map[string]string{
				"REPORT /cal/": "status 501",
				"PROPFIND /cal/ 1": found("/cal/", `<D:resourcetype><D:collection/></D:resourcetype>`) +
					found("/cal/a.ics", etag(`"1"`)) + found("/cal/sub/", `<D:resourcetype><D:collection/></D:resourcetype>`),
			},
			want: Changes{Full: true, Changed: []Ref{{"/cal/a.ics", `"1"`}}},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c, _, base := start(t, "/", tt.answers)
			got, err := c.Changes(t.Context(), base+"/cal/", tt.token)
			if err != nil || !equal(sorted(got), tt.want) {
				t.Errorf("Changes() = %+v, %v\nwant %+v", got, err, tt.want)
			}
		})
	}

	t.Run("a server in trouble is not asked another way", func(t *testing.T) {
		c, s, base := start(t, "/", map[string]string{"REPORT /cal/": "status 503"})
		var se *StatusError
		if _, err := c.Changes(t.Context(), base+"/cal/", "t5"); !errors.As(err, &se) || se.Code != 503 || len(s.asked) != 1 {
			t.Errorf("error %v after %d requests, want 503 after one", err, len(s.asked))
		}
	})
	t.Run("pages without an end", func(t *testing.T) {
		c, _, base := start(t, "/", map[string]string{"REPORT /cal/": `<D:response><D:href>/cal/</D:href>` +
			`<D:status>HTTP/1.1 507 Insufficient Storage</D:status></D:response>` + fmt.Sprintf(token, "t5")})
		if _, err := c.Changes(t.Context(), base+"/cal/", "t5"); err == nil {
			t.Error("no error")
		}
	})
}

func TestGet(t *testing.T) {
	data := func(etag, ics string) string {
		return `<D:getetag>` + etag + `</D:getetag><caldav:calendar-data>` + ics + `</caldav:calendar-data>`
	}
	const failed = `<D:response><D:href>/cal/broken.ics</D:href><D:status>HTTP/1.1 500 Internal Server Error</D:status></D:response>`
	c, _, base := start(t, "/", map[string]string{
		// The server writes @ where the href given to us had %40.
		"REPORT /jane%40example.com/ 1": found("/cal/x@y.ics", data(`"1"`, "BEGIN:VCALENDAR\nSUMMARY:Tea &amp; cake")) +
			missing("/cal/gone.ics") + found("/cal/not-asked-for.ics", data(`"9"`, "x")),
		"REPORT /broken/ 1": found("/cal/a.ics", data(`"1"`, "A")) + failed,
	})

	got, gone, err := c.Get(t.Context(), base+"/jane%40example.com/", []string{"/cal/x%40y.ics", "/cal/gone.ics"})
	if err != nil || len(got) != 1 || got[0].Href != "/cal/x%40y.ics" || got[0].ETag != `"1"` ||
		string(got[0].Data) != "BEGIN:VCALENDAR\nSUMMARY:Tea & cake" || !slices.Equal(gone, []string{"/cal/gone.ics"}) {
		t.Errorf("Get() = %+v, %q, %v", got, gone, err)
	}

	// What the server fails to give is not gone.
	got, gone, err = c.Get(t.Context(), base+"/broken/", []string{"/cal/a.ics", "/cal/broken.ics", "/cal/silent.ics"})
	if err == nil || len(got) != 1 || len(gone) != 0 {
		t.Errorf("Get() = %+v, %q, %v, want one object and an error", got, gone, err)
	}
}

func TestWrite(t *testing.T) {
	// One object at a time, as a server that follows the rules keeps it.
	var (
		path = "/user/jane%40example.com/events/1.ics"
		data = map[string]string{path: "old"}
		etag = `"v1"`
		code int    // answers this instead
		move string // where a new object really goes
		got  *http.Request
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		got = r
		at := r.URL.EscapedPath()
		_, there := data[at]
		match := r.Header.Get("If-Match")
		switch {
		case code != 0:
			w.WriteHeader(code)
		case match != "" && !there:
			w.WriteHeader(http.StatusNotFound)
		case match != "" && match != "*" && match != etag, r.Header.Get("If-None-Match") == "*" && there:
			w.WriteHeader(http.StatusPreconditionFailed)
		case r.Method == http.MethodDelete:
			delete(data, at)
			w.WriteHeader(http.StatusNoContent)
		case r.Method == http.MethodPut:
			if move != "" {
				w.Header().Set("Location", move)
			}
			data[at] = string(body)
			w.WriteHeader(http.StatusCreated)
		}
	}))
	t.Cleanup(srv.Close)
	c, err := New(Server{URL: srv.URL + "/user/", Username: "jane@example.com", Password: "app-password"})
	if err != nil {
		t.Fatal(err)
	}
	ctx, calendar := t.Context(), srv.URL+"/user/jane%40example.com/events/"

	// The address is spelled as the calendar's is.
	href, err := c.Create(ctx, calendar, "2.ics", []byte("new"))
	if want := "/user/jane%40example.com/events/2.ics"; err != nil || href != want || data[want] != "new" {
		t.Errorf("Create = %q, %v; want %q", href, err, want)
	}
	if user, pass, _ := got.BasicAuth(); user != "jane@example.com" || pass != "app-password" || got.Header.Get("Content-Type") != "text/calendar; charset=utf-8" {
		t.Errorf("sent as %q with %v", user, got.Header)
	}
	if _, err := c.Create(ctx, calendar, "2.ics", []byte("again")); !errors.Is(err, ErrChanged) || data[href] != "new" {
		t.Errorf("Create over another: %v, want ErrChanged", err)
	}
	move = "/user/jane%40example.com/events/three.ics"
	if href, err := c.Create(ctx, calendar, "3.ics", []byte("new")); err != nil || href != move {
		t.Errorf("Create = %q, %v; want %q", href, err, move)
	}
	move = "https://elsewhere.example/3.ics" // not an address to go to with the password
	if href, err := c.Create(ctx, calendar, "4.ics", []byte("new")); err != nil || href != "/user/jane%40example.com/events/4.ics" {
		t.Errorf("Create = %q, %v; want the address asked for", href, err)
	}

	if err := c.Update(ctx, calendar, Ref{Href: path, ETag: `"v0"`}, []byte("late")); !errors.Is(err, ErrChanged) || data[path] != "old" {
		t.Errorf("Update of another version: %v, want ErrChanged", err)
	}
	if err := c.Delete(ctx, calendar, Ref{Href: path, ETag: `"v0"`}); !errors.Is(err, ErrChanged) || data[path] != "old" {
		t.Errorf("Delete of another version: %v, want ErrChanged", err)
	}
	for i, tag := range []string{`"v1"`, `W/"v1"`, ""} {
		text := fmt.Sprint("version ", i)
		if err := c.Update(ctx, calendar, Ref{Href: path, ETag: tag}, []byte(text)); err != nil || data[path] != text {
			t.Errorf("Update of %q: %v", tag, err)
		}
	}
	if err := c.Delete(ctx, calendar, Ref{Href: path, ETag: etag}); err != nil || data[path] != "" {
		t.Errorf("Delete: %v", err)
	}
	if err := c.Update(ctx, calendar, Ref{Href: path, ETag: etag}, nil); !errors.Is(err, ErrGone) {
		t.Errorf("Update of what is gone: %v, want ErrGone", err)
	}
	if err := c.Delete(ctx, calendar, Ref{Href: path, ETag: etag}); err != nil {
		t.Errorf("Delete of what is gone: %v", err)
	}
	if err := c.Delete(ctx, calendar, Ref{Href: "https://elsewhere.example/1.ics"}); err == nil {
		t.Error("Delete went to another server")
	}

	code = http.StatusForbidden
	var status *StatusError
	if _, err := c.Create(ctx, calendar, "5.ics", nil); !errors.As(err, &status) || status.Code != code {
		t.Errorf("forbidden: %v", err)
	}
	code = http.StatusUnauthorized
	if err := c.Update(ctx, calendar, Ref{Href: path}, nil); !errors.Is(err, ErrRefused) {
		t.Errorf("wrong password: %v, want ErrRefused", err)
	}
}
