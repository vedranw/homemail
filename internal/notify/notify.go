// Package notify tells the browsers that asked about new mail. After each
// sync of INBOX it looks for messages that came since the last look and
// sends every subscribed browser a push (see internal/push); the service
// worker of the interface (web/sw.js) shows it as a notification.
package notify

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/vedranw/homemail/internal/push"
	"github.com/vedranw/homemail/internal/store"
)

const (
	// maxMessages is how many messages one notification names; it counts
	// the rest.
	maxMessages = 5
	// fresh: a message sent longer ago than this is not news, even when it
	// turns up in INBOX only now (moved back from the archive, say).
	fresh = 24 * time.Hour
	// keepFor is how long a push service keeps a notification for a phone
	// that is off; one about mail from yesterday is still worth having.
	keepFor = 24 * time.Hour
	// sendTimeout bounds one round of pushes; the sync waits for it.
	sendTimeout = 20 * time.Second

	// The longest sender and subject a notification shows, in characters.
	maxFrom    = 60
	maxSubject = 120
)

// Store is the part of the database the Notifier needs.
type Store interface {
	TakeNewMail(ctx context.Context, accountID int64, mailbox string, since time.Time, limit int) (store.NewMail, error)
	PushSubscriptions(ctx context.Context, accountID int64) ([]store.PushSubscription, error)
	DeletePushSubscription(ctx context.Context, id int64) error
}

// Pusher delivers one push. Tests replace it with a fake.
type Pusher interface {
	Send(ctx context.Context, sub push.Subscription, msg push.Message) error
}

var (
	_ Store  = (*store.Store)(nil)
	_ Pusher = (*push.Sender)(nil)
)

// Notifier sends the notifications. It is safe for concurrent use.
type Notifier struct {
	db     Store
	pusher Pusher
	key    string // the server's public key, see Key
	log    *slog.Logger
	now    func() time.Time
}

// New returns a Notifier that sends through pusher. publicKey is the key
// browsers subscribe with: push.Key.Public of the key pusher signs with.
func New(db Store, pusher Pusher, publicKey string, log *slog.Logger) *Notifier {
	return &Notifier{db: db, pusher: pusher, key: publicKey, log: log, now: time.Now}
}

// Key returns the server's public key, which a browser needs to subscribe.
func (n *Notifier) Key() string {
	return n.key
}

// mailPayload is what the service worker gets about new mail. It is JSON,
// read by web/sw.js.
type mailPayload struct {
	Tag      string        `json:"tag"` // one notification per account: a newer one takes its place
	URL      string        `json:"url"` // the inbox, in the interface's addresses
	Count    int           `json:"count"`
	Messages []messageItem `json:"messages"` // the newest, newest first
}

type messageItem struct {
	From    string `json:"from"`
	Subject string `json:"subject"`
	URL     string `json:"url"` // the message itself
}

// NewMail announces the mail that came into the account's mailbox since the
// last call, if any, to every subscribed browser. Call it after each sync of
// the mailbox. Failures are logged: a notification that does not come is no
// reason to fail the sync.
func (n *Notifier) NewMail(ctx context.Context, accountID int64, mailbox string) {
	ctx, cancel := context.WithTimeout(ctx, sendTimeout)
	defer cancel()

	// Taken even when nobody listens, so that turning notifications on
	// later does not bring a pile of old news.
	nm, err := n.db.TakeNewMail(ctx, accountID, mailbox, n.now().Add(-fresh), maxMessages)
	if err != nil {
		n.log.Warn("look for new mail to announce", "account", accountID, "err", err)
		return
	}
	if nm.Count == 0 {
		return
	}
	subs, err := n.db.PushSubscriptions(ctx, accountID)
	if err != nil {
		n.log.Warn("list push subscriptions", "err", err)
		return
	}
	if len(subs) == 0 {
		return
	}

	payload, err := mailJSON(accountID, nm)
	if err != nil {
		n.log.Error("encode notification", "err", err)
		return
	}
	msg := push.Message{
		Payload: payload,
		Topic:   fmt.Sprintf("mail-%d", accountID), // a phone that was off gets only the latest
		TTL:     keepFor,
		Urgency: "high", // a phone saving its battery shows it now, not in an hour
	}
	n.log.Info("announcing new mail", "account", accountID, "messages", nm.Count, "browsers", len(subs))
	n.sendAll(ctx, subs, msg)
}

// mailJSON builds the payload, with fewer messages named if it would not fit
// in a push otherwise.
func mailJSON(accountID int64, nm store.NewMail) ([]byte, error) {
	inbox := fmt.Sprintf("#/mailbox/%d", nm.MailboxID)
	p := mailPayload{Tag: fmt.Sprintf("mail-%d", accountID), URL: inbox, Count: nm.Count}
	for _, m := range nm.Messages {
		from := m.FromName
		if from == "" {
			from = m.FromAddr
		}
		// An empty sender or subject stays empty: the service worker says
		// "(no subject)" in the language of the browser.
		p.Messages = append(p.Messages, messageItem{
			From:    shorten(from, maxFrom),
			Subject: shorten(m.Subject, maxSubject),
			URL:     fmt.Sprintf("%s/message/%d", inbox, m.ID),
		})
	}
	for {
		b, err := json.Marshal(p)
		if err != nil || len(b) <= push.MaxPayload || len(p.Messages) <= 1 {
			return b, err
		}
		p.Messages = p.Messages[:len(p.Messages)-1]
	}
}

// shorten cuts s to at most max characters (not bytes: a letter such as é
// is two bytes, and cutting between them would leave half a letter).
func shorten(s string, max int) string {
	r := []rune(s)
	if len(r) <= max {
		return s
	}
	return string(r[:max-1]) + "…"
}

// sendAll sends msg to every subscription at the same time, and forgets
// those the push service says are gone.
func (n *Notifier) sendAll(ctx context.Context, subs []store.PushSubscription, msg push.Message) {
	var wg sync.WaitGroup
	for _, s := range subs {
		wg.Go(func() {
			err := n.pusher.Send(ctx, subscription(s), msg)
			switch {
			case errors.Is(err, push.ErrGone):
				n.log.Info("a browser no longer takes notifications; forgetting it", "subscription", s.ID)
				if err := n.db.DeletePushSubscription(ctx, s.ID); err != nil {
					n.log.Warn("delete push subscription", "subscription", s.ID, "err", err)
				}
			case err != nil:
				n.log.Warn("send notification", "subscription", s.ID, "err", err)
			}
		})
	}
	wg.Wait()
}

func subscription(s store.PushSubscription) push.Subscription {
	return push.Subscription{Endpoint: s.Endpoint, P256dh: s.P256dh, Auth: s.Auth}
}

// testPayload is the notification a browser gets when it subscribes. The
// service worker words a test in the language of the browser; the English
// title and body are for anything else that reads it.
type testPayload struct {
	Tag   string `json:"tag"`
	Test  bool   `json:"test"`
	Title string `json:"title"`
	Body  string `json:"body"`
	URL   string `json:"url"`
}

// Test sends one browser a notification that says notifications are on, so
// whoever turned them on sees at once that they work, and an error if the
// push service refused it.
func (n *Notifier) Test(ctx context.Context, sub push.Subscription) error {
	payload, err := json.Marshal(testPayload{
		Tag:   "test",
		Test:  true,
		Title: "Notifications are on",
		Body:  "New mail will show here, also when the app is closed.",
		URL:   "#/",
	})
	if err != nil {
		return err
	}
	return n.pusher.Send(ctx, sub, push.Message{Payload: payload, TTL: 5 * time.Minute, Urgency: "high"})
}
