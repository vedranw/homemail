package api

import (
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/vedranw/homemail/internal/actions"
	"github.com/vedranw/homemail/internal/imap"
	"github.com/vedranw/homemail/internal/store"
)

func TestUpdateMessageFlags(t *testing.T) {
	tests := []struct {
		name      string
		body      string
		wantCalls []string
	}{
		{"mark read", `{"seen":true}`, []string{`SetFlag 5 \Seen true`}},
		{"mark unread", `{"seen":false}`, []string{`SetFlag 5 \Seen false`}},
		{"star", `{"starred":true}`, []string{`SetFlag 5 \Flagged true`}},
		{"both at once", `{"starred":false,"seen":true}`, []string{`SetFlag 5 \Seen true`, `SetFlag 5 \Flagged false`}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			act := &fakeActions{}

			rec := do(t, &fakeStore{message: testMessage()}, act, newRequest(http.MethodPatch, "/api/messages/5", tt.body))

			if rec.Code != http.StatusOK {
				t.Fatalf("status = %d; body %s", rec.Code, rec.Body)
			}
			if !slices.Equal(act.calls, tt.wantCalls) {
				t.Errorf("calls = %q, want %q", act.calls, tt.wantCalls)
			}
			if !act.closed {
				t.Error("the mail server connection was not closed")
			}
			// The answer is the message, as the UI shows it after the change.
			if got := decodeJSON[messageDTO](t, rec.Body.String()); got.ID != 5 || got.Subject != "Plan" {
				t.Errorf("answer = %+v, want message 5", got)
			}
		})
	}
}

func TestUpdateMessageErrors(t *testing.T) {
	otherAccount := &fakeStore{message: testMessage(), mailboxErr: store.ErrNotFound}

	tests := []struct {
		name       string
		path       string
		body       string
		db         *fakeStore
		act        *fakeActions
		wantStatus int
		wantError  string
		wantNoCall bool // the mail server must not even be asked
	}{
		{name: "nothing to change", path: "/api/messages/5", body: `{}`,
			wantStatus: 400, wantError: `nothing to change; send "seen" and/or "starred"`, wantNoCall: true},
		{name: "unknown message", path: "/api/messages/6", body: `{"seen":true}`,
			wantStatus: 404, wantError: "message not found", wantNoCall: true},
		{name: "message of another account", path: "/api/messages/5", body: `{"seen":true}`, db: otherAccount,
			wantStatus: 404, wantError: "message not found", wantNoCall: true},
		{name: "mail server unreachable", path: "/api/messages/5", body: `{"seen":true}`,
			act:        &fakeActions{connectErr: errors.New("dial tcp: i/o timeout")},
			wantStatus: 502, wantError: "cannot reach the mail server", wantNoCall: true},
		{name: "mailbox renumbered on the server", path: "/api/messages/5", body: `{"seen":true}`,
			act:        &fakeActions{setFlagErr: fmt.Errorf("message 5: %w", imap.ErrUIDValidityChanged)},
			wantStatus: 409, wantError: imap.ErrUIDValidityChanged.Error()},
		{name: "message deleted on the server", path: "/api/messages/5", body: `{"seen":true}`,
			act:        &fakeActions{setFlagErr: fmt.Errorf("message 5: %w", imap.ErrMessageGone)},
			wantStatus: 409, wantError: imap.ErrMessageGone.Error()},
		{name: "anything else", path: "/api/messages/5", body: `{"seen":true}`,
			act:        &fakeActions{setFlagErr: errors.New("imap store flags: connection reset")},
			wantStatus: 500, wantError: "internal error"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			db := tt.db
			if db == nil {
				db = &fakeStore{message: testMessage()}
			}
			act := tt.act
			if act == nil {
				act = &fakeActions{}
			}

			rec := do(t, db, act, newRequest(http.MethodPatch, tt.path, tt.body))

			if rec.Code != tt.wantStatus {
				t.Errorf("status = %d, want %d", rec.Code, tt.wantStatus)
			}
			if got := decodeJSON[errorResponse](t, rec.Body.String()).Error; got != tt.wantError {
				t.Errorf("error = %q, want %q", got, tt.wantError)
			}
			if tt.wantNoCall && len(act.calls) > 0 {
				t.Errorf("mail server was asked: %v", act.calls)
			}
		})
	}
}

