package api

import (
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/vedranw/homemail/internal/mail"
	"github.com/vedranw/homemail/internal/store"
)

// summaries returns n messages with ids n..1, as the store would list them.
func summaries(n int) []store.MessageSummary {
	list := make([]store.MessageSummary, 0, n)
	for id := n; id >= 1; id-- {
		list = append(list, store.MessageSummary{
			ID:     int64(id),
			SentAt: time.Date(2026, 11, id, 12, 0, 0, 0, time.UTC),
		})
	}
	return list
}

func TestListMessagesJSON(t *testing.T) {
	db := &fakeStore{messages: []store.MessageSummary{
		{
			ID:             9,
			UID:            1234,
			From:           mail.Address{Name: "Jane", Email: "jane@example.com"},
			To:             []mail.Address{{Name: "John", Email: "john@example.com"}},
			Subject:        "Hello",
			SentAt:         time.Date(2026, 11, 5, 21, 30, 0, 0, time.FixedZone("CET", 3600)),
			Flags:          []string{`\Seen`, `\Flagged`, `$Forwarded`},
			HasAttachments: true,
		},
		{ID: 8, From: mail.Address{Email: "no-date@example.com"}},
	}}

	rec := serve(t, db, http.MethodGet, "/api/mailboxes/1/messages")

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d; body %s", rec.Code, http.StatusOK, rec.Body)
	}
	// Times in UTC, flags as booleans, no uid, null for a missing date and for
	// the next cursor of the last page; the end cursor is still there.
	want := `{"messages":[` +
		`{"id":9,"from":{"name":"Jane","email":"jane@example.com"},"to":[{"name":"John","email":"john@example.com"}],"outgoing":false,"subject":"Hello",` +
		`"sent_at":"2026-11-05T20:30:00Z","seen":true,"starred":true,"has_attachments":true,"read_receipt":false,"labels":[]},` +
		`{"id":8,"from":{"name":"","email":"no-date@example.com"},"to":[],"outgoing":false,"subject":"",` +
		`"sent_at":null,"seen":false,"starred":false,"has_attachments":false,"read_receipt":false,"labels":[]}],` +
		`"next_cursor":null,"end_cursor":"` + encodeCursor(store.Cursor{ID: 8}) + `"}`
	if got := rec.Body.String(); got != want {
		t.Errorf("body =\n%s\nwant\n%s", got, want)
	}
	if db.gotMailboxID == 0 {
		t.Error("the mailbox was not looked up, so its account was not checked")
	}
}

func TestListArchived(t *testing.T) {
	db := &fakeStore{mailRole: "all", messages: []store.MessageSummary{{ID: 1, Subject: "Old"}}}
	rec := serve(t, db, http.MethodGet, "/api/mailboxes/3/messages?archived=1")
	if rec.Code != http.StatusOK || !db.gotArchived || !strings.Contains(rec.Body.String(), `"Old"`) {
		t.Errorf("status %d, archived %v; body %s", rec.Code, db.gotArchived, rec.Body)
	}

	db = &fakeStore{mailRole: "all"}
	if rec := serve(t, db, http.MethodGet, "/api/mailboxes/3/messages"); rec.Code != http.StatusOK || db.gotArchived {
		t.Errorf("without archived: status %d, archived %v", rec.Code, db.gotArchived)
	}
	for _, tt := range []struct{ role, query string }{{"inbox", "archived=1"}, {"all", "archived=maybe"}} {
		db := &fakeStore{mailRole: tt.role}
		if rec := serve(t, db, http.MethodGet, "/api/mailboxes/3/messages?"+tt.query); rec.Code != http.StatusBadRequest || db.gotArchived {
			t.Errorf("%s ?%s: status %d, want 400", tt.role, tt.query, rec.Code)
		}
	}
}

