package api

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/vedranw/homemail/internal/stats"
	"github.com/vedranw/homemail/internal/store"
)

func unsubscribeStore() *fakeStore {
	return &fakeStore{unsubLinks: map[string]store.UnsubscribeLink{
		"deals.shop.example": {Name: "Shop", Link: "https://shop.example/u?id=1", OneClick: true},
		"news@list.example":  {Name: "List", Link: "mailto:leave@list.example?subject=leave"},
		"page.example":       {Name: "Page", Link: "https://page.example/unsubscribe"},
	}}
}

func TestUnsubscribeOneClick(t *testing.T) {
	db := unsubscribeStore()
	var posted string
	env := testEnv{db: db, stats: &fakeStats{}, oneClick: func(_ context.Context, link string) error {
		posted = link
		return nil
	}}

	rec := env.do(t, newRequest(http.MethodPost, "/api/stats/unsubscribe", `{"newsletter":"deals.shop.example"}`))

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d; body %s", rec.Code, rec.Body)
	}
	if got := decodeJSON[unsubscribeResponse](t, rec.Body.String()); got.How != "one_click" {
		t.Errorf("answer = %+v", got)
	}
	if posted != "https://shop.example/u?id=1" {
		t.Errorf("posted to %q", posted)
	}
	if db.unsubscribed["deals.shop.example"] != "one_click" {
		t.Errorf("marked = %v", db.unsubscribed)
	}
}

func TestUnsubscribeOneClickFails(t *testing.T) {
	db := unsubscribeStore()
	env := testEnv{db: db, stats: &fakeStats{}, oneClick: func(context.Context, string) error {
		return errors.New("shop.example answered 500")
	}}

	rec := env.do(t, newRequest(http.MethodPost, "/api/stats/unsubscribe", `{"newsletter":"deals.shop.example"}`))

	if rec.Code != http.StatusBadGateway || !strings.Contains(rec.Body.String(), `"unsubscribe_failed"`) {
		t.Errorf("status = %d; body %s", rec.Code, rec.Body)
	}
	if len(db.unsubscribed) != 0 {
		t.Errorf("marked = %v, want nothing", db.unsubscribed)
	}
}

func TestUnsubscribeByMail(t *testing.T) {
	db := unsubscribeStore()
	m := &fakeMailer{}
	env := testEnv{db: db, mailer: m, stats: &fakeStats{}}

	rec := env.do(t, newRequest(http.MethodPost, "/api/stats/unsubscribe", `{"newsletter":"news@list.example"}`))

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d; body %s", rec.Code, rec.Body)
	}
	if got := decodeJSON[unsubscribeResponse](t, rec.Body.String()); got.How != "mail" || got.To != "leave@list.example" {
		t.Errorf("answer = %+v", got)
	}
	if !m.sent || m.from != testSelf.Email || len(m.to) != 1 || m.to[0] != "leave@list.example" ||
		!strings.Contains(m.raw, "Subject: leave\r\n") {
		t.Errorf("mail from %q to %v:\n%s", m.from, m.to, m.raw)
	}
	if db.unsubscribed["news@list.example"] != "mail" {
		t.Errorf("marked = %v", db.unsubscribed)
	}
}

func TestUnsubscribeOnAPage(t *testing.T) {
	db := unsubscribeStore()
	env := testEnv{db: db, stats: &fakeStats{}, oneClick: func(context.Context, string) error {
		t.Error("POSTed to a page")
		return nil
	}}

	rec := env.do(t, newRequest(http.MethodPost, "/api/stats/unsubscribe", `{"newsletter":"page.example"}`))

	got := decodeJSON[unsubscribeResponse](t, rec.Body.String())
	if rec.Code != http.StatusOK || got.How != "web" || got.URL != "https://page.example/unsubscribe" {
		t.Errorf("status = %d; answer %+v", rec.Code, got)
	}
	if len(db.unsubscribed) != 0 {
		t.Errorf("marked = %v, want nothing: what happens on the page is not known", db.unsubscribed)
	}
}

func TestUnsubscribeBadRequests(t *testing.T) {
	tests := []struct {
		name, body string
		stats      Stats
		want       int
	}{
		{"unknown newsletter", `{"newsletter":"other.example"}`, &fakeStats{}, http.StatusNotFound},
		{"no newsletter", `{}`, &fakeStats{}, http.StatusBadRequest},
		{"not json", `x`, &fakeStats{}, http.StatusBadRequest},
		{"no dashboard", `{"newsletter":"deals.shop.example"}`, nil, http.StatusNotFound},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			db := unsubscribeStore()
			rec := testEnv{db: db, stats: tt.stats}.do(t, newRequest(http.MethodPost, "/api/stats/unsubscribe", tt.body))
			if rec.Code != tt.want {
				t.Errorf("status = %d, want %d; body %s", rec.Code, tt.want, rec.Body)
			}
			if len(db.unsubscribed) != 0 {
				t.Errorf("marked = %v", db.unsubscribed)
			}
		})
	}
}

func TestStatsSayHowToUnsubscribe(t *testing.T) {
	at := time.Date(2026, 12, 19, 10, 0, 0, 0, time.UTC)
	f := &fakeStats{report: stats.Report{Newsletters: []store.NewsletterCount{
		{Key: "a.example", Name: "A", Unsubscribe: "https://a.example/u", OneClick: true, Unsubscribed: &at},
		{Key: "b.example", Name: "B", Unsubscribe: "mailto:u@b.example"},
		{Key: "c.example", Name: "C", Unsubscribe: "https://c.example/u"},
		{Key: "d.example", Name: "D"},
	}}}

	rec := testEnv{stats: f}.do(t, newRequest(http.MethodGet, "/api/stats", ""))

	got := decodeJSON[statsDTO](t, rec.Body.String()).Newsletters
	if len(got) != 4 {
		t.Fatalf("newsletters = %+v", got)
	}
	for i, want := range []string{"one_click", "mail", "web", ""} {
		if got[i].UnsubscribeBy != want {
			t.Errorf("%s: by %q, want %q", got[i].Key, got[i].UnsubscribeBy, want)
		}
	}
	if got[0].UnsubscribedAt == nil || !got[0].UnsubscribedAt.Equal(at) || got[1].UnsubscribedAt != nil {
		t.Errorf("unsubscribed at %v, %v", got[0].UnsubscribedAt, got[1].UnsubscribedAt)
	}
}

func TestUnsubscribeNeedsLogin(t *testing.T) {
	rec := testEnv{stats: &fakeStats{}}.do(t, newAnonymousRequest(http.MethodPost, "/api/stats/unsubscribe", `{"newsletter":"a"}`))
	if rec.Code != http.StatusUnauthorized {
		t.Errorf("status = %d, want 401", rec.Code)
	}
}
