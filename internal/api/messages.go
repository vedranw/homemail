package api

import (
	"errors"
	"net/http"
	"strconv"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/vedranw/homemail/internal/quote"
	"github.com/vedranw/homemail/internal/store"
	"github.com/vedranw/homemail/internal/tracking"
)

const (
	defaultPageSize = 50
	maxPageSize     = 200
)

// listMessages answers GET /api/mailboxes/:id/messages?limit=50&cursor=...
// with one page of message summaries, newest first. With ?archived=1, of
// All Mail only, only the archived ones: those in no inbox, Sent, Drafts,
// Spam or Trash, which Gmail shows in no mailbox of their own. With
// ?outgoing=1, of Sent only, those of Drafts too. If there are more,
// next_cursor is the value to send as cursor for the next page. end_cursor
// is the same place, also on the last page, for after older messages have
// been fetched from the server (see fetchOlder).
func (h *handler) listMessages(c *gin.Context) {
	mailboxID, ok := pathID(c, "invalid mailbox id")
	if !ok {
		return
	}
	limit, after, ok := pageParams(c)
	if !ok {
		return
	}

	archived, ok := boolParam(c, "archived")
	if !ok {
		return
	}
	outgoing, ok := boolParam(c, "outgoing")
	if !ok {
		return
	}

	ctx := c.Request.Context()
	mb, a, ok := h.loadMailbox(c, mailboxID)
	if !ok {
		return
	}
	list := h.db.ListMessages
	switch {
	case archived && outgoing:
		abortWithError(c, http.StatusBadRequest, "archived or outgoing, not both")
		return
	case archived && mb.Role != "all":
		abortWithError(c, http.StatusBadRequest, "archived is for All Mail only")
		return
	case outgoing && mb.Role != "sent":
		abortWithError(c, http.StatusBadRequest, "outgoing is for Sent only")
		return
	case archived:
		list = h.db.ListArchived
	case outgoing:
		list = h.db.ListOutgoing
	}

	// Ask for one message more than the page holds: if it comes back, there
	// is a next page. This avoids handing out a cursor to an empty page.
	page, err := list(ctx, mailboxID, limit+1, after)
	if err != nil {
		h.internalError(c, "list messages", err)
		return
	}

	var next, end *string // null in JSON
	more := len(page) > limit
	if more {
		page = page[:limit]
	}
	if len(page) > 0 {
		cur := encodeCursor(page[len(page)-1].Cursor())
		end = &cur
		if more {
			next = &cur
		}
	}

	resp := messagesResponse{Messages: make([]messageSummaryDTO, 0, len(page)), NextCursor: next, EndCursor: end}
	for _, m := range page {
		resp.Messages = append(resp.Messages, toMessageSummaryDTO(m, a.Self))
	}
	c.JSON(http.StatusOK, resp)
}

// boolParam reads the query parameter name as 0 or 1 (false if it is not
// there). On bad input it answers 400 itself and returns false as ok.
func boolParam(c *gin.Context, name string) (on, ok bool) {
	v := c.Query(name)
	if v == "" {
		return false, true
	}
	on, err := strconv.ParseBool(v)
	if err != nil {
		abortWithError(c, http.StatusBadRequest, name+" must be 0 or 1")
		return false, false
	}
	return on, true
}

// pageParams reads ?limit= (default 50) and ?cursor= of a route that answers
// in pages. On bad input it answers 400 itself and returns false.
func pageParams(c *gin.Context) (int, store.Cursor, bool) {
	limit := defaultPageSize
	if v := c.Query("limit"); v != "" {
		var err error
		limit, err = strconv.Atoi(v)
		if err != nil || limit < 1 || limit > maxPageSize {
			abortWithError(c, http.StatusBadRequest, "limit must be a number from 1 to "+strconv.Itoa(maxPageSize))
			return 0, store.Cursor{}, false
		}
	}
	after, err := decodeCursor(c.Query("cursor"))
	if err != nil {
		abortWithError(c, http.StatusBadRequest, err.Error())
		return 0, store.Cursor{}, false
	}
	return limit, after, true
}

