package api

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/vedranw/homemail/internal/auth"

	"github.com/vedranw/homemail/internal/version"
)

const testSetupCode = "7KQ2-M9XA-4TRD"

// setupBody is a POST /api/setup body.
func setupBody(code, username, password string) string {
	return fmt.Sprintf(`{"code":%q,"username":%q,"password":%q}`, code, username, password)
}

// TestSetup goes through a fresh install: no user, the code from the log,
// a typo or two on the way, and then never again.
func TestSetup(t *testing.T) {
	db := &fakeStore{}
	// One router for all requests: the code lives in it, like in the server.
	r := testEnv{db: db, setup: testSetupCode}.router()
	do := func(method, path, body string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, newAnonymousRequest(method, path, body))
		return rec
	}

	if rec := do(http.MethodGet, "/api/setup", ""); rec.Code != http.StatusOK || rec.Body.String() != `{"needed":true}` {
		t.Fatalf("GET /api/setup before: %d %s", rec.Code, rec.Body)
	}

	steps := []struct {
		name, body string
		want       int
	}{
		{"wrong code", setupBody("7KQ2-M9XA-0000", "jane", anaPassword), http.StatusUnauthorized},
		{"no code", setupBody("", "jane", anaPassword), http.StatusUnauthorized},
		// With the right code the answer says what else is wrong, and the
		// code still works afterwards.
		{"bad username", setupBody(testSetupCode, "jane ivic", anaPassword), http.StatusBadRequest},
		{"short password", setupBody(testSetupCode, "jane", "short"), http.StatusBadRequest},
	}
	for _, s := range steps {
		if rec := do(http.MethodPost, "/api/setup", s.body); rec.Code != s.want {
			t.Errorf("%s: status = %d, want %d; body %s", s.name, rec.Code, s.want, rec.Body)
		}
	}
	if len(db.users) != 0 {
		t.Fatalf("users after refused setups: %v", db.users)
	}

	// Typed as one reads it off the log, in lower case with spaces.
	rec := do(http.MethodPost, "/api/setup", setupBody("7kq2 m9xa 4trd", " Jane ", anaPassword))
	if rec.Code != http.StatusOK || rec.Body.String() != `{"username":"jane","version":"`+version.String()+`","admin":true,"must_change_password":false}` {
		t.Fatalf("setup: %d %s", rec.Code, rec.Body)
	}
	u, ok := db.users["jane"]
	if !ok {
		t.Fatal("no user jane")
	}
	if ok, err := auth.CheckPassword(anaPassword, u.PasswordHash); err != nil || !ok {
		t.Errorf("stored hash does not check: %t, %v", ok, err)
	}
	// Logged in at once, like after a login.
	c := sessionCookieOf(rec)
	if c == nil {
		t.Fatal("no session cookie")
	}
	if _, ok := db.sessions[string(auth.HashToken(c.Value))]; !ok {
		t.Error("no session stored for the cookie")
	}

	// Over: the code works no more, not even for a second user.
	if rec := do(http.MethodGet, "/api/setup", ""); rec.Body.String() != `{"needed":false}` {
		t.Errorf("GET /api/setup after: %d %s", rec.Code, rec.Body)
	}
	db.users = nil // even with the users gone, the code stays used
	if rec := do(http.MethodPost, "/api/setup", setupBody(testSetupCode, "john", anaPassword)); rec.Code != http.StatusConflict {
		t.Errorf("second setup: status = %d, want 409; body %s", rec.Code, rec.Body)
	}
}

// A server that started with a user has no code: setup is not offered.
func TestSetupWithoutCode(t *testing.T) {
	env := testEnv{db: storeWithAna()}
	if rec := env.do(t, newAnonymousRequest(http.MethodGet, "/api/setup", "")); rec.Body.String() != `{"needed":false}` {
		t.Errorf("GET /api/setup: %d %s", rec.Code, rec.Body)
	}
	rec := env.do(t, newAnonymousRequest(http.MethodPost, "/api/setup", setupBody("", "john", anaPassword)))
	if rec.Code != http.StatusConflict {
		t.Errorf("POST /api/setup: status = %d, want 409", rec.Code)
	}
}

