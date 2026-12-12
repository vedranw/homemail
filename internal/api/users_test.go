package api

import (
	"encoding/json"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/vedranw/homemail/internal/auth"
	"github.com/vedranw/homemail/internal/store"
)

// john is a user who is not an admin, id 5.
var john = store.User{ID: 5, Username: "john"}

// loginAs gives u a session in db and returns a request made with it.
func loginAs(db *fakeStore, u store.User, token string) func(method, path, body string) *http.Request {
	if db.users == nil {
		db.users = map[string]store.User{}
	}
	if _, ok := db.users[u.Username]; !ok {
		db.users[u.Username] = u
	}
	if db.sessions == nil {
		db.sessions = map[string]store.Session{}
	}
	db.sessions[string(auth.HashToken(token))] = store.Session{UserID: u.ID, Username: u.Username,
		IsAdmin: u.IsAdmin, MustChangePassword: u.MustChangePassword, ExpiresAt: time.Now().Add(time.Hour)}
	return func(method, path, body string) *http.Request {
		req := newAnonymousRequest(method, path, body)
		req.AddCookie(&http.Cookie{Name: sessionCookie, Value: token})
		return req
	}
}

// errorCode is the code of an error answer.
func errorCode(t *testing.T, body string) string {
	t.Helper()
	var e struct {
		Code string `json:"code"`
	}
	if err := json.Unmarshal([]byte(body), &e); err != nil {
		t.Fatalf("not JSON: %s", body)
	}
	return e.Code
}

// A user sees only their own accounts; another user's are not there for
// them at all. An account that belongs to nobody yet is the admin's.
func TestAccountsOfOthersAreHidden(t *testing.T) {
	db := &fakeStore{}
	johns := &Account{ID: 20, Email: "john@example.com", Owner: john.ID, Sync: &fakeRunner{}}
	testers := &Account{ID: 21, Email: "tester@example.com", Owner: testUser.ID, Sync: &fakeRunner{}}
	nobodys := &Account{ID: 22, Email: "env@example.com", Sync: &fakeRunner{}}
	accts := &fakeAccounts{list: []*Account{testers, johns, nobodys}}
	env := testEnv{db: db, accounts: accts}
	asJohn := loginAs(db, john, "john-token")

	ids := func(req *http.Request) []int64 {
		t.Helper()
		rec := env.do(t, req)
		var resp accountsResponse
		if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil || rec.Code != http.StatusOK {
			t.Fatalf("GET /api/accounts: %d %s", rec.Code, rec.Body)
		}
		var list []int64
		for _, a := range resp.Accounts {
			list = append(list, a.ID)
		}
		return list
	}
	if got := ids(asJohn(http.MethodGet, "/api/accounts", "")); len(got) != 1 || got[0] != 20 {
		t.Errorf("john's accounts = %v, want [20]", got)
	}
	if got := ids(newRequest(http.MethodGet, "/api/accounts", "")); len(got) != 2 || got[0] != 21 || got[1] != 22 {
		t.Errorf("the admin's accounts = %v, want [21 22]", got)
	}

	// The tester's account, by every way in.
	for _, tc := range []struct {
		method, path, body, code string
	}{
		{http.MethodGet, "/api/mailboxes?account=21", "", "account_not_found"},
		{http.MethodGet, "/api/sync?account=21", "", "account_not_found"},
		{http.MethodGet, "/api/mailboxes/3/messages", "", "mailbox_not_found"},
		{http.MethodGet, "/api/messages/9", "", "message_not_found"},
		{http.MethodDelete, "/api/accounts/21", "", "account_not_found"},
		{http.MethodDelete, "/api/accounts/99", "", "account_not_found"}, // stored, not running: admins only
	} {
		db.mailboxAccount = 21
		db.message = &store.StoredMessage{MessageSummary: store.MessageSummary{ID: 9}, MailboxID: 3}
		rec := env.do(t, asJohn(tc.method, tc.path, tc.body))
		if rec.Code != http.StatusNotFound || errorCode(t, rec.Body.String()) != tc.code {
			t.Errorf("%s %s as john: %d %s, want 404 %s", tc.method, tc.path, rec.Code, rec.Body, tc.code)
		}
	}
	if accts.removed != 0 {
		t.Errorf("account %d removed", accts.removed)
	}

	// Without ?account=, john's first is meant, not the first of all.
	env.do(t, asJohn(http.MethodGet, "/api/mailboxes", ""))
	if db.gotMailboxesFrom != 20 {
		t.Errorf("mailboxes of account %d, want john's 20", db.gotMailboxesFrom)
	}
	// Search looks in his accounts only.
	env.do(t, asJohn(http.MethodGet, "/api/search?q=lunch", ""))
	if len(db.gotSearchIn) != 1 || db.gotSearchIn[0] != 20 {
		t.Errorf("searched in %v, want [20]", db.gotSearchIn)
	}

	// He orders his own accounts; the others keep their places.
	rec := env.do(t, asJohn(http.MethodPut, "/api/accounts/order", `{"ids":[20]}`))
	if rec.Code != http.StatusOK || accts.list[0] != testers || accts.list[1] != johns {
		t.Errorf("order: %d %s", rec.Code, rec.Body)
	}
	rec = env.do(t, asJohn(http.MethodPut, "/api/accounts/order", `{"ids":[21,20]}`))
	if rec.Code != http.StatusConflict {
		t.Errorf("ordering another's account: %d, want 409", rec.Code)
	}

	// An account he adds is his.
	env.do(t, asJohn(http.MethodPost, "/api/accounts", `{"email":"john@work.example","password":"x"}`))
	if accts.added.Owner != john.ID {
		t.Errorf("added account's owner = %d, want john", accts.added.Owner)
	}
}

