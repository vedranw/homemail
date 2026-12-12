package api

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/vedranw/homemail/internal/auth"
	"github.com/vedranw/homemail/internal/store"

	"github.com/vedranw/homemail/internal/version"
)

const anaPassword = "right password 1"

// anaHash is computed once: a hash takes a tenth of a second on purpose.
var anaHash = sync.OnceValue(func() string {
	h, err := auth.HashPassword(anaPassword)
	if err != nil {
		panic(err)
	}
	return h
})

func storeWithAna() *fakeStore {
	return &fakeStore{users: map[string]store.User{
		"jane": {ID: 2, Username: "jane", PasswordHash: anaHash()},
	}}
}

// sessionCookieOf returns the session cookie the answer sets, or nil.
func sessionCookieOf(rec *httptest.ResponseRecorder) *http.Cookie {
	for _, c := range rec.Result().Cookies() {
		if c.Name == sessionCookie {
			return c
		}
	}
	return nil
}

func TestLogin(t *testing.T) {
	db := storeWithAna()

	rec := testEnv{db: db}.do(t, newAnonymousRequest(http.MethodPost, "/api/login",
		`{"username":" Jane ","password":"`+anaPassword+`"}`))

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d; body %s", rec.Code, rec.Body)
	}
	if got := rec.Body.String(); got != `{"username":"jane","version":"`+version.String()+`","admin":false,"must_change_password":false}` {
		t.Errorf("body = %s", got)
	}

	c := sessionCookieOf(rec)
	if c == nil || len(c.Value) < 40 {
		t.Fatalf("session cookie = %+v, want a long random token", c)
	}
	if !c.HttpOnly || c.SameSite != http.SameSiteLaxMode || c.Path != "/" {
		t.Errorf("cookie flags: HttpOnly=%t SameSite=%v Path=%q; want HttpOnly, Lax, /", c.HttpOnly, c.SameSite, c.Path)
	}
	if month := int(auth.SessionLifetime.Seconds()); c.MaxAge < month-60 || c.MaxAge > month {
		t.Errorf("cookie Max-Age = %d s, want about %d", c.MaxAge, month)
	}

	// The database has the token's hash, not the token.
	if _, ok := db.sessions[string(auth.HashToken(c.Value))]; !ok {
		t.Error("no session stored under the hash of the cookie's token")
	}
	if _, ok := db.sessions[c.Value]; ok {
		t.Error("the token itself was stored")
	}

	// With the cookie, the browser is logged in.
	me := newAnonymousRequest(http.MethodGet, "/api/me", "")
	me.AddCookie(&http.Cookie{Name: sessionCookie, Value: c.Value})
	rec = testEnv{db: db}.do(t, me)
	if rec.Code != http.StatusOK || rec.Body.String() != `{"username":"jane","version":"`+version.String()+`","admin":false,"must_change_password":false}` {
		t.Errorf("GET /api/me after login: %d %s", rec.Code, rec.Body)
	}
}

func TestLoginFailures(t *testing.T) {
	tests := []struct {
		name       string
		body       string
		wantStatus int
		wantError  string
	}{
		{"wrong password", `{"username":"jane","password":"wrong password 1"}`, 401, "wrong username or password"},
		// The same answer: it must not tell which names exist.
		{"unknown user", `{"username":"john","password":"` + anaPassword + `"}`, 401, "wrong username or password"},
		{"empty", `{}`, 401, "wrong username or password"},
		{"not JSON", `username=jane`, 400, "invalid JSON"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			db := storeWithAna()

			rec := testEnv{db: db}.do(t, newAnonymousRequest(http.MethodPost, "/api/login", tt.body))

			if rec.Code != tt.wantStatus {
				t.Errorf("status = %d, want %d", rec.Code, tt.wantStatus)
			}
			if got := decodeJSON[errorResponse](t, rec.Body.String()).Error; len(got) < len(tt.wantError) || got[:len(tt.wantError)] != tt.wantError {
				t.Errorf("error = %q, want %q", got, tt.wantError)
			}
			if len(db.sessions) != 0 || sessionCookieOf(rec) != nil {
				t.Error("a failed login started a session")
			}
		})
	}
}

func TestEverythingButLoginNeedsASession(t *testing.T) {
	routes := []struct{ method, path, body string }{
		{http.MethodGet, "/api/me", ""},
		{http.MethodGet, "/api/mailboxes", ""},
		{http.MethodGet, "/api/messages/5", ""},
		{http.MethodGet, "/api/messages/5/html", ""},
		{http.MethodGet, "/api/messages/5/attachments/0", ""},
		{http.MethodPatch, "/api/messages/5", `{"seen":true}`},
		{http.MethodDelete, "/api/messages/5", ""},
		{http.MethodPost, "/api/send", `{"to":"a@example.com","subject":"x"}`},
		{http.MethodPost, "/api/sync", ""},
		{http.MethodGet, "/api/server/mailboxes", ""},
	}
	for _, r := range routes {
		t.Run(r.method+" "+r.path, func(t *testing.T) {
			act := &fakeActions{}
			m := &fakeMailer{}
			db := &fakeStore{message: testMessage()}

			rec := testEnv{db: db, act: act, mailer: m}.do(t, newAnonymousRequest(r.method, r.path, r.body))

			if rec.Code != http.StatusUnauthorized {
				t.Errorf("without a session: status = %d, want 401", rec.Code)
			}
			if got := decodeJSON[errorResponse](t, rec.Body.String()).Error; got != "not logged in" {
				t.Errorf("error = %q", got)
			}
			if len(act.calls) > 0 || m.calls > 0 {
				t.Error("the route ran without a session")
			}
		})
	}
}