func TestMoveMessage(t *testing.T) {
	act := &fakeActions{}

	rec := do(t, &fakeStore{message: testMessage()}, act,
		newRequest(http.MethodPost, "/api/messages/5/move", `{"mailbox":"[Gmail]/All Mail"}`))

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d; body %s", rec.Code, rec.Body)
	}
	if want := []string{"Move 5 [Gmail]/All Mail"}; !slices.Equal(act.calls, want) {
		t.Errorf("calls = %q, want %q", act.calls, want)
	}
	if got, want := rec.Body.String(), `{"id":5,"mailbox":"[Gmail]/All Mail"}`; got != want {
		t.Errorf("body = %s, want %s", got, want)
	}
	if !act.closed {
		t.Error("the mail server connection was not closed")
	}
}

func TestDeleteMessage(t *testing.T) {
	act := &fakeActions{trash: "[Gmail]/Trash"}

	rec := do(t, &fakeStore{message: testMessage()}, act, newRequest(http.MethodDelete, "/api/messages/5", ""))

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d; body %s", rec.Code, rec.Body)
	}
	if want := []string{"Delete 5"}; !slices.Equal(act.calls, want) {
		t.Errorf("calls = %q, want %q", act.calls, want)
	}
	if got, want := rec.Body.String(), `{"id":5,"mailbox":"[Gmail]/Trash"}`; got != want {
		t.Errorf("body = %s, want %s", got, want)
	}
}

func TestArchiveMessage(t *testing.T) {
	act := &fakeActions{}

	rec := do(t, &fakeStore{message: testMessage()}, act, newRequest(http.MethodPost, "/api/messages/5/archive", ""))

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d; body %s", rec.Code, rec.Body)
	}
	if want := []string{"Archive 5"}; !slices.Equal(act.calls, want) {
		t.Errorf("calls = %q, want %q", act.calls, want)
	}
	if got, want := rec.Body.String(), `{"id":5,"mailbox":"[Gmail]/All Mail"}`; got != want {
		t.Errorf("body = %s, want %s", got, want)
	}
}

func TestArchiveErrors(t *testing.T) {
	for err, code := range map[error]string{
		actions.ErrNotInInbox: `"not_in_inbox"`,
	} {
		rec := do(t, &fakeStore{message: testMessage()}, &fakeActions{moveErr: err}, newRequest(http.MethodPost, "/api/messages/5/archive", ""))
		if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), code) {
			t.Errorf("%v: status %d, body %s", err, rec.Code, rec.Body)
		}
	}
}

