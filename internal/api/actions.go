package api

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/vedranw/homemail/internal/actions"
	"github.com/vedranw/homemail/internal/imap"
	"github.com/vedranw/homemail/internal/store"
)

// actionTimeout bounds a request that talks to the mail server: connecting,
// logging in and the change itself.
const actionTimeout = 30 * time.Second

// flagsRequest is the body of PATCH /api/messages/:id. A field that is left
// out (nil) is not changed; that is why the fields are pointers, since a
// plain bool could not tell "false" from "not sent".
type flagsRequest struct {
	Seen    *bool `json:"seen"`
	Starred *bool `json:"starred"`
}

// updateMessage answers PATCH /api/messages/:id with a body such as
// {"seen": true} or {"starred": false, "seen": true}. It changes the flags
// on the mail server, then locally, and answers with the message as it is
// now.
func (h *handler) updateMessage(c *gin.Context) {
	var req flagsRequest
	if !bindJSON(c, &req) {
		return
	}
	changes := []struct {
		flag string
		on   *bool
	}{
		{actions.FlagSeen, req.Seen},
		{actions.FlagStarred, req.Starred},
	}
	if req.Seen == nil && req.Starred == nil {
		abortWithError(c, http.StatusBadRequest, `nothing to change; send "seen" and/or "starred"`)
		return
	}

	msg, a, ok := h.loadMessage(c)
	if !ok {
		return
	}

	ctx, cancel := context.WithTimeout(c.Request.Context(), actionTimeout)
	defer cancel()
	act, closeConn, ok := h.openConnection(ctx, c, a)
	if !ok {
		return
	}
	defer closeConn()

	for _, ch := range changes {
		if ch.on == nil {
			continue
		}
		if err := act.SetFlag(ctx, msg.ID, ch.flag, *ch.on); err != nil {
			h.actionError(c, "set flag", err)
			return
		}
	}

	updated, err := h.db.GetMessage(ctx, msg.ID)
	if err != nil {
		h.internalError(c, "reload message", err)
		return
	}
	dto := toMessageDTO(updated, a)
	dto.SenderDomain = h.blockableDomain(c, updated.From.Email)
	if dto.Labels, err = h.db.LabelsOf(ctx, msg.ID); err != nil {
		h.internalError(c, "labels of message", err)
		return
	}
	c.JSON(http.StatusOK, dto)
}

// moveRequest is the body of POST /api/messages/:id/move.
type moveRequest struct {
	Mailbox string `json:"mailbox"` // destination, as GET /api/server/mailboxes names it
}

// moveMessage answers POST /api/messages/:id/move with a body such as
// {"mailbox": "[Gmail]/All Mail"}. Afterwards the message is gone from its
// mailbox; it shows up in the new one with that mailbox's next sync, under
// a new id. The answer only says where it went.
//
// It is POST, not PATCH: the message does not get a changed field, it
// leaves this list, and the next GET of it is 404.
func (h *handler) moveMessage(c *gin.Context) {
	var req moveRequest
	if !bindJSON(c, &req) {
		return
	}
	if strings.TrimSpace(req.Mailbox) == "" {
		abortWithError(c, http.StatusBadRequest, `say where to: send {"mailbox": "..."}`)
		return
	}
	msg, a, ok := h.loadMessage(c)
	if !ok {
		return
	}

	ctx, cancel := context.WithTimeout(c.Request.Context(), actionTimeout)
	defer cancel()
	act, closeConn, ok := h.openConnection(ctx, c, a)
	if !ok {
		return
	}
	defer closeConn()

	if err := act.Move(ctx, msg.ID, req.Mailbox); err != nil {
		h.actionError(c, "move message", err)
		return
	}
	c.JSON(http.StatusOK, movedResponse{ID: msg.ID, Mailbox: req.Mailbox})
}