func TestUnknownSessionIsRefusedAndForgotten(t *testing.T) {
	req := newAnonymousRequest(http.MethodGet, "/api/mailboxes", "")
	req.AddCookie(&http.Cookie{Name: sessionCookie, Value: "made-up-or-expired"})

	rec := testEnv{}.do(t, req)

	if rec.Code != http.StatusUnauthorized {
		t.Errorf("status = %d, want 401", rec.Code)
	}
	// The browser is told to delete the useless cookie.
	if c := sessionCookieOf(rec); c == nil || c.MaxAge >= 0 {
		t.Errorf("cookie = %+v, want one that deletes it", c)
	}
}

func TestOpenWithoutLogin(t *testing.T) {
	for _, path := range []string{"/api/health", "/api/setup", "/", "/app.js"} {
		rec := testEnv{web: testWeb}.do(t, newAnonymousRequest(http.MethodGet, path, ""))
		if rec.Code != http.StatusOK {
			t.Errorf("%s without a session: status = %d, want 200 (the page must load to show the login)", path, rec.Code)
		}
	}
}

func TestLogout(t *testing.T) {
	db := &fakeStore{}

	rec := testEnv{db: db}.do(t, newRequest(http.MethodPost, "/api/logout", ""))

	if rec.Code != http.StatusNoContent {
		t.Errorf("status = %d, want 204", rec.Code)
	}
	if len(db.deletedHashes) != 1 || string(db.deletedHashes[0]) != string(auth.HashToken(testToken)) {
		t.Errorf("deleted sessions = %d, want this browser's", len(db.deletedHashes))
	}
	if c := sessionCookieOf(rec); c == nil || c.MaxAge >= 0 {
		t.Errorf("cookie = %+v, want one that deletes it", c)
	}

	// Logging out when not logged in is fine too.
	if rec := (testEnv{}).do(t, newAnonymousRequest(http.MethodPost, "/api/logout", "")); rec.Code != http.StatusNoContent {
		t.Errorf("logout without a session: status = %d, want 204", rec.Code)
	}
}

func TestSessionIsExtendedWhenUsed(t *testing.T) {
	token := "an-older-session"
	db := &fakeStore{sessions: map[string]store.Session{
		string(auth.HashToken(token)): {UserID: 2, Username: "jane", ExpiresAt: time.Now().Add(10 * 24 * time.Hour)},
	}}
	req := newAnonymousRequest(http.MethodGet, "/api/me", "")
	req.AddCookie(&http.Cookie{Name: sessionCookie, Value: token})

	rec := testEnv{db: db}.do(t, req)

	if rec.Code != http.StatusOK || db.extended != 1 {
		t.Fatalf("status = %d, extended = %d; want 200 and one extension", rec.Code, db.extended)
	}
	if c := sessionCookieOf(rec); c == nil || c.MaxAge < int((29*24*time.Hour).Seconds()) {
		t.Errorf("cookie = %+v, want it renewed for another month", c)
	}

	// A session extended less than a day ago is left alone: no write per request.
	fresh := &fakeStore{}
	testEnv{db: fresh}.do(t, newRequest(http.MethodGet, "/api/me", ""))
	if fresh.extended != 0 {
		t.Errorf("a fresh session was extended %d times", fresh.extended)
	}
}

func TestLoginFromAnotherSiteIsRefused(t *testing.T) {
	// A foreign page must not log the browser in to an account of its
	// choosing either (login CSRF).
	req := newAnonymousRequest(http.MethodPost, "/api/login", `{"username":"jane","password":"`+anaPassword+`"}`)
	req.Header.Set("Sec-Fetch-Site", "cross-site")

	rec := testEnv{db: storeWithAna()}.do(t, req)

	if rec.Code != http.StatusForbidden || sessionCookieOf(rec) != nil {
		t.Errorf("status = %d, want 403 and no session", rec.Code)
	}
}

func TestSessionLookupFailure(t *testing.T) {
	db := &fakeStore{sessionErr: errors.New("connection refused")}

	rec := testEnv{db: db}.do(t, newRequest(http.MethodGet, "/api/mailboxes", ""))

	if rec.Code != http.StatusInternalServerError {
		t.Errorf("status = %d, want 500", rec.Code)
	}
}

func TestLogoutEverywhere(t *testing.T) {
	db := &fakeStore{}
	h := testEnv{db: db}.router()

	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, newRequest(http.MethodPost, "/api/logout/everywhere", ""))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"sessions":1`) {
		t.Fatalf("status %d, body %s", rec.Code, rec.Body)
	}
	if c := sessionCookieOf(rec); c == nil || c.MaxAge >= 0 {
		t.Errorf("cookie %+v, want it deleted", c)
	}
	// The same session no longer works.
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, newRequest(http.MethodGet, "/api/me", ""))
	if rec.Code != http.StatusUnauthorized {
		t.Errorf("after: status %d, want 401", rec.Code)
	}
}
