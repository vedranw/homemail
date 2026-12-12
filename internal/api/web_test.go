package api

import (
	"net/http"
	"strings"
	"testing"
	"testing/fstest"
)

// testWeb is a stand-in for the interface's files, kept in memory.
var testWeb = fstest.MapFS{
	"index.html": {Data: []byte("<!doctype html><title>Mail</title>")},
	"app.js":     {Data: []byte("console.log('hi')")},
	"app.css":    {Data: []byte("body{}")},

	"manifest.webmanifest": {Data: []byte(`{"name":"Mail"}`)},
}

func TestInterfaceFiles(t *testing.T) {
	tests := []struct {
		path     string
		wantType string
		wantBody string
	}{
		{"/", "text/html; charset=utf-8", "<title>Mail</title>"},
		{"/app.js", "text/javascript; charset=utf-8", "console.log"},
		{"/app.css", "text/css; charset=utf-8", "body{}"},
		{"/manifest.webmanifest", "application/manifest+json", `"name":"Mail"`},
	}
	for _, tt := range tests {
		t.Run(tt.path, func(t *testing.T) {
			rec := testEnv{web: testWeb}.do(t, newRequest(http.MethodGet, tt.path, ""))

			if rec.Code != http.StatusOK {
				t.Fatalf("status = %d; body %s", rec.Code, rec.Body)
			}
			if got := rec.Header().Get("Content-Type"); got != tt.wantType {
				t.Errorf("Content-Type = %q, want %q", got, tt.wantType)
			}
			if !strings.Contains(rec.Body.String(), tt.wantBody) {
				t.Errorf("body = %q, want it to contain %q", rec.Body, tt.wantBody)
			}
			csp := rec.Header().Get("Content-Security-Policy")
			for _, want := range []string{"script-src 'self'", "frame-ancestors 'none'", "frame-src 'self'"} {
				if !strings.Contains(csp, want) {
					t.Errorf("Content-Security-Policy = %q, want %q in it", csp, want)
				}
			}
			if strings.Contains(csp, "unsafe-inline") {
				t.Errorf("Content-Security-Policy = %q allows inline code", csp)
			}
			if got := rec.Header().Get("X-Content-Type-Options"); got != "nosniff" {
				t.Errorf("X-Content-Type-Options = %q, want nosniff", got)
			}
			if got := rec.Header().Get("Referrer-Policy"); got != "no-referrer" {
				t.Errorf("Referrer-Policy = %q, want no-referrer", got)
			}
		})
	}
}

func TestInterfaceDoesNotHideTheAPI(t *testing.T) {
	// An unknown API route is still the API's JSON 404, not a page.
	rec := testEnv{web: testWeb}.do(t, newRequest(http.MethodGet, "/api/nope", ""))

	if rec.Code != http.StatusNotFound || rec.Body.String() != `{"error":"not found"}` {
		t.Errorf("status = %d, body = %s, want the API's 404", rec.Code, rec.Body)
	}
	// And the API's routes still work next to the files.
	if rec := (testEnv{web: testWeb}).do(t, newRequest(http.MethodGet, "/api/health", "")); rec.Code != http.StatusOK {
		t.Errorf("/api/health status = %d, want 200", rec.Code)
	}
}

func TestInterfaceErrors(t *testing.T) {
	tests := []struct {
		name   string
		method string
		path   string
		host   string
		want   int
	}{
		{"missing file", http.MethodGet, "/nope.js", "", http.StatusNotFound},
		{"not a GET", http.MethodPost, "/", "", http.StatusNotFound},
		{"foreign host (DNS rebinding)", http.MethodGet, "/", "evil.example:8081", http.StatusForbidden},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			req := newRequest(tt.method, tt.path, "")
			if tt.host != "" {
				req.Host = tt.host
			}
			if rec := (testEnv{web: testWeb}).do(t, req); rec.Code != tt.want {
				t.Errorf("status = %d, want %d", rec.Code, tt.want)
			}
		})
	}
}

func TestNoInterface(t *testing.T) {
	// Built without files, / is a plain 404.
	if rec := (testEnv{}).do(t, newRequest(http.MethodGet, "/", "")); rec.Code != http.StatusNotFound {
		t.Errorf("status = %d, want 404", rec.Code)
	}
}
