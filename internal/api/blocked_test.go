package api

import (
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/vedranw/homemail/internal/imap"
	"github.com/vedranw/homemail/internal/mail"
)

func TestBlockSender(t *testing.T) {
	db := &fakeStore{inboxFrom: []int64{5, 6}}
	act := &fakeActions{}
	post := func(body string) (int, string) {
		t.Helper()
		rec := do(t, db, act, newRequest(http.MethodPost, "/api/blocked", body))
		return rec.Code, rec.Body.String()
	}

	// Without move the mail server is left alone.
	code, body := post(`{"sender":" Spam@Example.org "}`)
	if want := `{"id":1,"sender":"spam@example.org","created_at":"1970-01-01T00:00:00Z","moved":0,"failed":0}`; code != http.StatusOK || body != want {
		t.Errorf("block: %d %s, want %s", code, body, want)
	}
	if len(act.calls) != 0 {
		t.Errorf("calls %q, want none", act.calls)
	}

	code, body = post(`{"sender":"shop.test","move":true}`)
	if code != http.StatusOK || !strings.Contains(body, `"moved":2,"failed":0`) {
		t.Errorf("block and move: %d %s", code, body)
	}
	if want := []string{"SpamOf [5 6]"}; !slices.Equal(act.calls, want) || !act.closed {
		t.Errorf("calls %q (closed: %v), want %q and closed", act.calls, act.closed, want)
	}

	rec := do(t, db, nil, newRequest(http.MethodGet, "/api/blocked", ""))
	if want := `{"blocked":[{"id":1,"sender":"spam@example.org","created_at":"1970-01-01T00:00:00Z"},` +
		`{"id":2,"sender":"shop.test","created_at":"1970-01-01T00:00:00Z"}]}`; rec.Body.String() != want {
		t.Errorf("list: %s, want %s", rec.Body, want)
	}

	rec = do(t, db, nil, newRequest(http.MethodDelete, "/api/blocked/1", ""))
	if rec.Code != http.StatusNoContent || !slices.Equal(db.blocked, []string{"shop.test"}) {
		t.Errorf("unblock: %d, left %q", rec.Code, db.blocked)
	}
	for path, want := range map[string]int{"/api/blocked/9": http.StatusNotFound, "/api/blocked/x": http.StatusBadRequest} {
		if rec := do(t, db, nil, newRequest(http.MethodDelete, path, "")); rec.Code != want {
			t.Errorf("DELETE %s: %d, want %d", path, rec.Code, want)
		}
	}
}

// A sender stays blocked when their old mail cannot be moved.
func TestBlockSenderMoveFails(t *testing.T) {
	for name, tc := range map[string]struct {
		act  *fakeActions
		want string
	}{
		"one message":    {&fakeActions{batchFail: []int64{6}, labelErr: imap.ErrMessageGone}, `"moved":1,"failed":1`},
		"no mail server": {&fakeActions{connectErr: errors.New("refused")}, `"moved":0,"failed":2`},
	} {
		db := &fakeStore{inboxFrom: []int64{5, 6}}
		rec := do(t, db, tc.act, newRequest(http.MethodPost, "/api/blocked", `{"sender":"shop.test","move":true}`))
		if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), tc.want) || len(db.blocked) != 1 {
			t.Errorf("%s: %d %s, blocked %q; want %s and blocked", name, rec.Code, rec.Body, db.blocked, tc.want)
		}
	}
}

func TestBlockSenderRefused(t *testing.T) {
	// The address of the account the router under test serves.
	own := testSelf.Email
	_, domain, _ := strings.Cut(own, "@")
	for _, tc := range []struct{ sender, code string }{
		{"", "invalid_sender"},
		{"not an address", "invalid_sender"},
		{"gmail.com", "shared_domain"},
		{strings.ToUpper(own), "own_address"},
		{domain, "own_address"},
	} {
		db := &fakeStore{}
		body, _ := json.Marshal(map[string]string{"sender": tc.sender})
		rec := do(t, db, nil, newRequest(http.MethodPost, "/api/blocked", string(body)))
		var resp struct{ Code string }
		if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
			t.Fatal(err)
		}
		if rec.Code != http.StatusBadRequest || resp.Code != tc.code || len(db.blocked) != 0 {
			t.Errorf("%q: %d %s, want 400 %s", tc.sender, rec.Code, rec.Body, tc.code)
		}
	}
}

func TestBlockedNeedsLogin(t *testing.T) {
	for _, r := range [][2]string{{http.MethodGet, "/api/blocked"}, {http.MethodPost, "/api/blocked"}, {http.MethodDelete, "/api/blocked/1"}} {
		if rec := do(t, &fakeStore{}, nil, newAnonymousRequest(r[0], r[1], "")); rec.Code != http.StatusUnauthorized {
			t.Errorf("%s %s: %d, want 401", r[0], r[1], rec.Code)
		}
	}
}

// A message says which domain can be blocked, also after a change to it, and
// none where POST /api/blocked would refuse it.
func TestSenderDomain(t *testing.T) {
	for from, want := range map[string]string{
		"news@mail.shop.test": "shop.test",
		"jane@gmail.com":      "", // anyone's
		"jane@example.com":    "", // the user's own, me@example.com
	} {
		msg := testMessage()
		msg.From = mail.Address{Email: from}
		db := &fakeStore{message: msg}
		for _, req := range []*http.Request{
			newRequest(http.MethodGet, "/api/messages/5", ""),
			newRequest(http.MethodPatch, "/api/messages/5", `{"seen":true}`),
		} {
			rec := do(t, db, &fakeActions{}, req)
			var got struct {
				SenderDomain string `json:"sender_domain"`
			}
			if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil || rec.Code != http.StatusOK {
				t.Fatalf("%s: %d %s", req.Method, rec.Code, rec.Body)
			}
			if got.SenderDomain != want {
				t.Errorf("%s of mail from %s: sender_domain %q, want %q", req.Method, from, got.SenderDomain, want)
			}
		}
	}
}
