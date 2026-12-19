package api

import (
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/vedranw/homemail/internal/actions"
	"github.com/vedranw/homemail/internal/store"
)

func TestCreateLabel(t *testing.T) {
	db := &fakeStore{mailboxes: []store.MailboxStats{
		{Mailbox: store.Mailbox{ID: 50, AccountID: testAccountID, Name: "Travel", Color: "teal"}},
	}}
	act := &fakeActions{}
	rec := do(t, db, act, newRequest(http.MethodPost, "/api/mailboxes", `{"name":"Travel","color":"teal"}`))
	if rec.Code != http.StatusCreated {
		t.Fatalf("status %d, body %s", rec.Code, rec.Body)
	}
	var got mailboxDTO
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if got.ID != 50 || got.Name != "Travel" || got.Color != "teal" || got.Role != "" {
		t.Errorf("label = %+v", got)
	}
	if want := []string{"CreateLabel Travel"}; !slices.Equal(act.calls, want) {
		t.Errorf("calls = %q, want %q", act.calls, want)
	}
	if db.colors[50] != "teal" {
		t.Errorf("colours = %v, want 50 teal", db.colors)
	}
}

func TestCreateLabelRefused(t *testing.T) {
	for _, tc := range []struct {
		about string
		body  string
		err   error
		want  int
	}{
		{"no name", `{"color":"red"}`, nil, http.StatusBadRequest},
		{"unknown colour", `{"name":"Travel","color":"chartreuse"}`, nil, http.StatusBadRequest},
		{"invalid name", `{"name":""}`, actions.ErrInvalidLabel, http.StatusBadRequest},
		{"taken", `{"name":"Work"}`, actions.ErrLabelExists, http.StatusConflict},
	} {
		act := &fakeActions{labelErr: tc.err}
		db := &fakeStore{}
		rec := do(t, db, act, newRequest(http.MethodPost, "/api/mailboxes", tc.body))
		if rec.Code != tc.want {
			t.Errorf("%s: status %d, want %d; body %s", tc.about, rec.Code, tc.want, rec.Body)
		}
		if len(db.colors) > 0 {
			t.Errorf("%s: coloured anyway: %v", tc.about, db.colors)
		}
	}
}

func TestRenameAndColorLabel(t *testing.T) {
	db := &fakeStore{mailboxes: []store.MailboxStats{
		{Mailbox: store.Mailbox{ID: 9, AccountID: testAccountID, Name: "Jobs", Color: "red"}, Total: 4},
	}}
	act := &fakeActions{}
	rec := do(t, db, act, newRequest(http.MethodPatch, "/api/mailboxes/9", `{"name":"Jobs","color":"red"}`))
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d, body %s", rec.Code, rec.Body)
	}
	var got mailboxDTO
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if got.Name != "Jobs" || got.Color != "red" || got.Total != 4 {
		t.Errorf("label = %+v", got)
	}
	if want := []string{"RenameLabel 9 Jobs"}; !slices.Equal(act.calls, want) {
		t.Errorf("calls = %q, want %q", act.calls, want)
	}
	if db.colors[9] != "red" {
		t.Errorf("colours = %v, want 9 red", db.colors)
	}
}

// A colour alone is kept here: the mail server is not asked.
func TestColorLabelNeedsNoMailServer(t *testing.T) {
	db := &fakeStore{}
	act := &fakeActions{connectErr: errors.New("unreachable")}
	rec := do(t, db, act, newRequest(http.MethodPatch, "/api/mailboxes/9", `{"color":""}`))
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d, body %s", rec.Code, rec.Body)
	}
	if len(act.calls) > 0 {
		t.Errorf("asked the server: %q", act.calls)
	}
	if c, ok := db.colors[9]; !ok || c != "" {
		t.Errorf("colours = %v, want 9 without one", db.colors)
	}
}

func TestUpdateLabelRefused(t *testing.T) {
	for _, tc := range []struct {
		about string
		db    *fakeStore
		body  string
		err   error
		want  int
	}{
		{"nothing to change", &fakeStore{}, `{}`, nil, http.StatusBadRequest},
		{"unknown colour", &fakeStore{}, `{"color":"chartreuse"}`, nil, http.StatusBadRequest},
		{"the inbox", &fakeStore{mailRole: "inbox"}, `{"color":"red"}`, nil, http.StatusConflict},
		{"unknown mailbox", &fakeStore{mailboxErr: store.ErrNotFound}, `{"color":"red"}`, nil, http.StatusNotFound},
		{"another account's", &fakeStore{mailboxAccount: testAccountID + 1}, `{"color":"red"}`, nil, http.StatusNotFound},
		{"taken", &fakeStore{}, `{"name":"Work"}`, actions.ErrLabelExists, http.StatusConflict},
		{"gone from the server", &fakeStore{}, `{"name":"Work"}`, actions.ErrNoSuchMailbox, http.StatusBadRequest},
	} {
		act := &fakeActions{labelErr: tc.err}
		rec := do(t, tc.db, act, newRequest(http.MethodPatch, "/api/mailboxes/9", tc.body))
		if rec.Code != tc.want {
			t.Errorf("%s: status %d, want %d; body %s", tc.about, rec.Code, tc.want, rec.Body)
		}
		if len(tc.db.colors) > 0 {
			t.Errorf("%s: coloured anyway: %v", tc.about, tc.db.colors)
		}
	}
}

