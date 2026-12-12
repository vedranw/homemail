package notify

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/vedranw/homemail/internal/push"
	"github.com/vedranw/homemail/internal/store"
)

type fakeStore struct {
	newMail store.NewMail
	subs    []store.PushSubscription

	took  []string // the mailbox of each TakeNewMail
	since time.Time

	mu      sync.Mutex // DeletePushSubscription comes from several goroutines
	deleted []int64
}

func (f *fakeStore) TakeNewMail(_ context.Context, accountID int64, mailbox string, since time.Time, limit int) (store.NewMail, error) {
	f.took = append(f.took, mailbox)
	f.since = since
	nm := f.newMail
	if len(nm.Messages) > limit {
		nm.Messages = nm.Messages[:limit]
	}
	f.newMail = store.NewMail{} // taken
	return nm, nil
}

func (f *fakeStore) PushSubscriptions(context.Context, int64) ([]store.PushSubscription, error) {
	return f.subs, nil
}

func (f *fakeStore) DeletePushSubscription(_ context.Context, id int64) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.deleted = append(f.deleted, id)
	return nil
}

// fakePusher records what it was asked to send and answers with the error
// set for the endpoint.
type fakePusher struct {
	mu   sync.Mutex // the Notifier sends to all browsers at once
	sent map[string]push.Message
	errs map[string]error
}

func (f *fakePusher) Send(_ context.Context, sub push.Subscription, msg push.Message) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.sent == nil {
		f.sent = map[string]push.Message{}
	}
	f.sent[sub.Endpoint] = msg
	return f.errs[sub.Endpoint]
}

func newTest(db *fakeStore, p *fakePusher) *Notifier {
	n := New(db, p, "public-key", slog.New(slog.NewTextHandler(io.Discard, nil)))
	n.now = func() time.Time { return time.Date(2026, 11, 26, 12, 0, 0, 0, time.UTC) }
	return n
}

var twoBrowsers = []store.PushSubscription{
	{ID: 1, Endpoint: "https://push.example/laptop"},
	{ID: 2, Endpoint: "https://push.example/phone"},
}

func TestNewMail(t *testing.T) {
	db := &fakeStore{
		subs: twoBrowsers,
		newMail: store.NewMail{MailboxID: 12, Count: 3, Messages: []store.NewMessage{
			{ID: 57, FromName: "Jane Smith", FromAddr: "jane@example.com", Subject: "Lunch tomorrow?"},
			{ID: 56, FromAddr: "shop@example.com", Subject: ""},
			{ID: 55},
		}},
	}
	p := &fakePusher{}
	n := newTest(db, p)

	n.NewMail(context.Background(), 3, "INBOX")

	if want := n.now().Add(-fresh); !db.since.Equal(want) {
		t.Errorf("since = %v, want a day before now, %v", db.since, want)
	}
	if len(p.sent) != 2 {
		t.Fatalf("sent to %d browsers, want 2", len(p.sent))
	}
	msg := p.sent["https://push.example/phone"]
	if msg.Topic != "mail-3" || msg.Urgency != "high" || msg.TTL != keepFor {
		t.Errorf("message = topic %q, urgency %q, ttl %v; want mail-3, high, %v", msg.Topic, msg.Urgency, msg.TTL, keepFor)
	}
	var got mailPayload
	if err := json.Unmarshal(msg.Payload, &got); err != nil {
		t.Fatal(err)
	}
	want := mailPayload{Tag: "mail-3", URL: "#/mailbox/12", Count: 3, Messages: []messageItem{
		{From: "Jane Smith", Subject: "Lunch tomorrow?", URL: "#/mailbox/12/message/57"},
		{From: "shop@example.com", Subject: "", URL: "#/mailbox/12/message/56"},
		{From: "", Subject: "", URL: "#/mailbox/12/message/55"},
	}}
	if got.Tag != want.Tag || got.URL != want.URL || got.Count != want.Count || !slices.Equal(got.Messages, want.Messages) {
		t.Errorf("payload =\n%+v\nwant\n%+v", got, want)
	}

	// Taken: the next sync without new mail sends nothing.
	p.sent = nil
	n.NewMail(context.Background(), 3, "INBOX")
	if len(p.sent) != 0 {
		t.Errorf("a second call sent %d pushes, want none", len(p.sent))
	}
}

