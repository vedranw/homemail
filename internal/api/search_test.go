package api

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"slices"
	"testing"
	"time"

	"github.com/vedranw/homemail/internal/search"
	"github.com/vedranw/homemail/internal/store"
)

func TestSearchMessages(t *testing.T) {
	db := &fakeStore{found: []store.SearchResult{
		{
			MessageSummary: store.MessageSummary{ID: 5, Subject: "Your café bill for November", SentAt: time.Date(2026, 11, 3, 9, 0, 0, 0, time.UTC)},
			MailboxID:      2, Mailbox: "INBOX", Role: "inbox", AccountID: testAccountID,
			Text: "Dear customer, your café bill is attached.",
		},
		{MessageSummary: store.MessageSummary{ID: 4, Subject: "Café"}, MailboxID: 3, AccountID: testAccountID},
	}}
	path := "/api/search?limit=1&q=" + url.QueryEscape("cafe is:unread")
	rec := testEnv{db: db}.do(t, newRequest(http.MethodGet, path, ""))

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d; body %s", rec.Code, rec.Body)
	}
	if !db.gotSearch.Unread || len(db.gotSearch.Terms) != 1 || !slices.Equal(db.gotSearchIn, []int64{testAccountID}) {
		t.Errorf("searched %+v in %v", db.gotSearch, db.gotSearchIn)
	}
	got := decodeJSON[searchResponse](t, rec.Body.String())
	if len(got.Messages) != 1 || got.NextCursor == nil {
		t.Fatalf("page = %+v, want one message and a next page", got)
	}
	m := got.Messages[0]
	if m.ID != 5 || m.Mailbox != "INBOX" || m.Role != "inbox" || m.Account != testAccountID || m.MailboxID != 2 {
		t.Errorf("result = %+v", m)
	}
	want := []segmentDTO{{Text: "Your "}, {Text: "café", Hit: true}, {Text: " bill for November"}}
	if !slices.Equal(m.SubjectMarked, want) {
		t.Errorf("subject = %+v, want %+v", m.SubjectMarked, want)
	}
	if len(m.Snippet) != 3 || !m.Snippet[1].Hit || m.Snippet[1].Text != "café" {
		t.Errorf("snippet = %+v", m.Snippet)
	}
}

func TestSearchNeedsWords(t *testing.T) {
	for _, q := range []string{"", "   "} {
		rec := testEnv{}.do(t, newRequest(http.MethodGet, "/api/search?q="+url.QueryEscape(q), ""))
		if rec.Code != http.StatusBadRequest {
			t.Errorf("q=%q: status = %d, want 400", q, rec.Code)
		}
	}
	rec := testEnv{}.do(t, newRequest(http.MethodGet, "/api/search?q=x&account=99", ""))
	if rec.Code != http.StatusNotFound {
		t.Errorf("unknown account: status = %d, want 404", rec.Code)
	}
}

func TestSearchServer(t *testing.T) {
	var asked []int64
	finder := func(id int64, stored int, more bool, err error) SearchServer {
		return func(_ context.Context, q search.Query, max int) (int, bool, error) {
			asked = append(asked, id)
			if len(q.Terms) != 1 || max <= 0 {
				t.Errorf("account %d asked with %+v, max %d", id, q, max)
			}
			return stored, more, err
		}
	}
	accounts := func(a, b SearchServer) *fakeAccounts {
		return &fakeAccounts{list: []*Account{
			{ID: testAccountID, Self: testSelf, SearchServer: a, Sync: &fakeRunner{}},
			{ID: testAccountID + 1, SearchServer: b, Sync: &fakeRunner{}},
		}}
	}
	path := "/api/search/server?q=" + url.QueryEscape("invoice")

	tests := []struct {
		name   string
		a, b   SearchServer
		status int
		want   serverSearchResponse
	}{
		{"both", finder(7, 3, false, nil), finder(8, 2, true, nil), http.StatusOK, serverSearchResponse{Stored: 5, More: true}},
		{"one fails", finder(7, 3, false, nil), finder(8, 0, false, errors.New("imap: connection reset")), http.StatusOK, serverSearchResponse{Stored: 3}},
		{"both fail", finder(7, 0, false, errors.New("refused")), finder(8, 0, false, errors.New("refused")), http.StatusBadGateway, serverSearchResponse{}},
		{"one cannot", nil, finder(8, 1, false, nil), http.StatusOK, serverSearchResponse{Stored: 1}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			asked = nil
			rec := testEnv{accounts: accounts(tt.a, tt.b)}.do(t, newRequest(http.MethodPost, path, ""))
			if rec.Code != tt.status {
				t.Fatalf("status = %d, want %d; body %s", rec.Code, tt.status, rec.Body)
			}
			if tt.status == http.StatusOK {
				if got := decodeJSON[serverSearchResponse](t, rec.Body.String()); got != tt.want {
					t.Errorf("answer = %+v, want %+v", got, tt.want)
				}
			}
		})
	}

	// ?account= asks one account only.
	asked = nil
	env := testEnv{accounts: accounts(finder(7, 1, false, nil), finder(8, 1, false, nil))}
	env.do(t, newRequest(http.MethodPost, path+"&account=8", ""))
	if !slices.Equal(asked, []int64{8}) {
		t.Errorf("asked %v, want only account 8", asked)
	}
	if rec := env.do(t, newRequest(http.MethodPost, "/api/search/server?q=", "")); rec.Code != http.StatusBadRequest {
		t.Errorf("empty q: status = %d, want 400", rec.Code)
	}
}