// getMessage answers GET /api/messages/:id with one message: headers, text,
// attachment list and whether it has an HTML version.
func (h *handler) getMessage(c *gin.Context) {
	msg, a, mb, ok := h.loadMessageIn(c)
	if !ok {
		return
	}
	dto := toMessageDTO(msg, a)
	dto.SenderDomain = h.blockableDomain(c, msg.From.Email)
	labels, err := h.db.LabelsOf(c.Request.Context(), msg.ID)
	if err != nil {
		h.internalError(c, "labels of message", err)
		return
	}
	dto.Labels = labels
	receipt, err := h.receiptInfo(c.Request.Context(), msg, a, mb)
	if err != nil {
		h.internalError(c, "read receipts of message", err)
		return
	}
	dto.Receipt = receipt
	if dto.Invitation, err = h.invitationInfo(c.Request.Context(), msg, a); err != nil {
		h.internalError(c, "read the event in a message", err)
		return
	}
	if msg.HTMLBody != "" {
		_, dto.Trackers = tracking.Strip(msg.HTMLBody)
	}
	c.JSON(http.StatusOK, dto)
}

// messageHTML answers GET /api/messages/:id/html?images=0|1 with the
// message's HTML as a page of its own, sanitized and locked down by CSP.
// External images load only with images=1.
func (h *handler) messageHTML(c *gin.Context) {
	allowImages := false
	if v := c.Query("images"); v != "" {
		var err error
		if allowImages, err = strconv.ParseBool(v); err != nil {
			abortWithError(c, http.StatusBadRequest, "images must be 0 or 1")
			return
		}
	}
	msg, _, ok := h.loadMessage(c)
	if !ok {
		return
	}
	if msg.HTMLBody == "" {
		abortWithError(c, http.StatusNotFound, "message has no HTML version")
		return
	}

	expires := time.Now().Add(signedURLLifetime)
	// The old message under a reply folds away behind a button; see
	// internal/quote. The sanitizer then sees it like any other HTML.
	// Tracking pixels go first: also when the user shows the images, they
	// must not tell the sender that the mail was opened. See
	// internal/tracking.
	clean, _ := tracking.Strip(msg.HTMLBody)
	folded := quote.FoldHTML(clean, quote.IsForward(msg.Subject))
	body := sanitizeHTML(folded, htmlOptions{
		messageID:   msg.ID,
		contentIDs:  inlineContentIDs(msg.Attachments),
		allowImages: allowImages,
		sign: func(index int) string {
			return signAttachment(h.urlKey, msg.ID, index, expires)
		},
	})

	c.Header("Content-Security-Policy", htmlCSP(allowImages))
	c.Header("X-Content-Type-Options", "nosniff") // it is HTML because we say so, never guessed
	c.Header("Referrer-Policy", "no-referrer")    // loaded images do not learn our URL
	c.Data(http.StatusOK, "text/html; charset=utf-8", []byte(htmlDocument(body)))
}

// loadMessage reads the message named by :id and finds the account it
// belongs to. A message of an account the server does not run does not
// exist as far as this client is concerned. On failure it has already
// answered, and the caller just returns.
func (h *handler) loadMessage(c *gin.Context) (*store.StoredMessage, *Account, bool) {
	msg, a, _, ok := h.loadMessageIn(c)
	return msg, a, ok
}

// loadMessageIn is loadMessage that also returns the message's mailbox.
func (h *handler) loadMessageIn(c *gin.Context) (*store.StoredMessage, *Account, store.Mailbox, bool) {
	id, ok := pathID(c, "invalid message id")
	if !ok {
		return nil, nil, store.Mailbox{}, false
	}

	ctx := c.Request.Context()
	msg, err := h.db.GetMessage(ctx, id)
	if errors.Is(err, store.ErrNotFound) {
		abortWithCode(c, http.StatusNotFound, "message_not_found", "message not found", nil)
		return nil, nil, store.Mailbox{}, false
	}
	if err != nil {
		h.internalError(c, "get message", err)
		return nil, nil, store.Mailbox{}, false
	}
	mb, err := h.db.MailboxByID(ctx, msg.MailboxID)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		h.internalError(c, "get mailbox of message", err)
		return nil, nil, store.Mailbox{}, false
	}
	a, known := h.myAccount(c, mb.AccountID)
	if err != nil || !known {
		abortWithCode(c, http.StatusNotFound, "message_not_found", "message not found", nil)
		return nil, nil, store.Mailbox{}, false
	}
	return msg, a, mb, true
}

// pathID reads the :id part of the path as a positive number. On failure it
// answers 400 with msg and returns false; the caller then just returns.
func pathID(c *gin.Context, msg string) (int64, bool) {
	id, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil || id < 1 {
		abortWithError(c, http.StatusBadRequest, msg)
		return 0, false
	}
	return id, true
}
