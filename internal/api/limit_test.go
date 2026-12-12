package api

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestLoginLimitCounts(t *testing.T) {
	l := newLoginLimit()
	now := time.Date(2026, 11, 25, 10, 0, 0, 0, time.UTC)
	l.now = func() time.Time { return now }

	for range maxFailsPerIP {
		if w := l.wait("1.2.3.4", "jane"); w != 0 {
			t.Fatalf("wait before the limit = %v, want 0", w)
		}
		l.failed("1.2.3.4", "jane")
	}
	if w := l.wait("1.2.3.4", "jane"); w != loginWindow {
		t.Errorf("wait at the limit = %v, want the window", w)
	}
	// Another address may still try for the same name, until that limit.
	if w := l.wait("5.6.7.8", "jane"); w != 0 {
		t.Errorf("another address: wait %v, want 0", w)
	}

	now = now.Add(10 * time.Minute)
	if w := l.wait("1.2.3.4", "john"); w != 5*time.Minute {
		t.Errorf("wait after 10 minutes = %v, want 5m", w)
	}
	now = now.Add(5 * time.Minute)
	if w := l.wait("1.2.3.4", "jane"); w != 0 {
		t.Errorf("wait after the window = %v, want 0", w)
	}

	// Many addresses, one name.
	for i := range maxFailsPerUser {
		l.failed("10.0.0."+strconv.Itoa(i), "jane")
	}
	if w := l.wait("10.0.0.99", "jane"); w == 0 {
		t.Error("the name is not limited after failures from many addresses")
	}

	// A good login forgets the address and the name.
	l.succeeded("10.0.0.99", "jane")
	if w := l.wait("10.0.0.99", "jane"); w != 0 {
		t.Errorf("wait after a good login = %v, want 0", w)
	}
}

func TestLoginLimitSweeps(t *testing.T) {
	l := newLoginLimit()
	now := time.Now()
	l.now = func() time.Time { return now }
	for i := range sweepAbove + 1 {
		l.failed("1.2.3.4", "user"+strconv.Itoa(i))
	}
	now = now.Add(loginWindow)
	l.failed("1.2.3.4", "one more")
	if n := len(l.fails); n > 2 {
		t.Errorf("%d counters after the window, want the old ones gone", n)
	}
}

// login sends a login from an address through the same router.
func login(t *testing.T, h http.Handler, from, password string, header map[string]string) *httptest.ResponseRecorder {
	t.Helper()
	req := newAnonymousRequest(http.MethodPost, "/api/login", `{"username":"jane","password":"`+password+`"}`)
	req.RemoteAddr = from + ":40000"
	for k, v := range header {
		req.Header.Set(k, v)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func TestTooManyFailedLogins(t *testing.T) {
	h := testEnv{db: storeWithAna()}.router() // one router: the counts live in it

	for i := range maxFailsPerIP {
		if rec := login(t, h, "1.2.3.4", "wrong", nil); rec.Code != http.StatusUnauthorized {
			t.Fatalf("attempt %d: status %d, want 401", i+1, rec.Code)
		}
	}
	// Now even the right password waits.
	rec := login(t, h, "1.2.3.4", anaPassword, nil)
	if rec.Code != http.StatusTooManyRequests || rec.Header().Get("Retry-After") == "" {
		t.Fatalf("status %d, Retry-After %q; want 429 with a Retry-After", rec.Code, rec.Header().Get("Retry-After"))
	}
	if !strings.Contains(rec.Body.String(), "15 minutes") {
		t.Errorf("body %s, want it to say how long", rec.Body)
	}
	// Another address is not held up.
	if rec := login(t, h, "5.6.7.8", anaPassword, nil); rec.Code != http.StatusOK {
		t.Errorf("another address: status %d, want 200", rec.Code)
	}
}

func TestClientAddressBehindATrustedProxy(t *testing.T) {
	// Behind a proxy every request comes from the proxy; its
	// X-Forwarded-For names the client.
	h := testEnv{db: storeWithAna(), proxies: []string{"127.0.0.1"}}.router()
	for range maxFailsPerIP {
		login(t, h, "127.0.0.1", "wrong", map[string]string{"X-Forwarded-For": "1.2.3.4"})
	}
	if rec := login(t, h, "127.0.0.1", anaPassword, map[string]string{"X-Forwarded-For": "1.2.3.4"}); rec.Code != http.StatusTooManyRequests {
		t.Errorf("client 1.2.3.4: status %d, want 429", rec.Code)
	}
	if rec := login(t, h, "127.0.0.1", anaPassword, map[string]string{"X-Forwarded-For": "5.6.7.8"}); rec.Code != http.StatusOK {
		t.Errorf("client 5.6.7.8 through the same proxy: status %d, want 200", rec.Code)
	}

	// Without trusting it, a client cannot choose its address with the
	// header and so escape the limit.
	h = testEnv{db: storeWithAna()}.router()
	for i := range maxFailsPerIP {
		login(t, h, "1.2.3.4", "wrong", map[string]string{"X-Forwarded-For": "9.9.9." + strconv.Itoa(i)})
	}
	if rec := login(t, h, "1.2.3.4", anaPassword, map[string]string{"X-Forwarded-For": "9.9.9.9"}); rec.Code != http.StatusTooManyRequests {
		t.Errorf("made-up X-Forwarded-For: status %d, want 429", rec.Code)
	}
}

func TestSecureCookieBehindHTTPS(t *testing.T) {
	public, _ := url.Parse("https://mail.example.com")
	h := testEnv{db: storeWithAna(), public: []*url.URL{public}}.router()

	for host, secure := range map[string]bool{"mail.example.com": true, "localhost:8081": false} {
		req := newAnonymousRequest(http.MethodPost, "/api/login", `{"username":"jane","password":"`+anaPassword+`"}`)
		req.Host = host
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		cookie := sessionCookieOf(rec)
		if rec.Code != http.StatusOK || cookie == nil || cookie.Secure != secure {
			t.Errorf("%s: status %d, cookie %+v; want Secure %t", host, rec.Code, cookie, secure)
		}
	}
}
