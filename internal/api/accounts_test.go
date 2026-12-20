package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/vedranw/homemail/internal/accounts"
	"github.com/vedranw/homemail/internal/imap"
	"github.com/vedranw/homemail/internal/store"
)

// fakeAccounts stands in for the server's accounts.
type fakeAccounts struct {
	list []*Account

	addErr    error          // what Add fails with
	added     accounts.Input // what Add was given
	removeErr error
	removed   int64
}

func (f *fakeAccounts) List() []*Account { return f.list }

func (f *fakeAccounts) Get(id int64) (*Account, bool) {
	for _, a := range f.list {
		if a.ID == id {
			return a, true
		}
	}
	return nil, false
}

func (f *fakeAccounts) Add(_ context.Context, in accounts.Input) (*Account, error) {
	f.added = in
	if f.addErr != nil {
		return nil, f.addErr
	}
	a := &Account{ID: 42, Email: in.Email, Name: in.Name, Owner: in.Owner, Servers: accounts.Servers{IMAPHost: "imap.example.org", IMAPPort: 993}}
	f.list = append(f.list, a)
	return a, nil
}

func (f *fakeAccounts) Remove(_ context.Context, id int64) error {
	f.removed = id
	return f.removeErr
}

func (f *fakeAccounts) Discover(ctx context.Context, email string) (accounts.Discovery, error) {
	return accounts.Discover(ctx, nil, email)
}

func (f *fakeAccounts) Reorder(_ context.Context, ids []int64) error {
	have := make([]int64, len(f.list))
	byID := map[int64]*Account{}
	for i, a := range f.list {
		have[i] = a.ID
		byID[a.ID] = a
	}
	if err := accounts.CheckOrder(have, ids); err != nil {
		return err
	}
	for i, id := range ids {
		f.list[i] = byID[id]
	}
	return nil
}

// twoAccounts is the test account and a second one, with mail of its own.
func twoAccounts(e testEnv, second *fakeActions) *fakeAccounts {
	other := &Account{ID: testAccountID + 1, Email: "jane@work.example", Name: "Work",
		Connect: second.connect, Mailer: &fakeMailer{}, Sync: &fakeRunner{}}
	return &fakeAccounts{list: []*Account{e.account(), other}}
}

func TestListAccounts(t *testing.T) {
	env := testEnv{sync: &fakeRunner{}}
	env.accounts = twoAccounts(env, nil)
	rec := env.do(t, newRequest(http.MethodGet, "/api/accounts", ""))

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d; body %s", rec.Code, rec.Body)
	}
	got := decodeJSON[accountsResponse](t, rec.Body.String())
	if len(got.Accounts) != 2 || !got.Accounts[0].FromConfig || got.Accounts[1].Name != "Work" {
		t.Errorf("accounts = %+v", got.Accounts)
	}
}

func TestGuessServers(t *testing.T) {
	rec := testEnv{}.do(t, newRequest(http.MethodGet, "/api/accounts/guess?email=jane@gmail.com", ""))
	got := decodeJSON[discoveryDTO](t, rec.Body.String())
	if rec.Code != http.StatusOK || got.Servers.IMAPHost != "imap.gmail.com" || got.Servers.SMTPSecurity != "tls" {
		t.Errorf("status %d, servers %+v", rec.Code, got.Servers)
	}
	if p := got.Provider; p.ID != "gmail" || !p.AppPassword || len(p.Steps) == 0 || p.HelpURL == "" {
		t.Errorf("provider = %+v", p)
	}

	// An unknown provider: no name, no steps, but [] rather than null.
	rec = testEnv{}.do(t, newRequest(http.MethodGet, "/api/accounts/guess?email=jane@own.example", ""))
	if body := rec.Body.String(); !strings.Contains(body, `"steps":[]`) || !strings.Contains(body, `"id":""`) {
		t.Errorf("unknown provider: body %s", body)
	}

	rec = testEnv{}.do(t, newRequest(http.MethodGet, "/api/accounts/guess?email=jane", ""))
	if rec.Code != http.StatusBadRequest {
		t.Errorf("not an address: status = %d, want 400", rec.Code)
	}
}

func TestAddAccount(t *testing.T) {
	body := `{"email":"jane@work.example","password":"app password","name":"Work","smtp_port":587}`
	tests := []struct {
		name string
		err  error
		want int
	}{
		{"added", nil, http.StatusCreated},
		{"bad input", fmt.Errorf("%w: the password is empty", accounts.ErrInvalid), http.StatusBadRequest},
		{"there already", fmt.Errorf("account: %w", store.ErrExists), http.StatusConflict},
		{"wrong password", &accounts.LoginError{
			IMAPHost: "imap.work.example", SMTPHost: "smtp.work.example",
			IMAP: fmt.Errorf("%w: Invalid credentials", imap.ErrLoginRefused),
		}, http.StatusUnprocessableEntity},
		{"no key", accounts.ErrNoKey, http.StatusServiceUnavailable},
		{"broken database", errors.New("connection reset"), http.StatusInternalServerError},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := &fakeAccounts{addErr: tt.err}
			rec := testEnv{accounts: f}.do(t, newRequest(http.MethodPost, "/api/accounts", body))

			if rec.Code != tt.want {
				t.Fatalf("status = %d, want %d; body %s", rec.Code, tt.want, rec.Body)
			}
			if f.added.Email != "jane@work.example" || f.added.Password != "app password" || f.added.SMTPPort != 587 {
				t.Errorf("Add got %+v", f.added)
			}
			if tt.want == http.StatusUnprocessableEntity {
				got := decodeJSON[loginFailedResponse](t, rec.Body.String())
				if got.IMAP.OK || got.IMAP.Problem != "password" || !got.SMTP.OK || got.Error == "" {
					t.Errorf("login result = %+v", got)
				}
			}
			if tt.err == nil {
				got := decodeJSON[accountDTO](t, rec.Body.String())
				if got.ID != 42 || got.Name != "Work" || got.Servers.IMAPHost != "imap.example.org" {
					t.Errorf("account = %+v", got)
				}
			}
		})
	}
}