func TestListOutgoing(t *testing.T) {
	db := &fakeStore{mailRole: "sent"}
	if rec := serve(t, db, http.MethodGet, "/api/mailboxes/3/messages?outgoing=1"); rec.Code != http.StatusOK || !db.gotOutgoing {
		t.Errorf("status %d, outgoing %v; body %s", rec.Code, db.gotOutgoing, rec.Body)
	}
	for _, tt := range []struct{ role, query string }{{"inbox", "outgoing=1"}, {"sent", "outgoing=1&archived=1"}, {"sent", "outgoing=x"}} {
		db := &fakeStore{mailRole: tt.role}
		if rec := serve(t, db, http.MethodGet, "/api/mailboxes/3/messages?"+tt.query); rec.Code != http.StatusBadRequest || db.gotOutgoing {
			t.Errorf("%s ?%s: status %d, want 400", tt.role, tt.query, rec.Code)
		}
	}
}

func TestListMessagesMarksOutgoing(t *testing.T) {
	// The router's own address is me@example.com; case does not matter.
	db := &fakeStore{messages: []store.MessageSummary{
		{ID: 3, From: mail.Address{Email: "Me@Example.com"}, To: []mail.Address{{Email: "jane@example.com"}}},
		{ID: 2, From: mail.Address{Email: "jane@example.com"}, To: []mail.Address{{Email: "me@example.com"}}},
	}}
	resp := decodeJSON[messagesResponse](t, serve(t, db, http.MethodGet, "/api/mailboxes/1/messages").Body.String())

	if len(resp.Messages) != 2 || !resp.Messages[0].Outgoing || resp.Messages[1].Outgoing {
		t.Errorf("messages = %+v; want only the first, from me, outgoing", resp.Messages)
	}
}

func TestListMessagesPaging(t *testing.T) {
	tests := []struct {
		name      string
		query     string
		stored    int // how many messages the store returns
		wantLimit int // what the handler must ask the store for
		wantIDs   int // how many messages the answer holds
		wantNext  bool
	}{
		{name: "default limit", query: "", stored: 51, wantLimit: 51, wantIDs: 50, wantNext: true},
		{name: "more than a page", query: "?limit=2", stored: 3, wantLimit: 3, wantIDs: 2, wantNext: true},
		{name: "exactly a page", query: "?limit=2", stored: 2, wantLimit: 3, wantIDs: 2, wantNext: false},
		{name: "less than a page", query: "?limit=2", stored: 1, wantLimit: 3, wantIDs: 1, wantNext: false},
		{name: "empty mailbox", query: "?limit=2", stored: 0, wantLimit: 3, wantIDs: 0, wantNext: false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			db := &fakeStore{messages: summaries(tt.stored)}

			rec := serve(t, db, http.MethodGet, "/api/mailboxes/1/messages"+tt.query)

			if rec.Code != http.StatusOK {
				t.Fatalf("status = %d; body %s", rec.Code, rec.Body)
			}
			if db.gotLimit != tt.wantLimit {
				t.Errorf("store asked for %d messages, want %d", db.gotLimit, tt.wantLimit)
			}
			resp := decodeJSON[messagesResponse](t, rec.Body.String())
			if len(resp.Messages) != tt.wantIDs {
				t.Errorf("answer has %d messages, want %d", len(resp.Messages), tt.wantIDs)
			}
			if (resp.NextCursor != nil) != tt.wantNext {
				t.Fatalf("next_cursor = %v, want one: %t", resp.NextCursor, tt.wantNext)
			}
			if tt.wantNext {
				// The cursor points after the last message shown, not after the
				// extra one that only told us there is more.
				last := db.messages[tt.wantIDs-1]
				if got, _ := decodeCursor(*resp.NextCursor); got.ID != last.ID || !got.SentAt.Equal(last.SentAt) {
					t.Errorf("next_cursor = %+v, want the place after message %d", got, last.ID)
				}
			}
			// The end cursor is there whenever the page is not empty, and on
			// a full page it equals the next one.
			if (resp.EndCursor != nil) != (tt.wantIDs > 0) {
				t.Fatalf("end_cursor = %v, want one: %t", resp.EndCursor, tt.wantIDs > 0)
			}
			if tt.wantNext && *resp.EndCursor != *resp.NextCursor {
				t.Errorf("end_cursor %s differs from next_cursor %s", *resp.EndCursor, *resp.NextCursor)
			}
		})
	}
}

