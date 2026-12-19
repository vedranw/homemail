package store

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestStatsState(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	mailboxID := newTestMailbox(t, s)

	st, err := s.StatsState(ctx, mailboxID)
	if err != nil {
		t.Fatal(err)
	}
	if st.UIDValidity != 0 || !st.Since.IsZero() || !st.CountedAt.IsZero() {
		t.Errorf("state before any count = %+v, want zero", st)
	}

	if err := s.ResetStats(ctx, mailboxID, 7); err != nil {
		t.Fatal(err)
	}
	month := time.Date(2026, 10, 19, 0, 0, 0, 0, time.UTC)
	week := time.Date(2026, 11, 11, 0, 0, 0, 0, time.UTC)
	for _, since := range []time.Time{week, month, week} {
		if err := s.SetStatsCounted(ctx, mailboxID, since); err != nil {
			t.Fatal(err)
		}
	}
	st, err = s.StatsState(ctx, mailboxID)
	if err != nil {
		t.Fatal(err)
	}
	if st.UIDValidity != 7 || !st.Since.Equal(month) || st.CountedAt.IsZero() {
		t.Errorf("state after counting a week, a month and a week = %+v, want UIDVALIDITY 7 since %v", st, month)
	}

	// Saved rows go with a reset.
	if err := s.SaveStats(ctx, mailboxID, []StatsMessage{{UID: 1, ReceivedAt: week, Kind: "person"}}); err != nil {
		t.Fatal(err)
	}
	if err := s.ResetStats(ctx, mailboxID, 8); err != nil {
		t.Fatal(err)
	}
	counted, err := s.CountedUIDs(ctx, mailboxID, []uint32{1})
	if err != nil {
		t.Fatal(err)
	}
	if len(counted) != 0 {
		t.Errorf("counted UIDs after a reset = %v, want none", counted)
	}
	if _, err := s.StatsState(ctx, 9999); err == nil {
		t.Error("state of an unknown mailbox: no error")
	}
}

