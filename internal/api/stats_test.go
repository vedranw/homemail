package api

import (
	"context"
	"errors"
	"net/http"
	"testing"
	"time"

	"github.com/vedranw/homemail/internal/stats"
	"github.com/vedranw/homemail/internal/store"
)

// fakeStats stands in for the counter and keeps what it was asked.
type fakeStats struct {
	report   stats.Report
	countErr error
	since    time.Time
	loc      *time.Location
	counts   int
}

func (f *fakeStats) Report(_ context.Context, since time.Time, loc *time.Location) (stats.Report, error) {
	f.since, f.loc = since, loc
	r := f.report
	r.Since = since
	return r, nil
}

func (f *fakeStats) Count(_ context.Context, since time.Time) error {
	f.since = since
	f.counts++
	return f.countErr
}

func TestGetStats(t *testing.T) {
	f := &fakeStats{report: stats.Report{
		Complete:  true,
		CountedAt: time.Date(2026, 11, 18, 9, 0, 0, 0, time.UTC),
		Kinds:     map[string]int{stats.Person: 3, stats.Spam: 2, stats.Draft: 1},
		Days: []stats.Day{
			{Date: "2026-11-17", Kinds: map[string]int{}},
			{Date: "2026-11-18", Kinds: map[string]int{stats.Person: 3, stats.Spam: 2}},
		},
		Senders: []store.DomainCount{{Domain: "example.org", Count: 3}},
		Newsletters: []store.NewsletterCount{
			{Address: "news@shop.example", Domain: "shop.example", Unsubscribe: "https://shop.example/u", Count: 4, Read: 1},
		},
	}}

	rec := testEnv{stats: f}.do(t, newRequest(http.MethodGet, "/api/stats?days=2&tz=Europe/Zagreb", ""))

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d; body %s", rec.Code, rec.Body)
	}
	if f.loc == nil || f.loc.String() != "Europe/Zagreb" {
		t.Errorf("time zone = %v, want Europe/Zagreb", f.loc)
	}
	if want := stats.PeriodStart(time.Now(), 2, f.loc); !f.since.Equal(want) {
		t.Errorf("since = %v, want %v", f.since, want)
	}

	got := decodeJSON[statsDTO](t, rec.Body.String())
	if !got.Complete || got.CountedAt == nil || got.Totals.Person != 3 || got.Totals.Spam != 2 {
		t.Errorf("stats = %+v", got)
	}
	if len(got.Days) != 2 || got.Days[1].Date != "2026-11-18" || got.Days[1].Person != 3 || got.Days[0].Person != 0 {
		t.Errorf("days = %+v", got.Days)
	}
	if len(got.SpamSenders) != 0 || got.SpamSenders == nil {
		t.Errorf("spam senders = %#v, want an empty list", got.SpamSenders)
	}
	// A newsletter without a sender name is named by its address.
	if n := got.Newsletters; len(n) != 1 || n[0].Name != "news@shop.example" || n[0].Read != 1 {
		t.Errorf("newsletters = %+v", n)
	}
}

func TestGetStatsDefaultsToAWeekInUTC(t *testing.T) {
	f := &fakeStats{}
	rec := testEnv{stats: f}.do(t, newRequest(http.MethodGet, "/api/stats", ""))

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d; body %s", rec.Code, rec.Body)
	}
	if want := stats.PeriodStart(time.Now(), 7, time.UTC); !f.since.Equal(want) || f.loc != time.UTC {
		t.Errorf("since = %v in %v, want %v in UTC", f.since, f.loc, want)
	}
}

func TestStatsBadPeriod(t *testing.T) {
	for _, query := range []string{"days=0", "days=91", "days=week", "tz=Mars/Base", "tz=Local"} {
		f := &fakeStats{}
		for _, method := range []string{http.MethodGet, http.MethodPost} {
			path := "/api/stats?" + query
			if method == http.MethodPost {
				path = "/api/stats/refresh?" + query
			}
			rec := testEnv{stats: f}.do(t, newRequest(method, path, ""))
			if rec.Code != http.StatusBadRequest {
				t.Errorf("%s %s: status = %d, want 400", method, path, rec.Code)
			}
		}
		if f.counts != 0 {
			t.Errorf("%s: counted anyway", query)
		}
	}
}

func TestRefreshStats(t *testing.T) {
	tests := []struct {
		name string
		err  error
		want int
	}{
		{"counted", nil, http.StatusNoContent},
		{"no mailbox yet", stats.ErrNothingToCount, http.StatusConflict},
		{"mail server fails", errors.New("imap: connection reset"), http.StatusBadGateway},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := &fakeStats{countErr: tt.err}
			rec := testEnv{stats: f}.do(t, newRequest(http.MethodPost, "/api/stats/refresh?days=30&tz=Europe/Zagreb", ""))

			if rec.Code != tt.want || f.counts != 1 {
				t.Errorf("status = %d, counts = %d, want %d and one count; body %s", rec.Code, f.counts, tt.want, rec.Body)
			}
		})
	}
}

func TestStatsNeedLogin(t *testing.T) {
	rec := testEnv{stats: &fakeStats{}}.do(t, newAnonymousRequest(http.MethodGet, "/api/stats", ""))
	if rec.Code != http.StatusUnauthorized {
		t.Errorf("status = %d, want 401", rec.Code)
	}
}