func TestMoveAndDeleteErrors(t *testing.T) {
	tests := []struct {
		name       string
		method     string
		path       string
		body       string
		act        *fakeActions
		db         *fakeStore
		wantStatus int
		wantError  string
		wantNoCall bool
	}{
		{name: "move without a mailbox", method: "POST", path: "/api/messages/5/move", body: `{"mailbox":"  "}`,
			wantStatus: 400, wantError: `say where to: send {"mailbox": "..."}`, wantNoCall: true},
		{name: "move, unknown message", method: "POST", path: "/api/messages/6/move", body: `{"mailbox":"Archive"}`,
			wantStatus: 404, wantError: "message not found", wantNoCall: true},
		{name: "move to a mailbox the server does not have", method: "POST", path: "/api/messages/5/move", body: `{"mailbox":"Arhiva"}`,
			act:        &fakeActions{moveErr: fmt.Errorf("%q: %w", "Arhiva", actions.ErrNoSuchMailbox)},
			wantStatus: 400, wantError: actions.ErrNoSuchMailbox.Error()},
		{name: "move where it already is", method: "POST", path: "/api/messages/5/move", body: `{"mailbox":"INBOX"}`,
			act:        &fakeActions{moveErr: fmt.Errorf("message 5, INBOX: %w", actions.ErrAlreadyThere)},
			wantStatus: 409, wantError: actions.ErrAlreadyThere.Error()},
		{name: "move, local copy behind the server", method: "POST", path: "/api/messages/5/move", body: `{"mailbox":"Archive"}`,
			act:        &fakeActions{moveErr: fmt.Errorf("message 5: %w", imap.ErrMessageGone)},
			wantStatus: 409, wantError: imap.ErrMessageGone.Error()},
		{name: "delete, unknown message", method: "DELETE", path: "/api/messages/6",
			wantStatus: 404, wantError: "message not found", wantNoCall: true},
		{name: "delete, message of another account", method: "DELETE", path: "/api/messages/5",
			db:         &fakeStore{message: testMessage(), mailboxErr: store.ErrNotFound},
			wantStatus: 404, wantError: "message not found", wantNoCall: true},
		{name: "delete without a Trash mailbox", method: "DELETE", path: "/api/messages/5",
			act:        &fakeActions{moveErr: actions.ErrNoTrash},
			wantStatus: 409, wantError: actions.ErrNoTrash.Error()},
		{name: "delete, mail server unreachable", method: "DELETE", path: "/api/messages/5",
			act:        &fakeActions{connectErr: errors.New("dial tcp: connection refused")},
			wantStatus: 502, wantError: "cannot reach the mail server", wantNoCall: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			db := tt.db
			if db == nil {
				db = &fakeStore{message: testMessage()}
			}
			act := tt.act
			if act == nil {
				act = &fakeActions{}
			}

			rec := do(t, db, act, newRequest(tt.method, tt.path, tt.body))

			if rec.Code != tt.wantStatus {
				t.Errorf("status = %d, want %d", rec.Code, tt.wantStatus)
			}
			if got := decodeJSON[errorResponse](t, rec.Body.String()).Error; got != tt.wantError {
				t.Errorf("error = %q, want %q", got, tt.wantError)
			}
			if tt.wantNoCall && len(act.calls) > 0 {
				t.Errorf("mail server was asked: %v", act.calls)
			}
		})
	}
}

func TestDeleteFromAnotherSiteIsRefused(t *testing.T) {
	act := &fakeActions{trash: "[Gmail]/Trash"}
	req := newRequest(http.MethodDelete, "/api/messages/5", "")
	req.Header.Set("Sec-Fetch-Site", "cross-site")

	rec := do(t, &fakeStore{message: testMessage()}, act, req)

	if rec.Code != http.StatusForbidden || len(act.calls) > 0 {
		t.Errorf("status = %d, calls = %v, want 403 and nothing deleted", rec.Code, act.calls)
	}
}

func TestListServerMailboxes(t *testing.T) {
	act := &fakeActions{mailboxes: []imap.MailboxInfo{
		{Name: "INBOX", Attrs: []string{`\HasNoChildren`}},
		{Name: "[Gmail]", Attrs: []string{`\HasChildren`, `\Noselect`}},
		{Name: "[Gmail]/All Mail", Attrs: []string{`\All`, `\HasNoChildren`}},
		{Name: "[Gmail]/Trash", Attrs: []string{`\HasNoChildren`, `\TRASH`}}, // attributes are case-insensitive
		{Name: "Travel"},
	}}

	rec := do(t, &fakeStore{}, act, newRequest(http.MethodGet, "/api/server/mailboxes", ""))

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d; body %s", rec.Code, rec.Body)
	}
	want := `{"mailboxes":[` +
		`{"name":"INBOX","role":"inbox","selectable":true},` +
		`{"name":"[Gmail]","role":"","selectable":false},` +
		`{"name":"[Gmail]/All Mail","role":"all","selectable":true},` +
		`{"name":"[Gmail]/Trash","role":"trash","selectable":true},` +
		`{"name":"Travel","role":"","selectable":true}]}`
	if got := rec.Body.String(); got != want {
		t.Errorf("body =\n%s\nwant\n%s", got, want)
	}
	if !act.closed {
		t.Error("the mail server connection was not closed")
	}
}