// A login with a temporary password may do nothing but choose a new one.
func TestTemporaryPassword(t *testing.T) {
	temporary := "k7qm-x2rf-9tpw-h4nd"
	hash, err := auth.HashPassword(temporary)
	if err != nil {
		t.Fatal(err)
	}
	db := &fakeStore{}
	newUser := store.User{ID: 6, Username: "ann", PasswordHash: hash, MustChangePassword: true}
	asAnn := loginAs(db, newUser, "ann-token")
	loginAs(db, newUser, "ann-phone")
	env := testEnv{db: db}

	rec := env.do(t, asAnn(http.MethodGet, "/api/accounts", ""))
	if rec.Code != http.StatusForbidden || errorCode(t, rec.Body.String()) != "password_change_required" {
		t.Errorf("GET /api/accounts: %d %s, want 403 password_change_required", rec.Code, rec.Body)
	}
	rec = env.do(t, asAnn(http.MethodGet, "/api/me", ""))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"must_change_password":true`) {
		t.Errorf("GET /api/me: %d %s", rec.Code, rec.Body)
	}

	for _, tc := range []struct{ body, code string }{
		{`{"new":"short"}`, "password_too_short"},
		{`{"new":"` + temporary + `"}`, "same_password"},
	} {
		rec := env.do(t, asAnn(http.MethodPut, "/api/me/password", tc.body))
		if rec.Code != http.StatusBadRequest || errorCode(t, rec.Body.String()) != tc.code {
			t.Errorf("PUT %s: %d %s, want 400 %s", tc.body, rec.Code, rec.Body, tc.code)
		}
	}
	// No current password needed: she typed the temporary one just now.
	rec = env.do(t, asAnn(http.MethodPut, "/api/me/password", `{"new":"my own password"}`))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"must_change_password":false`) {
		t.Fatalf("PUT /api/me/password: %d %s", rec.Code, rec.Body)
	}
	if ok, _ := auth.CheckPassword("my own password", db.users["ann"].PasswordHash); !ok {
		t.Error("the new password is not stored")
	}
	if _, ok := db.sessions[string(auth.HashToken("ann-phone"))]; ok {
		t.Error("her other login goes on")
	}
	if rec := env.do(t, asAnn(http.MethodGet, "/api/accounts", "")); rec.Code != http.StatusOK {
		t.Errorf("GET /api/accounts after the change: %d %s", rec.Code, rec.Body)
	}
}

// A password of one's own is changed only with it.
func TestChangePassword(t *testing.T) {
	hash, err := auth.HashPassword("the old password")
	if err != nil {
		t.Fatal(err)
	}
	db := &fakeStore{}
	u := john
	u.PasswordHash = hash
	asJohn := loginAs(db, u, "john-token")
	env := testEnv{db: db}

	rec := env.do(t, asJohn(http.MethodPut, "/api/me/password", `{"current":"wrong guess","new":"a new password"}`))
	if rec.Code != http.StatusForbidden || errorCode(t, rec.Body.String()) != "wrong_password" {
		t.Errorf("wrong current: %d %s, want 403 wrong_password", rec.Code, rec.Body)
	}
	rec = env.do(t, asJohn(http.MethodPut, "/api/me/password", `{"current":"the old password","new":"a new password"}`))
	if rec.Code != http.StatusOK {
		t.Errorf("right current: %d %s", rec.Code, rec.Body)
	}
	if ok, _ := auth.CheckPassword("a new password", db.users["john"].PasswordHash); !ok {
		t.Error("the new password is not stored")
	}
}