// The first user was made with "homemail passwd" while the server ran
// with its code: setup is over, the code no longer works.
func TestSetupUserMadeMeanwhile(t *testing.T) {
	for _, first := range []string{"GET", "POST"} {
		t.Run(first, func(t *testing.T) {
			r := testEnv{db: storeWithAna(), setup: testSetupCode}.router()
			do := func(method, body string) *httptest.ResponseRecorder {
				rec := httptest.NewRecorder()
				r.ServeHTTP(rec, newAnonymousRequest(method, "/api/setup", body))
				return rec
			}
			if first == "GET" {
				if rec := do(http.MethodGet, ""); rec.Body.String() != `{"needed":false}` {
					t.Errorf("GET /api/setup: %d %s", rec.Code, rec.Body)
				}
			}
			if rec := do(http.MethodPost, setupBody(testSetupCode, "john", anaPassword)); rec.Code != http.StatusConflict {
				t.Errorf("POST /api/setup: status = %d, want 409; body %s", rec.Code, rec.Body)
			}
			if rec := do(http.MethodGet, ""); rec.Body.String() != `{"needed":false}` {
				t.Errorf("GET /api/setup at the end: %d %s", rec.Code, rec.Body)
			}
		})
	}
}

// Wrong codes are counted like failed logins: per address, and from all
// addresses together.
func TestSetupWrongCodesLimited(t *testing.T) {
	r := testEnv{db: &fakeStore{}, setup: testSetupCode}.router()
	try := func(ip, code string) int {
		req := newAnonymousRequest(http.MethodPost, "/api/setup", setupBody(code, "jane", anaPassword))
		req.RemoteAddr = ip + ":40000"
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, req)
		return rec.Code
	}

	for i := range maxFailsPerIP {
		if got := try("192.0.2.1", "WRONG"); got != http.StatusUnauthorized {
			t.Fatalf("wrong code %d: status = %d, want 401", i+1, got)
		}
	}
	// That address has to wait, even with the right code.
	if got := try("192.0.2.1", testSetupCode); got != http.StatusTooManyRequests {
		t.Errorf("right code after %d wrong ones: status = %d, want 429", maxFailsPerIP, got)
	}

	// Others go on, until all of them together reach the limit.
	for i := maxFailsPerIP; i < maxFailsPerUser; i++ {
		if got := try(fmt.Sprintf("198.51.100.%d", i), "WRONG"); got != http.StatusUnauthorized {
			t.Fatalf("wrong code %d: status = %d, want 401", i+1, got)
		}
	}
	if got := try("203.0.113.9", testSetupCode); got != http.StatusTooManyRequests {
		t.Errorf("right code from a new address after %d wrong ones: status = %d, want 429", maxFailsPerUser, got)
	}
}

// Failed logins under a name that looks like the setup's key do not count
// against the setup code.
func TestSetupNotBlockedByLogins(t *testing.T) {
	db := &fakeStore{}
	r := testEnv{db: db, setup: testSetupCode}.router()
	for i := range maxFailsPerUser + 1 {
		req := newAnonymousRequest(http.MethodPost, "/api/login", `{"username":"setup","password":"x"}`)
		req.RemoteAddr = fmt.Sprintf("198.51.100.%d:40000", i)
		r.ServeHTTP(httptest.NewRecorder(), req)
	}
	req := newAnonymousRequest(http.MethodPost, "/api/setup", setupBody(testSetupCode, "jane", anaPassword))
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Errorf("setup after failed logins as %q: status = %d, want 200; body %s", "setup", rec.Code, rec.Body)
	}
	if _, ok := db.users["jane"]; !ok {
		t.Error("no user jane")
	}
}

// Errors a person sees carry a code and its params, for the interface to
// say them in the reader's language; the English stays for scripts.
func TestErrorCodes(t *testing.T) {
	tests := []struct {
		name string
		env  testEnv
		req  func() *http.Request
		want string
	}{
		{
			"wrong login",
			testEnv{db: storeWithAna()},
			func() *http.Request {
				return newAnonymousRequest(http.MethodPost, "/api/login", `{"username":"jane","password":"wrong one, sorry"}`)
			},
			`{"error":"wrong username or password","code":"wrong_login"}`,
		},
		{
			"short password at setup",
			testEnv{db: &fakeStore{}, setup: testSetupCode},
			func() *http.Request {
				return newAnonymousRequest(http.MethodPost, "/api/setup", setupBody(testSetupCode, "jane", "short"))
			},
			`{"error":"the password is too short: use at least 10 characters","code":"password_too_short","params":{"n":10}}`,
		},
		{
			"bad username at setup",
			testEnv{db: &fakeStore{}, setup: testSetupCode},
			func() *http.Request {
				return newAnonymousRequest(http.MethodPost, "/api/setup", setupBody(testSetupCode, "jane ivic", anaPassword))
			},
			`{"error":"\"jane ivic\" is not a valid username: use letters, digits and . _ @ + -","code":"bad_username"}`,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := tt.env.do(t, tt.req()).Body.String(); got != tt.want {
				t.Errorf("body = %s\nwant   %s", got, tt.want)
			}
		})
	}
}
