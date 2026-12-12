package api

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/vedranw/homemail/internal/imap"
	"github.com/vedranw/homemail/internal/syncer"
)

const (
	// olderPageSize is how many older messages one request fetches from the
	// mail server, one page of the list.
	olderPageSize = defaultPageSize
	// olderTimeout bounds one request for older messages: connecting,
	// logging in and downloading a page of whole messages, attachments
	// included, which on a slow server takes a while.
	olderTimeout = 3 * time.Minute
)

// FetchOlder downloads up to n messages of the named mailbox that are older
// than the oldest one stored, see syncer.Backfill. It says how many it
// stored and whether nothing older is left on the server.
type FetchOlder func(ctx context.Context, mailbox string, n int) (stored int, complete bool, err error)

// fetchOlder answers POST /api/mailboxes/:id/older. The first sync stores
// only the newest messages of a mailbox; when the list has been scrolled to
// the end of what is stored, this fetches the page before it from the mail
// server. Afterwards GET /api/mailboxes/:id/messages, from the end_cursor of
// the last page, lists them.
//
// It is POST: it changes the local copy, and asking twice fetches two pages.
func (h *handler) fetchOlder(c *gin.Context) {
	mailboxID, ok := pathID(c, "invalid mailbox id")
	if !ok {
		return
	}
	mb, a, ok := h.loadMailbox(c, mailboxID)
	if !ok {
		return
	}
	if a.Older == nil {
		abortWithCode(c, http.StatusNotFound, "no_older", "older mail cannot be fetched for this account", nil)
		return
	}
	if mb.HistoryComplete {
		// Everything is stored already; no need to ask the server.
		c.JSON(http.StatusOK, olderResponse{Stored: 0, Complete: true})
		return
	}

	ctx, cancel := context.WithTimeout(c.Request.Context(), olderTimeout)
	defer cancel()
	stored, complete, err := a.Older(ctx, mb.Name, olderPageSize)
	switch {
	case errors.Is(err, imap.ErrUIDValidityChanged):
		// The server renumbered the mailbox; the next sync starts it over.
		h.log.Warn("fetch older messages", "mailbox", mb.Name, "err", err)
		abortWithCode(c, http.StatusConflict, "renumbered", imap.ErrUIDValidityChanged.Error(), nil)
	case errors.Is(err, syncer.ErrNotSynced):
		abortWithCode(c, http.StatusConflict, "not_synced", syncer.ErrNotSynced.Error(), nil)
	case err != nil:
		// Mostly the mail server: unreachable, slow or refusing. The details
		// go to the log, not to the browser.
		h.log.Error("fetch older messages", "mailbox", mb.Name, "stored", stored, "err", err)
		abortWithCode(c, http.StatusBadGateway, "older_failed", "could not fetch older messages from the mail server", nil)
	default:
		c.JSON(http.StatusOK, olderResponse{Stored: stored, Complete: complete})
	}
}