// archiveMessage answers POST /api/messages/:id/archive: the message leaves
// the inbox for the server's Archive mailbox, or with Gmail All Mail, which
// takes only its Inbox label away; a server with neither gets a mailbox
// named Archive. The message may be its copy in another
// mailbox, Starred for example; it is the one in the inbox that goes. The
// answer says where it went, as for a move; 409 if it is in no inbox.
func (h *handler) archiveMessage(c *gin.Context) {
	msg, a, ok := h.loadMessage(c)
	if !ok {
		return
	}
	ctx, cancel := context.WithTimeout(c.Request.Context(), actionTimeout)
	defer cancel()
	act, closeConn, ok := h.openConnection(ctx, c, a)
	if !ok {
		return
	}
	defer closeConn()

	dest, err := act.Archive(ctx, msg.ID)
	if err != nil {
		h.actionError(c, "archive message", err)
		return
	}
	c.JSON(http.StatusOK, movedResponse{ID: msg.ID, Mailbox: dest})
}

// deleteMessage answers DELETE /api/messages/:id by moving the message to
// the server's Trash mailbox, from where it can still be recovered. With
// ?forever=1, a message in Trash or Spam is deleted for good instead, which
// nothing can undo; it answers 204.
func (h *handler) deleteMessage(c *gin.Context) {
	forever := false
	if v := c.Query("forever"); v != "" {
		var err error
		if forever, err = strconv.ParseBool(v); err != nil {
			abortWithError(c, http.StatusBadRequest, "forever must be 0 or 1")
			return
		}
	}
	msg, a, ok := h.loadMessage(c)
	if !ok {
		return
	}

	ctx, cancel := context.WithTimeout(c.Request.Context(), actionTimeout)
	defer cancel()
	act, closeConn, ok := h.openConnection(ctx, c, a)
	if !ok {
		return
	}
	defer closeConn()

	if forever {
		if err := act.DeleteForever(ctx, msg.ID); err != nil {
			h.actionError(c, "delete message forever", err)
			return
		}
		h.log.Info("deleted a message forever", "account", a.ID, "message", msg.ID)
		c.Status(http.StatusNoContent)
		return
	}
	trash, err := act.Delete(ctx, msg.ID)
	if err != nil {
		h.actionError(c, "delete message", err)
		return
	}
	c.JSON(http.StatusOK, movedResponse{ID: msg.ID, Mailbox: trash})
}

// emptyMailbox answers POST /api/mailboxes/:id/empty: every message of the
// account's Trash or Spam is deleted for good, on the mail server, also
// those not stored here, which nothing can undo. It answers how many the
// server deleted; 409 for any other mailbox.
func (h *handler) emptyMailbox(c *gin.Context) {
	mailboxID, ok := pathID(c, "invalid mailbox id")
	if !ok {
		return
	}
	mb, a, ok := h.loadMailbox(c, mailboxID)
	if !ok {
		return
	}
	ctx, cancel := context.WithTimeout(c.Request.Context(), actionTimeout)
	defer cancel()
	act, closeConn, ok := h.openConnection(ctx, c, a)
	if !ok {
		return
	}
	defer closeConn()

	n, err := act.Empty(ctx, mb.ID)
	if err != nil {
		h.actionError(c, "empty mailbox", err)
		return
	}
	h.log.Info("emptied a mailbox", "account", a.ID, "mailbox", mb.Name, "deleted", n)
	c.JSON(http.StatusOK, emptiedResponse{Deleted: n})
}

// emptiedResponse answers POST /api/mailboxes/:id/empty.
type emptiedResponse struct {
	Deleted int `json:"deleted"` // messages the mail server deleted
}