func TestMailStats(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	inbox := newTestMailbox(t, s)
	accountID, err := s.UpsertAccount(ctx, "me@example.com", "imap.example.com")
	if err != nil {
		t.Fatal(err)
	}
	spam, err := s.UpsertMailbox(ctx, accountID, "Junk")
	if err != nil {
		t.Fatal(err)
	}

	// 23:30 UTC on 17 November is already 18 November in Zagreb.
	day17 := time.Date(2026, 11, 17, 10, 0, 0, 0, time.UTC)
	late17 := time.Date(2026, 11, 17, 23, 30, 0, 0, time.UTC)
	day18 := time.Date(2026, 11, 18, 9, 0, 0, 0, time.UTC)
	old := time.Date(2026, 10, 1, 9, 0, 0, 0, time.UTC)
	news := func(uid uint32, at time.Time, seen bool, unsubscribe string) StatsMessage {
		return StatsMessage{
			UID: uid, ReceivedAt: at, MessageID: "news" + string(rune('0'+uid)) + "@shop.example",
			Kind: "newsletter", FromName: "Shop", FromAddr: "news@shop.example", FromDomain: "shop.example",
			ListID: "deals.shop.example", Unsubscribe: unsubscribe, Seen: seen,
		}
	}
	err = s.SaveStats(ctx, inbox, []StatsMessage{
		{UID: 1, ReceivedAt: day17, MessageID: "a@x", Kind: "person", FromAddr: "jane@example.org", FromDomain: "example.org"},
		{UID: 2, ReceivedAt: late17, MessageID: "b@x", Kind: "person", FromAddr: "john@example.org", FromDomain: "example.org"},
		{UID: 3, ReceivedAt: day18, MessageID: "c@x", Kind: "automated", FromAddr: "no-reply@bank.example", FromDomain: "bank.example"},
		{UID: 4, ReceivedAt: day18, MessageID: "d@x", Kind: "sent", FromAddr: "me@example.com", FromDomain: "example.com"},
		news(5, day17, true, "https://shop.example/u/old"),
		news(6, day18, false, ""),
		{UID: 7, ReceivedAt: old, MessageID: "old@x", Kind: "person", FromDomain: "example.org"},
		// The same message as UID 1, a second time: counts once.
		{UID: 8, ReceivedAt: day17, MessageID: "a@x", Kind: "person", FromAddr: "jane@example.org", FromDomain: "example.org"},
		// Two messages without a Message-ID: each counts.
		{UID: 9, ReceivedAt: day18, Kind: "person", FromDomain: "example.net"},
		{UID: 10, ReceivedAt: day18, Kind: "person", FromDomain: "example.net"},
	})
	if err != nil {
		t.Fatal(err)
	}
	err = s.SaveStats(ctx, spam.ID, []StatsMessage{
		{UID: 1, ReceivedAt: day18, MessageID: "s1@x", Kind: "spam", FromDomain: "spam.example"},
		{UID: 2, ReceivedAt: day18, MessageID: "s2@x", Kind: "spam", FromDomain: "spam.example"},
		// Also in INBOX as UID 2, where it counts as a person's mail: spam wins.
		{UID: 3, ReceivedAt: late17, MessageID: "b@x", Kind: "spam", FromDomain: "example.org"},
	})
	if err != nil {
		t.Fatal(err)
	}
	// Saving again changes nothing.
	if err := s.SaveStats(ctx, inbox, []StatsMessage{{UID: 1, ReceivedAt: old, Kind: "spam"}}); err != nil {
		t.Fatal(err)
	}

	counted, err := s.CountedUIDs(ctx, inbox, []uint32{1, 6, 42})
	if err != nil {
		t.Fatal(err)
	}
	if len(counted) != 2 || !counted[1] || !counted[6] {
		t.Errorf("counted of UIDs 1, 6 and 42 = %v, want 1 and 6", counted)
	}
	if err := s.SetStatsSeen(ctx, inbox, map[uint32]bool{5: true, 6: true, 42: true}); err != nil {
		t.Fatal(err)
	}

	since := time.Date(2026, 11, 12, 0, 0, 0, 0, time.UTC)
	stats, err := s.MailStats(ctx, accountID, since, "Europe/Zagreb", 10)
	if err != nil {
		t.Fatal(err)
	}

	wantKinds := map[string]int{"person": 3, "newsletter": 2, "automated": 1, "sent": 1, "spam": 3}
	if len(stats.Kinds) != len(wantKinds) {
		t.Errorf("kinds = %v, want %v", stats.Kinds, wantKinds)
	}
	for k, n := range wantKinds {
		if stats.Kinds[k] != n {
			t.Errorf("kinds[%s] = %d, want %d (all: %v)", k, stats.Kinds[k], n, stats.Kinds)
		}
	}

	byDay := map[string]int{}
	for _, d := range stats.Days {
		byDay[d.Day.Format("2006-01-02")+" "+d.Kind] = d.Count
	}
	wantDays := map[string]int{
		"2026-11-17 person": 1, "2026-11-17 newsletter": 1,
		"2026-11-18 person": 2, "2026-11-18 spam": 3, "2026-11-18 newsletter": 1,
		"2026-11-18 automated": 1, "2026-11-18 sent": 1,
	}
	if len(byDay) != len(wantDays) {
		t.Errorf("days = %v, want %v", byDay, wantDays)
	}
	for k, n := range wantDays {
		if byDay[k] != n {
			t.Errorf("days[%s] = %d, want %d (all: %v)", k, byDay[k], n, byDay)
		}
	}

	wantSenders := []DomainCount{{"example.net", 2}, {"shop.example", 2}, {"bank.example", 1}, {"example.org", 1}}
	if !equalCounts(stats.Senders, wantSenders) {
		t.Errorf("senders = %v, want %v", stats.Senders, wantSenders)
	}
	wantSpam := []DomainCount{{"spam.example", 2}, {"example.org", 1}}
	if !equalCounts(stats.SpamSenders, wantSpam) {
		t.Errorf("spam senders = %v, want %v", stats.SpamSenders, wantSpam)
	}

	if len(stats.Newsletters) != 1 {
		t.Fatalf("newsletters = %+v, want one", stats.Newsletters)
	}
	n := stats.Newsletters[0]
	want := NewsletterCount{
		Key: "deals.shop.example", Name: "Shop", Address: "news@shop.example", Domain: "shop.example",
		Unsubscribe: "https://shop.example/u/old", Count: 2, Read: 2,
	}
	if n != want {
		t.Errorf("newsletter = %+v, want %+v", n, want)
	}

	// How to unsubscribe, and that it was done.
	link, err := s.NewsletterLink(ctx, accountID, "deals.shop.example")
	if err != nil {
		t.Fatal(err)
	}
	if link != (UnsubscribeLink{Name: "Shop", Link: "https://shop.example/u/old"}) {
		t.Errorf("link = %+v", link)
	}
	if _, err := s.NewsletterLink(ctx, accountID, "other.example"); !errors.Is(err, ErrNotFound) {
		t.Errorf("unknown newsletter: %v, want ErrNotFound", err)
	}
	if err := s.MarkUnsubscribed(ctx, accountID, "deals.shop.example", "one_click"); err != nil {
		t.Fatal(err)
	}
	if err := s.MarkUnsubscribed(ctx, accountID, "deals.shop.example", "mail"); err != nil {
		t.Fatalf("again: %v", err)
	}
	stats, err = s.MailStats(ctx, accountID, since, "UTC", 10)
	if err != nil {
		t.Fatal(err)
	}
	if u := stats.Newsletters[0].Unsubscribed; u == nil || time.Since(*u) > time.Minute {
		t.Errorf("unsubscribed = %v, want just now", u)
	}

	// A shorter top list.
	stats, err = s.MailStats(ctx, accountID, since, "UTC", 1)
	if err != nil {
		t.Fatal(err)
	}
	if len(stats.Senders) != 1 || len(stats.SpamSenders) != 1 {
		t.Errorf("top 1: senders %v, spam %v, want one each", stats.Senders, stats.SpamSenders)
	}
}

func equalCounts(a, b []DomainCount) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}
