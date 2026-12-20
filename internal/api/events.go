package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/vedranw/homemail/internal/events"
)

// keepAlive is how often an idle event stream gets a comment line. Proxies
// and some browsers close a connection that stays silent for long, and a
// write is how the server finds out that a listener has gone.
const keepAlive = 30 * time.Second

// events answers GET /api/events with a stream of Server-Sent Events: a
// response that does not end, into which the server writes a few lines each
// time something happens, such as
//
//	event: sync
//	data: {"new":1,"updated":0,"removed":0,"failed":false}
//
// The browser's EventSource reads them as they come and reconnects by itself
// when the stream breaks. It is plain HTTP, so it needs no WebSocket and
// passes through the same checks as every other route.
func (h *handler) events(c *gin.Context) {
	sub, cancel := h.broker.Subscribe()
	defer cancel()

	w := c.Writer
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("X-Accel-Buffering", "no") // a proxy such as nginx must not hold events back
	w.WriteHeader(http.StatusOK)
	// retry: how long the browser waits before it reconnects after a break.
	fmt.Fprint(w, "retry: 3000\n\n")
	w.Flush() // send now; normally Go collects output until the handler ends

	ticker := time.NewTicker(keepAlive)
	defer ticker.Stop()
	for {
		select {
		case <-c.Request.Context().Done(): // the browser went away
			return
		case ev, open := <-sub:
			if !open { // the server is shutting down
				return
			}
			if id, about := eventAccount(ev); about {
				if _, mine := h.myAccount(c, id); !mine {
					continue // another user's mail
				}
			}
			data, err := json.Marshal(ev.Data)
			if err != nil {
				h.log.Error("encode event", "event", ev.Name, "err", err)
				continue
			}
			fmt.Fprintf(w, "event: %s\ndata: %s\n\n", ev.Name, data)
			w.Flush()
		case <-ticker.C:
			// A line starting with ":" is a comment; browsers ignore it.
			fmt.Fprint(w, ": keep-alive\n\n")
			w.Flush()
		}
	}
}

// eventAccount returns the account an event is about, if it is about one.
func eventAccount(ev events.Event) (int64, bool) {
	switch d := ev.Data.(type) {
	case events.SyncDone:
		return d.Account, true
	case events.MailboxSynced:
		return d.Account, true
	case events.CalendarSynced:
		return d.Account, true
	}
	return 0, false
}