// listServerMailboxes answers GET /api/server/mailboxes with every mailbox
// on the mail server, the places a message can be moved to. Unlike
// /api/mailboxes, which reads the local copy, it asks the server, so it is
// slower and also lists mailboxes that are not synced.
func (h *handler) listServerMailboxes(c *gin.Context) {
	a, ok := h.queryAccount(c)
	if !ok {
		return
	}
	ctx, cancel := context.WithTimeout(c.Request.Context(), actionTimeout)
	defer cancel()
	act, closeConn, ok := h.openConnection(ctx, c, a)
	if !ok {
		return
	}
	defer closeConn()

	boxes, err := act.Mailboxes(ctx)
	if err != nil {
		h.actionError(c, "list server mailboxes", err)
		return
	}
	resp := serverMailboxesResponse{Mailboxes: make([]serverMailboxDTO, 0, len(boxes))}
	for _, b := range boxes {
		resp.Mailboxes = append(resp.Mailboxes, toServerMailboxDTO(b))
	}
	c.JSON(http.StatusOK, resp)
}

// openConnection connects to the account's mail server. On failure it
// answers 502 Bad Gateway, the status for "a server behind me failed", and
// returns false.
func (h *handler) openConnection(ctx context.Context, c *gin.Context, a *Account) (Actions, func(), bool) {
	act, closeConn, err := a.Connect(ctx)
	if err != nil {
		h.log.Error("connect to mail server", "err", err)
		abortWithCode(c, http.StatusBadGateway, "mail_server_unreachable", "cannot reach the mail server", nil)
		return nil, nil, false
	}
	return act, closeConn, true
}

// actionError answers for an error from changing a message.
func (h *handler) actionError(c *gin.Context, doing string, err error) {
	status, code, msg, known := actionFailure(err)
	if !known {
		h.internalError(c, doing, err)
		return
	}
	if code == "message_gone" || code == "renumbered" {
		h.log.Warn(doing, "err", err)
	}
	abortWithCode(c, status, code, msg, nil)
}

// actionFailure says how to answer an error from changing a message: the
// HTTP status, the code and the text for the client. known is false for
// any other error, an internal one, whose details stay in the log.
func actionFailure(err error) (status int, code, msg string, known bool) {
	switch {
	case errors.Is(err, actions.ErrNoSuchMailbox):
		// The client named a mailbox that is not there: its mistake, 400.
		return http.StatusBadRequest, "no_such_mailbox", actions.ErrNoSuchMailbox.Error(), true
	case errors.Is(err, actions.ErrAlreadyThere):
		return http.StatusConflict, "already_there", actions.ErrAlreadyThere.Error(), true
	case errors.Is(err, actions.ErrNoTrash):
		return http.StatusConflict, "no_trash", actions.ErrNoTrash.Error(), true
	case errors.Is(err, actions.ErrNotTrash):
		return http.StatusConflict, "not_trash", actions.ErrNotTrash.Error(), true
	case errors.Is(err, actions.ErrNotInInbox):
		return http.StatusConflict, "not_in_inbox", actions.ErrNotInInbox.Error(), true
	case errors.Is(err, actions.ErrInvalidLabel):
		// The reason (empty, too long, ...) is in err; the code says enough.
		return http.StatusBadRequest, "invalid_label_name", err.Error(), true
	case errors.Is(err, actions.ErrLabelExists):
		return http.StatusConflict, "label_exists", actions.ErrLabelExists.Error(), true
	case errors.Is(err, actions.ErrNotLabel):
		return http.StatusConflict, "not_a_label", actions.ErrNotLabel.Error(), true
	case errors.Is(err, actions.ErrHasSublabels):
		return http.StatusConflict, "has_sublabels", actions.ErrHasSublabels.Error(), true
	case errors.Is(err, actions.ErrLastCopy):
		return http.StatusConflict, "last_copy", actions.ErrLastCopy.Error(), true
	case errors.Is(err, imap.ErrUIDValidityChanged):
		// The local copy is behind the server. 409 Conflict, with the
		// library's own message, which says to run sync and holds no details.
		return http.StatusConflict, "renumbered", imap.ErrUIDValidityChanged.Error(), true
	case errors.Is(err, imap.ErrMessageGone):
		return http.StatusConflict, "message_gone", imap.ErrMessageGone.Error(), true
	case errors.Is(err, store.ErrNotFound):
		return http.StatusNotFound, "message_not_found", "message not found", true
	}
	return http.StatusInternalServerError, "internal_error", "internal error", false
}