func TestRemoveAccount(t *testing.T) {
	tests := []struct {
		name string
		err  error
		want int
	}{
		{"removed", nil, http.StatusNoContent},
		{"unknown", fmt.Errorf("account 9: %w", store.ErrNotFound), http.StatusNotFound},
		{"from .env", accounts.ErrFromConfig, http.StatusConflict},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := &fakeAccounts{removeErr: tt.err}
			rec := testEnv{accounts: f}.do(t, newRequest(http.MethodDelete, "/api/accounts/9", ""))
			if rec.Code != tt.want || f.removed != 9 {
				t.Errorf("status = %d, removed %d; want %d and 9", rec.Code, f.removed, tt.want)
			}
		})
	}
}

func TestOrderAccounts(t *testing.T) {
	env := testEnv{}
	f := twoAccounts(env, &fakeActions{})
	env.accounts = f
	first, second := f.list[0].ID, f.list[1].ID

	// The second first: the answer is the list in that order.
	rec := env.do(t, newRequest(http.MethodPut, "/api/accounts/order", fmt.Sprintf(`{"ids":[%d,%d]}`, second, first)))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body %s", rec.Code, rec.Body)
	}
	var resp accountsResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if len(resp.Accounts) != 2 || resp.Accounts[0].ID != second || resp.Accounts[1].ID != first {
		t.Errorf("answer = %+v, want account %d, then %d", resp.Accounts, second, first)
	}

	// An order that leaves one out, names one twice or an unknown one.
	for _, body := range []string{
		fmt.Sprintf(`{"ids":[%d]}`, first),
		fmt.Sprintf(`{"ids":[%d,%d]}`, first, first),
		fmt.Sprintf(`{"ids":[%d,999]}`, first),
		`{}`,
	} {
		rec := env.do(t, newRequest(http.MethodPut, "/api/accounts/order", body))
		if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), `"code":"bad_order"`) {
			t.Errorf("%s: status = %d, body %s; want 409 with code bad_order", body, rec.Code, rec.Body)
		}
	}
	if f.list[0].ID != second {
		t.Errorf("a refused order changed the list: %d first", f.list[0].ID)
	}
}

func TestRoutesFindTheirAccount(t *testing.T) {
	// A message in a mailbox of the second account is changed over that
	// account's connection, not the first one's.
	first, second := &fakeActions{}, &fakeActions{}
	db := &fakeStore{message: testMessage(), mailboxAccount: testAccountID + 1}
	env := testEnv{db: db, act: first}
	env.accounts = twoAccounts(env, second)

	rec := env.do(t, newRequest(http.MethodPatch, "/api/messages/5", `{"seen":true}`))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d; body %s", rec.Code, rec.Body)
	}
	if len(first.calls) != 0 || len(second.calls) != 1 {
		t.Errorf("first account did %v, second %v; want only the second", first.calls, second.calls)
	}

	// ?account= picks the account of a list.
	rec = env.do(t, newRequest(http.MethodGet, "/api/mailboxes?account=8", ""))
	if rec.Code != http.StatusOK || db.gotMailboxesFrom != testAccountID+1 {
		t.Errorf("status %d, listed account %d; want the second", rec.Code, db.gotMailboxesFrom)
	}
	for path, want := range map[string]int{
		"/api/mailboxes?account=99":  http.StatusNotFound,
		"/api/mailboxes?account=abc": http.StatusBadRequest,
		"/api/sync?account=99":       http.StatusNotFound,
	} {
		if rec := env.do(t, newRequest(http.MethodGet, path, "")); rec.Code != want {
			t.Errorf("GET %s: status = %d, want %d", path, rec.Code, want)
		}
	}

	// A mailbox of an account the server does not run is not found.
	db.mailboxAccount = 99
	rec = env.do(t, newRequest(http.MethodGet, "/api/messages/5", ""))
	if rec.Code != http.StatusNotFound {
		t.Errorf("message of an unknown account: status = %d, want 404", rec.Code)
	}
}

func TestUpdateAccount(t *testing.T) {
	db := &fakeStore{}
	env := testEnv{db: db}
	acct := env.account()
	env.accounts = &fakeAccounts{list: []*Account{acct}}

	rec := env.do(t, newRequest(http.MethodPatch, fmt.Sprintf("/api/accounts/%d", acct.ID), `{"save_sent":true}`))
	if rec.Code != http.StatusOK || !acct.SaveSent.Load() || !db.saveSent[acct.ID] {
		t.Fatalf("status %d, setting %v, stored %v; body %s", rec.Code, acct.SaveSent.Load(), db.saveSent, rec.Body)
	}
	if resp := decodeJSON[accountDTO](t, rec.Body.String()); !resp.SaveSent {
		t.Errorf("answer = %+v, want save_sent", resp)
	}
	for _, tt := range []struct {
		path, body string
		want       int
	}{
		{fmt.Sprintf("/api/accounts/%d", acct.ID), `{}`, http.StatusBadRequest},
		{"/api/accounts/999", `{"save_sent":false}`, http.StatusNotFound},
	} {
		if rec := env.do(t, newRequest(http.MethodPatch, tt.path, tt.body)); rec.Code != tt.want {
			t.Errorf("PATCH %s %s = %d, want %d", tt.path, tt.body, rec.Code, tt.want)
		}
	}
	if !acct.SaveSent.Load() {
		t.Error("a refused change changed the setting")
	}
}
