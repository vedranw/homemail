package stats

import (
	"testing"
	"time"

	"github.com/vedranw/homemail/internal/imap"
)

func TestRead(t *testing.T) {
	now := time.Now()
	tests := []struct {
		name, header, role string
		flags              []string
		wantKind, wantDom  string
	}{
		{"person", "From: Jane <Jane@Mail.Example.org>\r\n\r\n", "inbox", nil, Person, "example.org"},
		{"newsletter", "From: news@em.shop.co.uk\r\nList-Unsubscribe: <mailto:u@shop.co.uk>\r\n\r\n", "all", nil, Newsletter, "shop.co.uk"},
		{"no-reply", "From: no-reply@bank.example\r\n\r\n", "inbox", nil, Automated, "bank.example"},
		{"auto-submitted", "From: john@example.org\r\nAuto-Submitted: auto-replied\r\n\r\n", "inbox", nil, Automated, "example.org"},
		{"spam", "From: news@spam.example\r\nList-Id: <x.spam.example>\r\n\r\n", "junk", nil, Spam, "spam.example"},
		{"sent by role", "From: someone@example.org\r\n\r\n", "sent", nil, Sent, "example.org"},
		{"sent by address", "From: Me <ME@example.com>\r\n\r\n", "all", nil, Sent, "example.com"},
		{"draft", "From: me@example.com\r\n\r\n", "all", []string{`\Draft`}, Draft, "example.com"},
		{"broken", "garbage", "inbox", nil, Person, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			m := read(imap.MessageHeader{UID: 1, InternalDate: now, Flags: tt.flags, Header: []byte(tt.header)}, tt.role, "me@example.com")
			if m.Kind != tt.wantKind || m.FromDomain != tt.wantDom {
				t.Errorf("kind %q, domain %q; want %q, %q", m.Kind, m.FromDomain, tt.wantKind, tt.wantDom)
			}
		})
	}
}

func TestUnsubscribeLink(t *testing.T) {
	tests := map[string]string{
		"<mailto:u@shop.example>, <https://shop.example/u?id=1>": "https://shop.example/u?id=1",
		"<http://a.example/u>, <https://b.example/u>":            "https://b.example/u",
		"<mailto:u@shop.example>":                                "mailto:u@shop.example",
		"<javascript:alert(1)>":                                  "",
		"https://no-brackets.example/u":                          "",
		"":                                                       "",
	}
	for in, want := range tests {
		if got := unsubscribeLink(in); got != want {
			t.Errorf("unsubscribeLink(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestOneClick(t *testing.T) {
	h := "From: news@shop.example\r\n" +
		"List-Unsubscribe: <mailto:u@shop.example>, <https://shop.example/u?id=1>\r\n" +
		"List-Unsubscribe-Post: List-Unsubscribe=One-Click\r\n\r\n"
	m := read(imap.MessageHeader{UID: 1, Header: []byte(h)}, "inbox", "")
	if m.Unsubscribe != "https://shop.example/u?id=1" || !m.UnsubscribePost {
		t.Errorf("link %q, one-click %v; want the https link, one-click", m.Unsubscribe, m.UnsubscribePost)
	}

	tests := []struct {
		post, link string
		want       bool
	}{
		{"List-Unsubscribe=One-Click", "https://a.example/u", true},
		{" list-unsubscribe=one-click ", "https://a.example/u", true},
		{"List-Unsubscribe=One-Click", "http://a.example/u", false}, // RFC 8058 wants https
		{"List-Unsubscribe=One-Click", "mailto:u@a.example", false},
		{"", "https://a.example/u", false},
	}
	for _, tt := range tests {
		if got := oneClick(tt.post, tt.link); got != tt.want {
			t.Errorf("oneClick(%q, %q) = %v, want %v", tt.post, tt.link, got, tt.want)
		}
	}
}

func TestPeriodStart(t *testing.T) {
	zagreb, err := time.LoadLocation("Europe/Zagreb")
	if err != nil {
		t.Skip("no time zone data:", err)
	}
	now := time.Date(2026, 11, 18, 23, 30, 0, 0, time.UTC) // already the 19th in Zagreb
	got := PeriodStart(now, 7, zagreb)
	if want := time.Date(2026, 11, 13, 0, 0, 0, 0, zagreb); !got.Equal(want) {
		t.Errorf("start of a week = %v, want %v", got, want)
	}
}
