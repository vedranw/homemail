package api

import (
	"net/http"
	"net/url"
	"strings"
	"testing"
)

func TestAllowedHost(t *testing.T) {
	tests := map[string]bool{
		"localhost:8081":              true,
		"LOCALHOST:8081":              true,
		"localhost.:8081":             true,
		"localhost":                   true,
		"127.0.0.1:8081":              true,
		"192.168.1.20:8081":           true, // the phone on the home network
		"[::1]:8081":                  true,
		"[::1]":                       true,
		"evil.example:8081":           false, // DNS rebinding
		"evil.example":                false,
		"localhost.evil.example:8081": false,
		"127.0.0.1.nip.io:8081":       false, // a name that resolves to 127.0.0.1 is still a name
		"":                            false,
	}
	hs := newHosts(nil)
	for host, want := range tests {
		if got := hs.allowed(host); got != want {
			t.Errorf("allowed(%q) = %t, want %t", host, got, want)
		}
	}
}

func TestPublicURLNames(t *testing.T) {
	mail, _ := url.Parse("https://mail.example.com")
	tail, _ := url.Parse("http://laptop.tail1234.ts.net:8081")
	hs := newHosts([]*url.URL{mail, tail})

	for host, want := range map[string]bool{
		"mail.example.com":            true,
		"MAIL.example.com.:443":       true,
		"laptop.tail1234.ts.net:8081": true,
		"other.example.com":           false,
		"example.com":                 false,
		"localhost:8081":              true,
	} {
		if got := hs.allowed(host); got != want {
			t.Errorf("allowed(%q) = %t, want %t", host, got, want)
		}
	}
	if !hs.secure("mail.example.com") || hs.secure("laptop.tail1234.ts.net:8081") || hs.secure("localhost:8081") {
		t.Error("secure: want only the https name")
	}
}

func TestForeignHostIsRefusedEverywhere(t *testing.T) {
	// Reading routes too: DNS rebinding is about reading our answers.
	for _, path := range []string{"/api/health", "/api/mailboxes", "/api/messages/5", "/api/nope"} {
		req := newRequest(http.MethodGet, path, "")
		req.Host = "evil.example:8081"

		rec := do(t, &fakeStore{message: testMessage()}, nil, req)

		if rec.Code != http.StatusForbidden {
			t.Errorf("%s with a foreign Host: status = %d, want %d", path, rec.Code, http.StatusForbidden)
		}
		if strings.Contains(rec.Body.String(), "Plan") {
			t.Errorf("%s with a foreign Host leaked the message: %s", path, rec.Body)
		}
	}
}

func TestCrossOriginChangesAreRefused(t *testing.T) {
	tests := []struct {
		name    string
		headers map[string]string
		want    int
	}{
		{"browser, other site", map[string]string{"Sec-Fetch-Site": "cross-site"}, http.StatusForbidden},
		{"browser, sibling site", map[string]string{"Sec-Fetch-Site": "same-site"}, http.StatusForbidden},
		{"older browser, other origin", map[string]string{"Origin": "https://evil.example"}, http.StatusForbidden},
		{"browser, our own page", map[string]string{"Sec-Fetch-Site": "same-origin"}, http.StatusOK},
		{"older browser, our own origin", map[string]string{"Origin": "http://localhost:8081"}, http.StatusOK},
		{"curl or another tool", nil, http.StatusOK},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			act := &fakeActions{}
			req := newRequest(http.MethodPatch, "/api/messages/5", `{"seen":true}`)
			for k, v := range tt.headers {
				req.Header.Set(k, v)
			}

			rec := do(t, &fakeStore{message: testMessage()}, act, req)

			if rec.Code != tt.want {
				t.Fatalf("status = %d, want %d; body %s", rec.Code, tt.want, rec.Body)
			}
			if tt.want == http.StatusForbidden && len(act.calls) > 0 {
				t.Errorf("refused request still changed mail: %v", act.calls)
			}
		})
	}
}

func TestCrossOriginReadsAreAllowed(t *testing.T) {
	// GET changes nothing, and the browser does not let the other site read
	// the answer anyway, so CSRF protection leaves it alone.
	req := newRequest(http.MethodGet, "/api/health", "")
	req.Header.Set("Sec-Fetch-Site", "cross-site")

	if rec := do(t, &fakeStore{}, nil, req); rec.Code != http.StatusOK {
		t.Errorf("status = %d, want %d", rec.Code, http.StatusOK)
	}
}

func TestBindJSON(t *testing.T) {
	tests := []struct {
		name        string
		contentType string
		body        string
		wantStatus  int
		wantError   string
	}{
		{"a form, as any page can send", "application/x-www-form-urlencoded", "seen=true", 415, "the body must be JSON"},
		{"plain text", "text/plain", `{"seen":true}`, 415, "the body must be JSON"},
		{"no content type", "", `{"seen":true}`, 415, "the body must be JSON"},
		{"broken JSON", "application/json", `{"seen":`, 400, "invalid JSON"},
		{"typo in a field", "application/json", `{"sen":true}`, 400, `invalid JSON: json: unknown field "sen"`},
		{"wrong type", "application/json", `{"seen":"yes"}`, 400, "invalid JSON"},
		{"two objects", "application/json", `{"seen":true}{"seen":false}`, 400, "invalid JSON: unexpected data after the JSON object"},
		{"too large", "application/json", `{"seen":true,"x":"` + strings.Repeat("a", maxJSONBody) + `"}`, 413, "the body is too large"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			act := &fakeActions{}
			req := newRequest(http.MethodPatch, "/api/messages/5", tt.body)
			req.Header.Set("Content-Type", tt.contentType)

			rec := do(t, &fakeStore{message: testMessage()}, act, req)

			if rec.Code != tt.wantStatus {
				t.Errorf("status = %d, want %d", rec.Code, tt.wantStatus)
			}
			if got := decodeJSON[errorResponse](t, rec.Body.String()).Error; !strings.HasPrefix(got, tt.wantError) {
				t.Errorf("error = %q, want it to start with %q", got, tt.wantError)
			}
			if len(act.calls) > 0 {
				t.Errorf("a bad body still changed mail: %v", act.calls)
			}
		})
	}
}