func TestListServerMailboxesErrors(t *testing.T) {
	tests := []struct {
		name       string
		act        *fakeActions
		wantStatus int
		wantError  string
	}{
		{"mail server unreachable", &fakeActions{connectErr: errors.New("dial tcp: i/o timeout")}, 502, "cannot reach the mail server"},
		{"listing fails", &fakeActions{listErr: errors.New("imap list: connection reset")}, 500, "internal error"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rec := do(t, &fakeStore{}, tt.act, newRequest(http.MethodGet, "/api/server/mailboxes", ""))

			if rec.Code != tt.wantStatus {
				t.Errorf("status = %d, want %d", rec.Code, tt.wantStatus)
			}
			if got := decodeJSON[errorResponse](t, rec.Body.String()).Error; got != tt.wantError {
				t.Errorf("error = %q, want %q", got, tt.wantError)
			}
		})
	}
}

func TestDeleteForever(t *testing.T) {
	tests := []struct {
		name string
		err  error
		want int
	}{
		{"in trash", nil, http.StatusNoContent},
		{"elsewhere", fmt.Errorf("message 5: %w", actions.ErrNotTrash), http.StatusConflict},
		{"gone on the server", fmt.Errorf("message 5: %w", imap.ErrMessageGone), http.StatusConflict},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			act := &fakeActions{moveErr: tt.err}
			rec := do(t, &fakeStore{message: testMessage()}, act, newRequest(http.MethodDelete, "/api/messages/5?forever=1", ""))
			if rec.Code != tt.want {
				t.Fatalf("status = %d, want %d; body %s", rec.Code, tt.want, rec.Body)
			}
			if len(act.calls) != 1 || act.calls[0] != "DeleteForever 5" {
				t.Errorf("calls = %v, want DeleteForever 5", act.calls)
			}
		})
	}
	// Without forever it still moves to Trash.
	act := &fakeActions{trash: "Trash"}
	do(t, &fakeStore{message: testMessage()}, act, newRequest(http.MethodDelete, "/api/messages/5?forever=0", ""))
	if len(act.calls) != 1 || act.calls[0] != "Delete 5" {
		t.Errorf("forever=0: calls = %v, want Delete 5", act.calls)
	}
	if rec := do(t, &fakeStore{message: testMessage()}, &fakeActions{}, newRequest(http.MethodDelete, "/api/messages/5?forever=yes", "")); rec.Code != http.StatusBadRequest {
		t.Errorf("forever=yes: status = %d, want 400", rec.Code)
	}
}

func TestEmptyMailbox(t *testing.T) {
	act := &fakeActions{}
	rec := do(t, &fakeStore{}, act, newRequest(http.MethodPost, "/api/mailboxes/9/empty", ""))
	if rec.Code != http.StatusOK || rec.Body.String() != `{"deleted":3}` {
		t.Fatalf("status %d, body %s", rec.Code, rec.Body)
	}
	if len(act.calls) != 1 || act.calls[0] != "Empty 9" {
		t.Errorf("calls = %v", act.calls)
	}

	act = &fakeActions{moveErr: actions.ErrNotTrash}
	if rec := do(t, &fakeStore{}, act, newRequest(http.MethodPost, "/api/mailboxes/9/empty", "")); rec.Code != http.StatusConflict {
		t.Errorf("not trash: status %d, want 409", rec.Code)
	}
	if rec := do(t, &fakeStore{mailboxErr: store.ErrNotFound}, &fakeActions{}, newRequest(http.MethodPost, "/api/mailboxes/9/empty", "")); rec.Code != http.StatusNotFound {
		t.Errorf("unknown mailbox: status %d, want 404", rec.Code)
	}
}
