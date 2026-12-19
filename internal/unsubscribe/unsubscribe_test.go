package unsubscribe

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"testing"
)

// testClient returns a client for srv, which listens on the loopback
// address: allowed here, and only here.
func testClient(srv *httptest.Server) *Client {
	return newClient(func(ip netip.Addr) bool { return ip.IsLoopback() },
		srv.Client().Transport.(*http.Transport))
}

func TestOneClick(t *testing.T) {
	var got struct {
		method, ctype, body, cookie string
	}
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		got.method, got.ctype, got.body = r.Method, r.Header.Get("Content-Type"), string(b)
		got.cookie = r.Header.Get("Cookie")
		w.WriteHeader(http.StatusAccepted)
	}))
	defer srv.Close()

	if err := testClient(srv).OneClick(context.Background(), srv.URL+"/u?id=1"); err != nil {
		t.Fatal(err)
	}
	if got.method != http.MethodPost || got.ctype != "application/x-www-form-urlencoded" ||
		got.body != "List-Unsubscribe=One-Click" || got.cookie != "" {
		t.Errorf("request = %+v", got)
	}
}

func TestOneClickAnswers(t *testing.T) {
	tests := []struct {
		status int
		ok     bool
	}{
		{http.StatusOK, true},
		{http.StatusNoContent, true},
		{http.StatusFound, true}, // a redirect to a "you are out" page; not followed
		{http.StatusNotFound, false},
		{http.StatusInternalServerError, false},
	}
	for _, tt := range tests {
		followed := false
		srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/done" {
				followed = true
				return
			}
			if tt.status == http.StatusFound {
				w.Header().Set("Location", "/done")
			}
			w.WriteHeader(tt.status)
		}))
		err := testClient(srv).OneClick(context.Background(), srv.URL+"/u")
		srv.Close()
		if tt.ok && err != nil {
			t.Errorf("%d: %v", tt.status, err)
		}
		if !tt.ok && !errors.Is(err, ErrRefused) {
			t.Errorf("%d: %v, want ErrRefused", tt.status, err)
		}
		if followed {
			t.Errorf("%d: the redirect was followed", tt.status)
		}
	}
}

func TestOneClickRefusesLinks(t *testing.T) {
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("connected to %s", r.URL)
	}))
	defer srv.Close()

	// The real client: the test server is on the loopback address, which
	// it must not reach.
	c := newClient(public, srv.Client().Transport.(*http.Transport))
	for _, link := range []string{
		srv.URL + "/u",
		"http://shop.example/u",
		"mailto:u@shop.example",
		"https://user:pass@shop.example/u",
		"https://10.0.0.1/u",
		"https://[::1]/u",
		"https://localhost/u",
	} {
		if err := c.OneClick(context.Background(), link); !errors.Is(err, ErrBadLink) {
			t.Errorf("%s: %v, want ErrBadLink", link, err)
		}
	}
}

func TestPublic(t *testing.T) {
	tests := map[string]bool{
		"8.8.8.8":                true,
		"2a00:1450:4001::1":      true,
		"127.0.0.1":              false,
		"10.1.2.3":               false,
		"172.16.0.1":             false,
		"192.168.100.14":         false,
		"169.254.169.254":        false, // cloud metadata
		"100.100.100.100":        false, // Tailscale
		"0.0.0.0":                false,
		"224.0.0.1":              false,
		"::1":                    false,
		"fd7a:115c:a1e0::1":      false,
		"fe80::1":                false,
		"::ffff:192.168.1.1":     false,
		"64:ff9b::c0a8:101":      false,
		"255.255.255.255":        false,
		"2001:db8::1":            false,
		"::ffff:8.8.8.8":         true,
		"2001:4860:4860::8888":   true,
		"198.51.100.1":           true, // documentation, but harmless
		"203.0.113.7":            true,
		"185.199.108.153":        true,
		"2606:4700:4700::1111":   true,
		"1.1.1.1":                true,
		"100.63.255.255":         true,
		"100.128.0.0":            true,
		"172.32.0.1":             true,
		"192.169.0.1":            true,
		"11.0.0.1":               true,
		"fc00::1":                false,
		"ff02::1":                false,
		"198.18.0.1":             false,
		"240.0.0.1":              false,
		"192.0.0.8":              false,
		"::":                     false,
		"0.1.2.3":                false,
		"169.254.0.1":            false,
		"127.255.255.254":        false,
		"::ffff:127.0.0.1":       false,
		"::ffff:100.64.0.1":      false,
		"2001:0db8:85a3::8a2e:1": false,
	}
	for in, want := range tests {
		if got := public(netip.MustParseAddr(in)); got != want {
			t.Errorf("public(%s) = %v, want %v", in, got, want)
		}
	}
}

func TestParseMailto(t *testing.T) {
	tests := []struct {
		link string
		want Mail
	}{
		{"mailto:leave@list.example", Mail{To: "leave@list.example", Subject: "unsubscribe"}},
		{"mailto:leave@list.example?subject=Unsubscribe%20me&body=please", Mail{To: "leave@list.example", Subject: "Unsubscribe me", Body: "please"}},
		{"mailto:a@x.example,b@x.example", Mail{To: "a@x.example", Subject: "unsubscribe"}},
		{"mailto:?to=leave@list.example", Mail{To: "leave@list.example", Subject: "unsubscribe"}},
		{"mailto:leave@list.example?subject=a%0D%0ABcc:%20x@evil.example", Mail{To: "leave@list.example", Subject: "a Bcc: x@evil.example"}},
	}
	for _, tt := range tests {
		got, err := ParseMailto(tt.link)
		if err != nil || got != tt.want {
			t.Errorf("ParseMailto(%q) = %+v, %v; want %+v", tt.link, got, err, tt.want)
		}
	}
	for _, bad := range []string{"https://shop.example/u", "mailto:", "mailto:not an address"} {
		if _, err := ParseMailto(bad); !errors.Is(err, ErrBadLink) {
			t.Errorf("ParseMailto(%q): %v, want ErrBadLink", bad, err)
		}
	}
}
