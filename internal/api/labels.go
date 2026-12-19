package api

import (
	"context"
	"net/http"
	"slices"

	"github.com/gin-gonic/gin"

	"github.com/vedranw/homemail/internal/store"
)

// labelColors are the colours a label can have, by the names the web
// interface draws them with; "" is none.
var labelColors = map[string]bool{
	"": true, "red": true, "orange": true, "yellow": true, "green": true,
	"teal": true, "blue": true, "purple": true, "pink": true, "gray": true,
}

// labelRequest is the body of POST /api/mailboxes and PATCH
// /api/mailboxes/:id. A field that is left out (nil) is not changed.
type labelRequest struct {
	Name  *string `json:"name"`
	Color *string `json:"color"`
}

// colorOK answers 400 and returns false if req names a colour there is not.
func colorOK(c *gin.Context, req labelRequest) bool {
	if req.Color != nil && !labelColors[*req.Color] {
		abortWithCode(c, http.StatusBadRequest, "invalid_label_color", "unknown colour; use red, orange, yellow, green, teal, blue, purple, pink, gray or \"\"", nil)
		return false
	}
	return true
}

// createLabel answers POST /api/mailboxes?account=<id> with a body such as
// {"name": "Travel", "color": "teal"}: a new label on the mail server (with
// Gmail a label, elsewhere a folder), here at once. It answers 201 with it.
func (h *handler) createLabel(c *gin.Context) {
	var req labelRequest
	if !bindJSON(c, &req) {
		return
	}
	if req.Name == nil {
		abortWithError(c, http.StatusBadRequest, `say what to call it: send {"name": "..."}`)
		return
	}
	if !colorOK(c, req) {
		return
	}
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

	mb, err := act.CreateLabel(ctx, *req.Name)
	if err != nil {
		h.actionError(c, "create label", err)
		return
	}
	if req.Color != nil && *req.Color != "" {
		if err := h.db.SetMailboxColor(ctx, mb.ID, *req.Color); err != nil {
			h.internalError(c, "set label color", err)
			return
		}
	}
	if req.Color != nil {
		mb.Color = *req.Color
	}
	h.log.Info("label created", "account", a.ID, "mailbox", mb.ID)
	h.answerMailbox(ctx, c, http.StatusCreated, mb)
}

// updateLabel answers PATCH /api/mailboxes/:id with a body such as
// {"name": "Jobs"} or {"color": "red"}: a new name on the mail server and
// here, for the labels below it too; a colour only here. It answers with
// the label as it is now.
func (h *handler) updateLabel(c *gin.Context) {
	var req labelRequest
	if !bindJSON(c, &req) {
		return
	}
	if req.Name == nil && req.Color == nil {
		abortWithError(c, http.StatusBadRequest, `nothing to change; send "name" and/or "color"`)
		return
	}
	if !colorOK(c, req) {
		return
	}
	id, ok := pathID(c, "invalid mailbox id")
	if !ok {
		return
	}
	mb, a, ok := h.loadMailbox(c, id)
	if !ok {
		return
	}
	if mb.Role != "" {
		abortWithCode(c, http.StatusConflict, "not_a_label", "only labels can be changed, not Inbox, Sent, Spam and the like", nil)
		return
	}

	ctx, cancel := context.WithTimeout(c.Request.Context(), actionTimeout)
	defer cancel()
	if req.Name != nil {
		act, closeConn, ok := h.openConnection(ctx, c, a)
		if !ok {
			return
		}
		defer closeConn()
		renamed, err := act.RenameLabel(ctx, mb.ID, *req.Name)
		if err != nil {
			h.actionError(c, "rename label", err)
			return
		}
		mb.Name = renamed.Name
	}
	if req.Color != nil {
		if err := h.db.SetMailboxColor(ctx, mb.ID, *req.Color); err != nil {
			h.internalError(c, "set label color", err)
			return
		}
		mb.Color = *req.Color
	}
	h.answerMailbox(ctx, c, http.StatusOK, mb)
}

// deleteLabel answers DELETE /api/mailboxes/:id: the label is deleted on
// the mail server and here. With Gmail its messages stay in All Mail and
// their other labels; other servers delete the messages in the folder too.
// It answers 204.
func (h *handler) deleteLabel(c *gin.Context) {
	id, ok := pathID(c, "invalid mailbox id")
	if !ok {
		return
	}
	mb, a, ok := h.loadMailbox(c, id)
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

	if err := act.DeleteLabel(ctx, mb.ID); err != nil {
		h.actionError(c, "delete label", err)
		return
	}
	h.log.Info("label deleted", "account", a.ID, "mailbox", mb.ID)
	c.Status(http.StatusNoContent)
}

// answerMailbox answers with the mailbox as GET /api/mailboxes lists it,
// with its counts.
func (h *handler) answerMailbox(ctx context.Context, c *gin.Context, status int, mb store.Mailbox) {
	list, err := h.db.ListMailboxes(ctx, mb.AccountID)
	if err != nil {
		h.internalError(c, "list mailboxes", err)
		return
	}
	for _, m := range list {
		if m.ID == mb.ID {
			c.JSON(status, toMailboxDTO(m))
			return
		}
	}
	// Gone meanwhile, forgotten by a sync that had listed the server just
	// before the change: answer what is known; the next sync brings it back.
	c.JSON(status, toMailboxDTO(store.MailboxStats{Mailbox: mb}))
}

// maxLabelChanges bounds the labels one request may add and take away.
const maxLabelChanges = 100

// labelsRequest is the body of PATCH /api/messages/:id/labels: the ids of
// the labels to give the message and of those to take away.
type labelsRequest struct {
	Add    []int64 `json:"add"`
	Remove []int64 `json:"remove"`
}

// labelsResponse answers PATCH /api/messages/:id/labels.
type labelsResponse struct {
	Labels []int64 `json:"labels"` // the labels the message has now
	// Gone is true when the message was asked for in a label that was taken
	// away: the id is no more, the message lives on in its other mailboxes.
	Gone bool `json:"gone"`
}

// changeLabels answers PATCH /api/messages/:id/labels with a body such as
// {"add": [12], "remove": [15]}: the message gets the labels in add and
// loses those in remove, on the mail server and here. A label it has
// already, or does not have, is skipped. It answers with the labels the
// message has now.
func (h *handler) changeLabels(c *gin.Context) {
	var req labelsRequest
	if !bindJSON(c, &req) {
		return
	}
	if len(req.Add)+len(req.Remove) == 0 {
		abortWithError(c, http.StatusBadRequest, `nothing to change; send "add" and/or "remove", lists of label ids`)
		return
	}
	if len(req.Add)+len(req.Remove) > maxLabelChanges {
		abortWithError(c, http.StatusBadRequest, "too many labels at once")
		return
	}
	for _, l := range req.Add {
		if slices.Contains(req.Remove, l) {
			abortWithError(c, http.StatusBadRequest, "a label cannot be both added and taken away")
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

	change, err := act.ChangeLabels(ctx, msg.ID, req.Add, req.Remove)
	if err != nil {
		h.actionError(c, "change labels", err)
		return
	}
	c.JSON(http.StatusOK, labelsResponse{Labels: change.Labels, Gone: change.Gone})
}
