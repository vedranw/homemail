// Package events passes news from the server's background work, such as a
// finished sync, to everyone listening: the browsers that hold a
// Server-Sent Events connection open.
package events

import "sync"

// Event is one piece of news. Name says what happened ("sync"), Data the
// details, sent to the browser as JSON.
type Event struct {
	Name string
	Data any
}

// SyncDone is the Data of a "sync" event: a sync finished.
type SyncDone struct {
	Account int64 `json:"account"` // the id of the account that was synced
	New     int   `json:"new"`
	Updated int   `json:"updated"`
	Removed int   `json:"removed"`
	Failed  bool  `json:"failed"`
}

// MailboxSynced is the Data of a "mailbox" event: one mailbox was synced, and
// this changed in it. It comes for every mailbox that changed, as soon as it
// is done, so news about INBOX does not wait for the other mailboxes.
type MailboxSynced struct {
	Account int64  `json:"account"` // the id of the account the mailbox is in
	Mailbox string `json:"mailbox"`
	New     int    `json:"new"`
	Updated int    `json:"updated"`
	Removed int    `json:"removed"`
}

// CalendarSynced is the Data of a "calendar" event: events in the account's
// calendars changed. The counts are those of a sync, and 0 when an event was
// changed here.
type CalendarSynced struct {
	Account int64 `json:"account"` // the id of the account the calendars are in
	Saved   int   `json:"saved"`   // new or changed
	Removed int   `json:"removed"`
}

// Changed reports whether the sync changed anything that a list shows.
func (s SyncDone) Changed() bool {
	return s.New+s.Updated+s.Removed > 0
}

// queueSize is how many events wait for a slow listener before newer ones
// are dropped. The events say "something changed, look again", so a
// listener that misses some still sees the latest state when it looks.
const queueSize = 8

// Broker hands every published event to every subscriber. It is safe for
// concurrent use. The zero Broker is ready to use.
type Broker struct {
	mu     sync.Mutex
	subs   map[chan Event]struct{}
	closed bool
}

// Subscribe returns a channel that receives every event published from now
// on, and a function to stop. The channel is closed when the Broker closes.
// cancel must be called when the listener leaves.
func (b *Broker) Subscribe() (events <-chan Event, cancel func()) {
	b.mu.Lock()
	defer b.mu.Unlock()

	ch := make(chan Event, queueSize)
	if b.closed {
		close(ch)
		return ch, func() {}
	}
	if b.subs == nil {
		b.subs = make(map[chan Event]struct{})
	}
	b.subs[ch] = struct{}{}

	return ch, func() {
		b.mu.Lock()
		defer b.mu.Unlock()
		if _, ok := b.subs[ch]; ok { // not already closed by Close
			delete(b.subs, ch)
			close(ch)
		}
	}
}

// Publish hands e to every subscriber. It never waits: a subscriber whose
// queue is full misses this event, instead of holding up the sync that
// publishes it.
func (b *Broker) Publish(e Event) {
	b.mu.Lock()
	defer b.mu.Unlock()
	for ch := range b.subs {
		select {
		case ch <- e:
		default:
		}
	}
}

// Close closes every subscriber's channel and refuses new subscribers, so
// that long-lived listeners end. Call it when the server shuts down.
func (b *Broker) Close() {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.closed = true
	for ch := range b.subs {
		close(ch)
		delete(b.subs, ch)
	}
}