// Without browsers to tell, the mail is still taken: turning notifications
// on later must not bring old news.
func TestNewMailWithoutBrowsers(t *testing.T) {
	db := &fakeStore{newMail: store.NewMail{MailboxID: 12, Count: 1, Messages: []store.NewMessage{{ID: 1}}}}
	p := &fakePusher{}
	newTest(db, p).NewMail(context.Background(), 3, "INBOX")

	if len(db.took) != 1 || db.newMail.Count != 0 {
		t.Errorf("TakeNewMail calls %v, left %+v; want the mail taken", db.took, db.newMail)
	}
	if len(p.sent) != 0 {
		t.Errorf("sent %d pushes, want none", len(p.sent))
	}
}

func TestNewMailForgetsGoneBrowsers(t *testing.T) {
	db := &fakeStore{
		subs:    twoBrowsers,
		newMail: store.NewMail{MailboxID: 12, Count: 1, Messages: []store.NewMessage{{ID: 1, Subject: "Hi"}}},
	}
	p := &fakePusher{errs: map[string]error{
		"https://push.example/laptop": push.ErrGone,
		"https://push.example/phone":  errors.New("push to push.example: 503 Service Unavailable"),
	}}
	newTest(db, p).NewMail(context.Background(), 3, "INBOX")

	// Only the one that is gone; the other may work next time.
	if !slices.Equal(db.deleted, []int64{1}) {
		t.Errorf("deleted %v, want [1]", db.deleted)
	}
}

func TestMailJSONFits(t *testing.T) {
	long := strings.Repeat("ž", 500)
	nm := store.NewMail{MailboxID: 1, Count: 40}
	for i := range maxMessages {
		nm.Messages = append(nm.Messages, store.NewMessage{ID: int64(i), FromName: long, Subject: long})
	}
	b, err := mailJSON(1, nm)
	if err != nil {
		t.Fatal(err)
	}
	if len(b) > push.MaxPayload {
		t.Errorf("payload of %d bytes, more than a push takes (%d)", len(b), push.MaxPayload)
	}
	var p mailPayload
	if err := json.Unmarshal(b, &p); err != nil {
		t.Fatal(err)
	}
	if got := []rune(p.Messages[0].Subject); len(got) != maxSubject || got[len(got)-1] != '…' {
		t.Errorf("subject of %d characters, want %d ending in …", len(got), maxSubject)
	}
	if got := len([]rune(p.Messages[0].From)); got != maxFrom {
		t.Errorf("sender of %d characters, want %d", got, maxFrom)
	}
	if p.Count != 40 {
		t.Errorf("count = %d, want 40", p.Count)
	}
}

func TestShorten(t *testing.T) {
	tests := []struct {
		in   string
		max  int
		want string
	}{
		{"Jane", 5, "Jane"},
		{"Café!", 5, "Café!"},
		{"Cafés in Zürich", 6, "Cafés…"},
	}
	for _, tt := range tests {
		if got := shorten(tt.in, tt.max); got != tt.want {
			t.Errorf("shorten(%q, %d) = %q, want %q", tt.in, tt.max, got, tt.want)
		}
	}
}

func TestTest(t *testing.T) {
	p := &fakePusher{}
	n := newTest(&fakeStore{}, p)
	sub := push.Subscription{Endpoint: "https://push.example/new"}

	if err := n.Test(context.Background(), sub); err != nil {
		t.Fatal(err)
	}
	var got testPayload
	if err := json.Unmarshal(p.sent[sub.Endpoint].Payload, &got); err != nil {
		t.Fatal(err)
	}
	if got.Title == "" || got.Tag != "test" || !got.Test {
		t.Errorf("payload = %+v, want a title, tag test and test true", got)
	}

	p.errs = map[string]error{sub.Endpoint: push.ErrGone}
	if err := n.Test(context.Background(), sub); !errors.Is(err, push.ErrGone) {
		t.Errorf("Test() error = %v, want the push's error", err)
	}
	if n.Key() != "public-key" {
		t.Errorf("Key() = %q", n.Key())
	}
}