func TestManageUsersAPI(t *testing.T) {
	db := &fakeStore{users: map[string]store.User{testUser.Username: testUser}}
	johns := &Account{ID: 20, Owner: john.ID, Sync: &fakeRunner{}}
	accts := &fakeAccounts{list: []*Account{johns}}
	env := testEnv{db: db, accounts: accts}

	// Not for someone who is not an admin.
	asJohn := loginAs(db, john, "john-token")
	for _, req := range []*http.Request{
		asJohn(http.MethodGet, "/api/users", ""),
		asJohn(http.MethodPost, "/api/users", `{"username":"eve"}`),
		asJohn(http.MethodDelete, "/api/users/1", ""),
	} {
		rec := env.do(t, req)
		if rec.Code != http.StatusForbidden || errorCode(t, rec.Body.String()) != "not_admin" {
			t.Errorf("%s %s as john: %d %s, want 403 not_admin", req.Method, req.URL, rec.Code, rec.Body)
		}
	}

	// The admin adds a user, and gets a temporary password for them once.
	rec := env.do(t, newRequest(http.MethodPost, "/api/users", `{"username":" Ann "}`))
	var made temporaryPasswordResponse
	if rec.Code != http.StatusCreated || json.Unmarshal(rec.Body.Bytes(), &made) != nil {
		t.Fatalf("POST /api/users: %d %s", rec.Code, rec.Body)
	}
	if made.User.Username != "ann" || !made.User.MustChangePassword || made.User.Admin {
		t.Errorf("new user = %+v", made.User)
	}
	shape := regexp.MustCompile(`^[a-z2-9]{4}(-[a-z2-9]{4}){3}$`)
	if !shape.MatchString(made.Password) {
		t.Errorf("password = %q, want xxxx-xxxx-xxxx-xxxx", made.Password)
	}
	if ok, _ := auth.CheckPassword(made.Password, db.users["ann"].PasswordHash); !ok {
		t.Error("the stored hash is not of the password given")
	}
	for _, tc := range []struct {
		body   string
		status int
		code   string
	}{
		{`{"username":"ANN"}`, http.StatusConflict, "user_exists_already"},
		{`{"username":"no spaces please"}`, http.StatusBadRequest, "bad_username"},
	} {
		rec := env.do(t, newRequest(http.MethodPost, "/api/users", tc.body))
		if rec.Code != tc.status || errorCode(t, rec.Body.String()) != tc.code {
			t.Errorf("POST %s: %d %s, want %d %s", tc.body, rec.Code, rec.Body, tc.status, tc.code)
		}
	}

	rec = env.do(t, newRequest(http.MethodGet, "/api/users", ""))
	var list usersResponse
	if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &list) != nil || len(list.Users) != 3 {
		t.Errorf("GET /api/users: %d %s", rec.Code, rec.Body)
	}
	if strings.Contains(rec.Body.String(), "hash") {
		t.Errorf("the list shows password hashes: %s", rec.Body)
	}

	// John forgot his password.
	rec = env.do(t, newRequest(http.MethodPost, "/api/users/5/password", ""))
	var reset temporaryPasswordResponse
	if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &reset) != nil || !shape.MatchString(reset.Password) {
		t.Fatalf("reset: %d %s", rec.Code, rec.Body)
	}
	if u := db.users["john"]; !u.MustChangePassword {
		t.Error("john need not change the reset password")
	}
	if _, ok := db.sessions[string(auth.HashToken("john-token"))]; ok {
		t.Error("john is still logged in after the reset")
	}

	// Not for the admin's own user, nor for nobody.
	for _, tc := range []struct {
		method, path string
		status       int
		code         string
	}{
		{http.MethodPost, "/api/users/1/password", http.StatusConflict, "own_user"},
		{http.MethodDelete, "/api/users/1", http.StatusConflict, "own_user"},
		{http.MethodDelete, "/api/users/99", http.StatusNotFound, "user_not_found"},
	} {
		rec := env.do(t, newRequest(tc.method, tc.path, ""))
		if rec.Code != tc.status || errorCode(t, rec.Body.String()) != tc.code {
			t.Errorf("%s %s: %d %s, want %d %s", tc.method, tc.path, rec.Code, rec.Body, tc.status, tc.code)
		}
	}

	// John goes, and his account stops first.
	rec = env.do(t, newRequest(http.MethodDelete, "/api/users/"+strconv.FormatInt(john.ID, 10), ""))
	if rec.Code != http.StatusNoContent {
		t.Fatalf("DELETE: %d %s", rec.Code, rec.Body)
	}
	if accts.removed != johns.ID || len(db.deletedUsers) != 1 || db.deletedUsers[0] != john.ID {
		t.Errorf("removed account %d, deleted users %v", accts.removed, db.deletedUsers)
	}
}