func TestDeleteLabel(t *testing.T) {
	act := &fakeActions{}
	rec := do(t, &fakeStore{}, act, newRequest(http.MethodDelete, "/api/mailboxes/9", ""))
	if rec.Code != http.StatusNoContent {
		t.Fatalf("status %d, body %s", rec.Code, rec.Body)
	}
	if want := []string{"DeleteLabel 9"}; !slices.Equal(act.calls, want) {
		t.Errorf("calls = %q, want %q", act.calls, want)
	}

	for _, tc := range []struct {
		err  error
		want int
	}{
		{actions.ErrHasSublabels, http.StatusConflict},
		{actions.ErrNotLabel, http.StatusConflict},
	} {
		rec := do(t, &fakeStore{}, &fakeActions{labelErr: tc.err}, newRequest(http.MethodDelete, "/api/mailboxes/9", ""))
		if rec.Code != tc.want {
			t.Errorf("%v: status %d, want %d", tc.err, rec.Code, tc.want)
		}
	}
}

func TestChangeLabels(t *testing.T) {
	db := &fakeStore{message: testMessage()}
	act := &fakeActions{change: actions.LabelChange{Labels: []int64{12, 15}, Gone: true}}

	rec := do(t, db, act, newRequest(http.MethodPatch, "/api/messages/5/labels", `{"add":[12],"remove":[20]}`))
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d, body %s", rec.Code, rec.Body)
	}
	if want := `{"labels":[12,15],"gone":true}`; rec.Body.String() != want {
		t.Errorf("body = %s, want %s", rec.Body, want)
	}
	if want := []string{"ChangeLabels 5 +[12] -[20]"}; !slices.Equal(act.calls, want) {
		t.Errorf("calls = %q, want %q", act.calls, want)
	}
	if !act.closed {
		t.Error("the connection was not closed")
	}
}

func TestChangeLabelsRefused(t *testing.T) {
	for _, tc := range []struct {
		about string
		body  string
		err   error
		want  int
	}{
		{"nothing", `{}`, nil, http.StatusBadRequest},
		{"empty lists", `{"add":[],"remove":[]}`, nil, http.StatusBadRequest},
		{"both", `{"add":[12],"remove":[12]}`, nil, http.StatusBadRequest},
		{"not a list", `{"add":12}`, nil, http.StatusBadRequest},
		{"Spam", `{"add":[3]}`, actions.ErrNotLabel, http.StatusConflict},
		{"unknown label", `{"add":[99]}`, actions.ErrNoSuchMailbox, http.StatusBadRequest},
		{"the only copy", `{"remove":[12]}`, actions.ErrLastCopy, http.StatusConflict},
	} {
		act := &fakeActions{labelErr: tc.err}
		rec := do(t, &fakeStore{message: testMessage()}, act, newRequest(http.MethodPatch, "/api/messages/5/labels", tc.body))
		if rec.Code != tc.want {
			t.Errorf("%s: status %d, want %d; body %s", tc.about, rec.Code, tc.want, rec.Body)
		}
		if tc.err == nil && len(act.calls) > 0 {
			t.Errorf("%s: called %q though the request was refused", tc.about, act.calls)
		}
	}

	many := `{"add":[` + strings.Repeat("1,", maxLabelChanges) + `1]}`
	if rec := do(t, &fakeStore{message: testMessage()}, &fakeActions{}, newRequest(http.MethodPatch, "/api/messages/5/labels", many)); rec.Code != http.StatusBadRequest {
		t.Errorf("too many: status %d, want 400", rec.Code)
	}
	// Another user's message, or none: 404, as for every message route.
	if rec := do(t, &fakeStore{}, &fakeActions{}, newRequest(http.MethodPatch, "/api/messages/5/labels", `{"add":[12]}`)); rec.Code != http.StatusNotFound {
		t.Errorf("unknown message: status %d, want 404", rec.Code)
	}
}
