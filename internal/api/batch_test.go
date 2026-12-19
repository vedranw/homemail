package api

import (
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/vedranw/homemail/internal/actions"
	"github.com/vedranw/homemail/internal/imap"
)

func TestBatchActions(t *testing.T) {
	for _, tc := range []struct {
		body string
		want string // the call
	}{
		{`{"ids":[5,6],"action":"read"}`, `SetFlagOf \Seen true [5 6]`},
		{`{"ids":[5,6],"action":"unread"}`, `SetFlagOf \Seen false [5 6]`},
		{`{"ids":[5,6],"action":"star"}`, `SetFlagOf \Flagged true [5 6]`},
		{`{"ids":[5,6],"action":"unstar"}`, `SetFlagOf \Flagged false [5 6]`},
		{`{"ids":[5,6],"action":"move","mailbox":"Archive"}`, `MoveOf Archive [5 6]`},
		{`{"ids":[5,6],"action":"delete"}`, `DeleteOf [5 6]`},
		{`{"ids":[5,6],"action":"delete_forever"}`, `DeleteForeverOf [5 6]`},
		{`{"ids":[5,6,5],"action":"spam"}`, `SpamOf [5 6]`}, // each once
		{`{"ids":[5,6],"action":"archive"}`, `ArchiveOf [5 6]`},
		{`{"ids":[5,6],"action":"labels","add":[12],"remove":[15]}`, `ChangeLabelsOf +[12] -[15] [5 6]`},
	} {
		db := &fakeStore{message: testMessage(), batchIDs: []int64{6}}
		act := &fakeActions{}
		rec := do(t, db, act, newRequest(http.MethodPost, "/api/messages/batch", tc.body))
		if rec.Code != http.StatusOK {
			t.Errorf("%s: status %d, body %s", tc.body, rec.Code, rec.Body)
			continue
		}
		if !slices.Equal(act.calls, []string{tc.want}) {
			t.Errorf("%s: calls %q, want %q", tc.body, act.calls, tc.want)
		}
		if !act.closed {
			t.Errorf("%s: the connection was not closed", tc.body)
		}
	}
}

func TestBatchAnswer(t *testing.T) {
	// 5 is changed, 6 gone from the server, 7 another user's, 8 unknown.
	db := &fakeStore{message: testMessage(), batchIDs: []int64{6}, otherAccount: map[int64]int64{7: 99}}
	act := &fakeActions{batchFail: []int64{6}, labelErr: imap.ErrMessageGone,
		change: actions.LabelChange{Labels: []int64{}, Gone: true}}

	rec := do(t, db, act, newRequest(http.MethodPost, "/api/messages/batch", `{"ids":[8,5,6,7],"action":"labels","remove":[12]}`))
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d, body %s", rec.Code, rec.Body)
	}
	want := `{"done":[{"id":5,"labels":[],"gone":true}],"failed":[` +
		`{"id":8,"code":"message_not_found","error":"message not found"},` +
		`{"id":6,"code":"message_gone","error":"` + imap.ErrMessageGone.Error() + `"},` +
		`{"id":7,"code":"message_not_found","error":"message not found"}]}`
	if got := rec.Body.String(); got != want {
		t.Errorf("body =\n%s\nwant\n%s", got, want)
	}
	// Another user's message never reaches the mail server.
	if want := []string{"ChangeLabelsOf +[] -[12] [5 6]"}; !slices.Equal(act.calls, want) {
		t.Errorf("calls %q, want %q", act.calls, want)
	}

	// Flags answer just the ids.
	rec = do(t, db, &fakeActions{}, newRequest(http.MethodPost, "/api/messages/batch", `{"ids":[5],"action":"read"}`))
	if want := `{"done":[{"id":5}],"failed":[]}`; rec.Body.String() != want {
		t.Errorf("read: body %s, want %s", rec.Body, want)
	}
}

func TestBatchCannotConnect(t *testing.T) {
	db := &fakeStore{message: testMessage()}
	rec := do(t, db, &fakeActions{connectErr: errors.New("refused")}, newRequest(http.MethodPost, "/api/messages/batch", `{"ids":[5],"action":"star"}`))
	var resp batchResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if rec.Code != http.StatusOK || len(resp.Failed) != 1 || resp.Failed[0].Code != "mail_server_unreachable" {
		t.Errorf("status %d, body %s; want 5 failed, the server unreachable", rec.Code, rec.Body)
	}
}

func TestBatchRefused(t *testing.T) {
	for _, body := range []string{
		`{}`,
		`{"ids":[],"action":"read"}`,
		`{"ids":[0],"action":"read"}`,
		`{"ids":[5],"action":"explode"}`,
		`{"ids":[5],"action":"move"}`,
		`{"ids":[5],"action":"labels"}`,
		`{"ids":[5],"action":"labels","add":[12],"remove":[12]}`,
		`{"ids":[` + strings.Repeat("5,", maxBatch) + `6],"action":"read"}`,
	} {
		act := &fakeActions{}
		rec := do(t, &fakeStore{message: testMessage()}, act, newRequest(http.MethodPost, "/api/messages/batch", body))
		if rec.Code != http.StatusBadRequest {
			t.Errorf("%.60s: status %d, want 400", body, rec.Code)
		}
		if len(act.calls) > 0 {
			t.Errorf("%.60s: called %q", body, act.calls)
		}
	}
}
