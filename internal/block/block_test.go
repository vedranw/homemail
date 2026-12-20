package block

import (
	"errors"
	"strings"
	"testing"
)

func TestParse(t *testing.T) {
	for _, tc := range []struct {
		in, want string
		err      error
	}{
		{" Spam@Example.COM ", "spam@example.com", nil},
		{"someone@gmail.com", "someone@gmail.com", nil}, // one address is fine anywhere
		{"example.com", "example.com", nil},
		{"@Example.com", "example.com", nil},
		{"news.example.co.uk", "news.example.co.uk", nil},
		{"pošta.hr", "pošta.hr", nil},
		{"gmail.com", "", ErrShared},
		{"mail.gmail.com", "", ErrShared},
		{"yahoo.co.uk", "", ErrShared},
		{"outlook.com", "", ErrShared},
		{"co.uk", "", ErrShared},
		{"", "", ErrInvalid},
		{"@", "", ErrInvalid},
		{"com", "", ErrInvalid},
		{"example..com", "", ErrInvalid},
		{"exa mple.com", "", ErrInvalid},
		{"%.com", "", ErrInvalid},
		{"John <john@example.com>", "", ErrInvalid},
		{"a@b@example.com", "", ErrInvalid},
		{strings.Repeat("a", 250) + "@example.com", "", ErrInvalid},
	} {
		got, err := Parse(tc.in)
		if got != tc.want || !errors.Is(err, tc.err) {
			t.Errorf("Parse(%q) = %q, %v; want %q, %v", tc.in, got, err, tc.want, tc.err)
		}
	}
}

func TestMatches(t *testing.T) {
	for _, tc := range []struct {
		sender, addr string
		want         bool
	}{
		{"spam@example.com", "Spam@Example.com", true},
		{"spam@example.com", "other@example.com", false},
		{"spam@example.com", "more.spam@example.com", false},
		{"example.com", "any@example.com", true},
		{"example.com", "any@news.example.com", true},
		{"example.com", "any@notexample.com", false},
		{"example.com", "any@example.com.evil.org", false},
		{"example.com", "", false},
	} {
		if got := Matches(tc.sender, tc.addr); got != tc.want {
			t.Errorf("Matches(%q, %q) = %v, want %v", tc.sender, tc.addr, got, tc.want)
		}
	}
}

func TestDomainOf(t *testing.T) {
	for addr, want := range map[string]string{
		"News@Mail.Example.com": "example.com",
		"shop@example.co.uk":    "example.co.uk",
		"jane@gmail.com":        "",
		"jane@mail.yahoo.co.uk": "",
		"root@localhost":        "",
		"root@[192.0.2.1]":      "",
		"nobody":                "",
		"":                      "",
	} {
		if got := DomainOf(addr); got != want {
			t.Errorf("DomainOf(%q) = %q, want %q", addr, got, want)
		}
	}
}