func TestListMessagesPassesTheCursor(t *testing.T) {
	want := store.Cursor{SentAt: time.Date(2026, 11, 5, 20, 30, 0, 0, time.UTC), ID: 42}
	db := &fakeStore{}

	serve(t, db, http.MethodGet, "/api/mailboxes/1/messages?cursor="+encodeCursor(want))

	if !db.gotAfter.SentAt.Equal(want.SentAt) || db.gotAfter.ID != want.ID {
		t.Errorf("store got cursor %+v, want %+v", db.gotAfter, want)
	}
}

func TestListMessagesErrors(t *testing.T) {
	tests := []struct {
		name       string
		path       string
		db         *fakeStore
		wantStatus int
		wantError  string
	}{
		{name: "id not a number", path: "/api/mailboxes/abc/messages", wantStatus: 400, wantError: "invalid mailbox id"},
		{name: "id zero", path: "/api/mailboxes/0/messages", wantStatus: 400, wantError: "invalid mailbox id"},
		{name: "limit zero", path: "/api/mailboxes/1/messages?limit=0", wantStatus: 400, wantError: "limit must be"},
		{name: "limit too big", path: "/api/mailboxes/1/messages?limit=201", wantStatus: 400, wantError: "limit must be"},
		{name: "limit not a number", path: "/api/mailboxes/1/messages?limit=all", wantStatus: 400, wantError: "limit must be"},
		{name: "bad cursor", path: "/api/mailboxes/1/messages?cursor=nonsense", wantStatus: 400, wantError: "invalid cursor"},
		{
			name:       "unknown mailbox",
			path:       "/api/mailboxes/99/messages",
			db:         &fakeStore{mailboxErr: store.ErrNotFound},
			wantStatus: 404,
			wantError:  "mailbox not found",
		},
		{
			name:       "mailbox lookup fails",
			path:       "/api/mailboxes/1/messages",
			db:         &fakeStore{mailboxErr: errors.New("connection reset")},
			wantStatus: 500,
			wantError:  "internal error",
		},
		{
			name:       "list fails",
			path:       "/api/mailboxes/1/messages",
			db:         &fakeStore{messagesErr: errors.New("connection reset")},
			wantStatus: 500,
			wantError:  "internal error",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			db := tt.db
			if db == nil {
				db = &fakeStore{}
			}

			rec := serve(t, db, http.MethodGet, tt.path)

			if rec.Code != tt.wantStatus {
				t.Errorf("status = %d, want %d", rec.Code, tt.wantStatus)
			}
			resp := decodeJSON[errorResponse](t, rec.Body.String())
			if !strings.HasPrefix(resp.Error, tt.wantError) {
				t.Errorf("error = %q, want it to start with %q", resp.Error, tt.wantError)
			}
		})
	}
}

func testMessage() *store.StoredMessage {
	return &store.StoredMessage{
		MessageSummary: store.MessageSummary{
			ID:             5,
			UID:            1234,
			From:           mail.Address{Name: "Jane", Email: "jane@example.com"},
			To:             []mail.Address{{Email: "me@example.com"}},
			Subject:        "Plan",
			SentAt:         time.Date(2026, 11, 5, 20, 30, 0, 0, time.UTC),
			Flags:          []string{`\Seen`},
			HasAttachments: true,
		},
		MailboxID: 1,
		MessageID: "abc@example.com",
		Cc:        []mail.Address{},
		TextBody:  "Hello",
		HTMLBody:  "<p>Hello</p>",
		Size:      2048,
		Attachments: []mail.Attachment{
			{Filename: "plan.pdf", ContentType: "application/pdf", Size: 1000},
			{Filename: "logo.png", ContentType: "image/png", Size: 70, Inline: true, ContentID: "logo1"},
		},
	}
}

