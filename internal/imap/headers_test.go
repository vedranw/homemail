package imap

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	goimap "github.com/emersion/go-imap/v2"
)

func TestUIDsSinceAndHeaders(t *testing.T) {
	cfg, _, user := startServerUser(t)
	// The server already holds one message from now (UID 1). Add one from
	// two weeks ago and one from yesterday.
	day := 24 * time.Hour
	news := "From: Shop <news@shop.example>\r\n" +
		"List-Unsubscribe: <https://shop.example/u/1>\r\n" +
		"Subject: Sale\r\n" +
		"\r\n" + strings.Repeat("A long body that must not be fetched.\r\n", 1000)
	for _, m := range []struct {
		raw  string
		when time.Time
	}{
		{"From: old@example.com\r\nSubject: Old\r\n\r\nOld\r\n", time.Now().Add(-14 * day)},
		{news, time.Now().Add(-day)},
	} {
		_, err := user.Append("INBOX", strings.NewReader(m.raw), &goimap.AppendOptions{Time: m.when})
		if err != nil {
			t.Fatal(err)
		}
	}
	c, _ := dialTest(t, cfg)
	ctx := context.Background()

	uids, err := c.UIDsSince(ctx, time.Now().Add(-7*day))
	if err != nil {
		t.Fatal(err)
	}
	if len(uids) != 2 || uids[0] != 1 || uids[1] != 3 {
		t.Fatalf("UIDs of the last week = %v, want [1 3]", uids)
	}

	headers, err := c.Headers(ctx, []uint32{3, 1, 99}, []string{"From", "List-Unsubscribe"})
	if err != nil {
		t.Fatal(err)
	}
	if len(headers) != 2 || headers[0].UID != 1 || headers[1].UID != 3 {
		t.Fatalf("headers for UIDs 3, 1 and 99 = %+v, want UIDs 1 and 3 in order", headers)
	}
	h := string(headers[1].Header)
	if !strings.Contains(h, "news@shop.example") || !strings.Contains(h, "https://shop.example/u/1") {
		t.Errorf("header of UID 3 = %q, want From and List-Unsubscribe", h)
	}
	if strings.Contains(h, "Subject") || strings.Contains(h, "long body") {
		t.Errorf("header of UID 3 = %q, want only the fields asked for", h)
	}
	if got := time.Since(headers[1].InternalDate); got < 23*time.Hour || got > 25*time.Hour {
		t.Errorf("UID 3 arrived %v ago, want about a day", got)
	}
}

func TestSearchAndFlagsOf(t *testing.T) {
	cfg, _, user := startServerUser(t)
	// UID 1 is "Hi" from bob. Add two more.
	for _, raw := range []string{
		"From: Shop <news@shop.example>\r\nTo: jane@example.org\r\nSubject: Your invoice\r\n\r\nThe invoice is attached.\r\n",
		"From: john@example.org\r\nCc: jane@example.org\r\nSubject: Lunch\r\n\r\nLunch on Friday?\r\n",
	} {
		if _, err := user.Append("INBOX", strings.NewReader(raw), &goimap.AppendOptions{Flags: []goimap.Flag{goimap.FlagSeen}}); err != nil {
			t.Fatal(err)
		}
	}
	c, _ := dialTest(t, cfg)
	ctx := context.Background()

	tests := []struct {
		name string
		cr   Criteria
		want []uint32
	}{
		{"text in the body", Criteria{Text: []string{"invoice"}}, []uint32{2}},
		{"from", Criteria{From: []string{"shop"}}, []uint32{2}},
		{"to or cc", Criteria{To: []string{"jane@"}}, []uint32{2, 3}},
		{"subject", Criteria{Subject: []string{"lunch"}}, []uint32{3}},
		{"unseen", Criteria{Unseen: true}, []uint32{1}},
		{"seen, not lunch", Criteria{Seen: true, Not: []string{"lunch"}}, []uint32{2}},
		{"nothing", Criteria{Text: []string{"no such words"}}, nil},
	}
	for _, tt := range tests {
		got, err := c.Search(ctx, tt.cr)
		if err != nil {
			t.Fatalf("%s: %v", tt.name, err)
		}
		if !slices.Equal(got, tt.want) {
			t.Errorf("%s: UIDs %v, want %v", tt.name, got, tt.want)
		}
	}

	flags, err := c.FlagsOf(ctx, []uint32{1, 3, 99})
	if err != nil {
		t.Fatal(err)
	}
	if len(flags) != 2 || len(flags[1]) != 0 || !slices.Contains(flags[3], `\Seen`) {
		t.Errorf("FlagsOf = %v, want UID 1 without flags and 3 seen", flags)
	}
}