func TestGetMessageJSON(t *testing.T) {
	db := &fakeStore{message: testMessage(), labels: []int64{12, 15}}

	rec := serve(t, db, http.MethodGet, "/api/messages/5")

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d; body %s", rec.Code, rec.Body)
	}
	// The summary fields come first, at the top level; no uid, no raw HTML,
	// no content id; cc is [] and not null.
	want := `{"id":5,"from":{"name":"Jane","email":"jane@example.com"},` +
		`"to":[{"name":"","email":"me@example.com"}],"outgoing":false,"subject":"Plan",` +
		`"sent_at":"2026-11-05T20:30:00Z","seen":true,"starred":false,"has_attachments":true,"read_receipt":false,"labels":[12,15],` +
		`"mailbox_id":1,"account":7,"cc":[],` +
		`"message_id":"abc@example.com","size":2048,"text_body":"Hello","has_html":true,` +
		`"attachments":[` +
		`{"index":0,"filename":"plan.pdf","content_type":"application/pdf","size":1000,"inline":false,"on_server":false},` +
		`{"index":1,"filename":"logo.png","content_type":"image/png","size":70,"inline":true,"on_server":false}]}`
	if got := rec.Body.String(); got != want {
		t.Errorf("body =\n%s\nwant\n%s", got, want)
	}
	if db.gotMailboxID == 0 {
		t.Error("the message's mailbox was not looked up, so its account was not checked")
	}
}

func TestGetMessageTextFromHTML(t *testing.T) {
	msg := testMessage()
	msg.TextBody = "" // an HTML-only newsletter
	msg.HTMLBody = "<p>Big <b>news</b></p>"

	rec := serve(t, &fakeStore{message: msg}, http.MethodGet, "/api/messages/5")

	resp := decodeJSON[messageDTO](t, rec.Body.String())
	if resp.TextBody != "Big news" || !resp.HasHTML {
		t.Errorf("text_body = %q, has_html = %t, want text made from the HTML", resp.TextBody, resp.HasHTML)
	}
}

func TestGetMessageQuote(t *testing.T) {
	msg := testMessage()
	msg.Subject = "Re: Plan"
	msg.TextBody = "Sounds good.\n\nOn Monday Jane wrote:\n> Lunch?"

	rec := serve(t, &fakeStore{message: msg}, http.MethodGet, "/api/messages/5")

	if !strings.Contains(rec.Body.String(), `"quote":{"line":2,"open":false}`) {
		t.Errorf("want the quote from line 2, folded:\n%s", rec.Body)
	}

	msg.Subject = "Fwd: Plan"
	rec = serve(t, &fakeStore{message: msg}, http.MethodGet, "/api/messages/5")
	if !strings.Contains(rec.Body.String(), `"quote":{"line":2,"open":true}`) {
		t.Errorf("want a forward's old message open:\n%s", rec.Body)
	}
}

func TestGetMessageErrors(t *testing.T) {
	tests := []struct {
		name       string
		path       string
		db         *fakeStore
		wantStatus int
		wantError  string
	}{
		{name: "id not a number", path: "/api/messages/abc", db: &fakeStore{}, wantStatus: 400, wantError: "invalid message id"},
		{name: "unknown message", path: "/api/messages/6", db: &fakeStore{message: testMessage()}, wantStatus: 404, wantError: "message not found"},
		{
			// A message in a mailbox of another account looks like no message.
			name:       "other account",
			path:       "/api/messages/5",
			db:         &fakeStore{message: testMessage(), mailboxErr: store.ErrNotFound},
			wantStatus: 404,
			wantError:  "message not found",
		},
		{
			name:       "database error",
			path:       "/api/messages/5",
			db:         &fakeStore{messageErr: errors.New("connection reset")},
			wantStatus: 500,
			wantError:  "internal error",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rec := serve(t, tt.db, http.MethodGet, tt.path)

			if rec.Code != tt.wantStatus {
				t.Errorf("status = %d, want %d", rec.Code, tt.wantStatus)
			}
			if got := decodeJSON[errorResponse](t, rec.Body.String()).Error; got != tt.wantError {
				t.Errorf("error = %q, want %q", got, tt.wantError)
			}
		})
	}
}
