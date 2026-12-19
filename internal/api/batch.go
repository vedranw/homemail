package api

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/vedranw/homemail/internal/actions"
	"github.com/vedranw/homemail/internal/store"
)

// maxBatch is the most messages one request may change at once: two pages
// of the list, and still well within batchTimeout with Gmail.
const maxBatch = 200

// batchTimeout bounds a change of several messages: for each account in
// it, connecting and a command per mailbox, or per message for labels.
const batchTimeout = 2 * time.Minute

// batchActions are what POST /api/messages/batch can do.
var batchActions = []string{"read", "unread", "star", "unstar", "move", "archive", "delete", "delete_forever", "spam", "labels"}

// batchRequest is the body of POST /api/messages/batch.
type batchRequest struct {
	IDs     []int64 `json:"ids"`
	Action  string  `json:"action"`  // one of batchActions
	Mailbox string  `json:"mailbox"` // where to, for move
	Add     []int64 `json:"add"`     // label ids, for labels
	Remove  []int64 `json:"remove"`
}

// batchResponse answers POST /api/messages/batch: the messages changed and,
// for the others, why not.
type batchResponse struct {
	Done   []batchDone    `json:"done"`
	Failed []batchFailure `json:"failed"`
}

type batchDone struct {
	ID int64 `json:"id"`
	// Labels and Gone are what PATCH /api/messages/:id/labels answers, for
	// the labels action only.
	Labels *[]int64 `json:"labels,omitempty"`
	Gone   bool     `json:"gone,omitempty"`
}

type batchFailure struct {
	ID    int64  `json:"id"`
	Code  string `json:"code"`  // as the error codes of the other routes
	Error string `json:"error"` // in English
}

// batchMessages answers POST /api/messages/batch with a body such as
// {"ids": [5, 8, 9], "action": "read"}: the same change for every message,
// on the mail server and here. The messages are grouped by account and by
// mailbox, so that each mailbox takes one command to the server, not one
// per message. A message that cannot be changed does not stop the others;
// the answer lists those done and those failed, with the reason.
func (h *handler) batchMessages(c *gin.Context) {
	var req batchRequest
	if !bindJSON(c, &req) {
		return
	}
	if !validBatch(c, &req) {
		return
	}

	ctx, cancel := context.WithTimeout(c.Request.Context(), batchTimeout)
	defer cancel()
	owners, err := h.db.AccountsOf(ctx, req.IDs)
	if err != nil {
		h.internalError(c, "accounts of messages", err)
		return
	}

	resp := batchResponse{Done: []batchDone{}, Failed: []batchFailure{}}
	failed := actions.Failures{}
	// By account, in the order the messages came; another user's message,
	// or none, is not found, as for every message route.
	var order []*Account
	byAccount := map[*Account][]int64{}
	for _, id := range req.IDs {
		a, ok := h.myAccount(c, owners[id])
		if _, known := owners[id]; !known || !ok {
			failed[id] = errNotFound
			continue
		}
		if _, seen := byAccount[a]; !seen {
			order = append(order, a)
		}
		byAccount[a] = append(byAccount[a], id)
	}

	for _, a := range order {
		ids := byAccount[a]
		act, closeConn, err := a.Connect(ctx)
		if err != nil {
			h.log.Error("connect to mail server", "account", a.ID, "err", err)
			for _, id := range ids {
				failed[id] = errUnreachable
			}
			continue
		}
		done, more := runBatch(ctx, act, &req, ids)
		closeConn()
		resp.Done = append(resp.Done, done...)
		for id, err := range more {
			failed[id] = err
		}
	}

	// The failures in the order of the request.
	for _, id := range req.IDs {
		err, ok := failed[id]
		if !ok {
			continue
		}
		resp.Failed = append(resp.Failed, h.batchFailure(id, req.Action, err))
	}
	if len(resp.Done) > 0 {
		h.log.Info("changed several messages", "action", req.Action, "done", len(resp.Done), "failed", len(resp.Failed))
	}
	c.JSON(http.StatusOK, resp)
}

// validBatch checks the request and leaves each id in it once. On a
// mistake it answers 400 and returns false.
func validBatch(c *gin.Context, req *batchRequest) bool {
	// Before anything else, so that a huge list costs nothing.
	if len(req.IDs) > maxBatch {
		abortWithError(c, http.StatusBadRequest, "too many messages at once")
		return false
	}
	var ids []int64
	for _, id := range req.IDs {
		if id <= 0 {
			abortWithError(c, http.StatusBadRequest, "invalid message id")
			return false
		}
		if !slices.Contains(ids, id) {
			ids = append(ids, id)
		}
	}
	req.IDs = ids
	switch {
	case len(ids) == 0:
		abortWithError(c, http.StatusBadRequest, `say which messages: send "ids", a list of message ids`)
	case !slices.Contains(batchActions, req.Action):
		abortWithError(c, http.StatusBadRequest, "unknown action")
	case req.Action == "move" && req.Mailbox == "":
		abortWithError(c, http.StatusBadRequest, `say where to: send "mailbox"`)
	case req.Action == "labels" && len(req.Add)+len(req.Remove) == 0:
		abortWithError(c, http.StatusBadRequest, `nothing to change; send "add" and/or "remove", lists of label ids`)
	case req.Action == "labels" && len(req.Add)+len(req.Remove) > maxLabelChanges:
		abortWithError(c, http.StatusBadRequest, "too many labels at once")
	case req.Action == "labels" && slices.ContainsFunc(req.Add, func(l int64) bool { return slices.Contains(req.Remove, l) }):
		abortWithError(c, http.StatusBadRequest, "a label cannot be both added and taken away")
	default:
		return true
	}
	return false
}

// runBatch does the action of the request to the messages of one account,
// over its connection.
func runBatch(ctx context.Context, act Actions, req *batchRequest, ids []int64) ([]batchDone, actions.Failures) {
	var done []int64
	var failed actions.Failures
	switch req.Action {
	case "read", "unread":
		done, failed = act.SetFlagOf(ctx, ids, actions.FlagSeen, req.Action == "read")
	case "star", "unstar":
		done, failed = act.SetFlagOf(ctx, ids, actions.FlagStarred, req.Action == "star")
	case "move":
		done, failed = act.MoveOf(ctx, ids, req.Mailbox)
	case "delete":
		done, failed, _ = act.DeleteOf(ctx, ids)
	case "delete_forever":
		done, failed = act.DeleteForeverOf(ctx, ids)
	case "spam":
		done, failed, _ = act.SpamOf(ctx, ids)
	case "archive":
		done, failed, _ = act.ArchiveOf(ctx, ids)
	case "labels":
		changes, failed := act.ChangeLabelsOf(ctx, ids, req.Add, req.Remove)
		var list []batchDone
		for _, id := range ids {
			if ch, ok := changes[id]; ok {
				labels := ch.Labels
				list = append(list, batchDone{ID: id, Labels: &labels, Gone: ch.Gone})
			}
		}
		return list, failed
	}
	list := make([]batchDone, len(done))
	for i, id := range done {
		list[i] = batchDone{ID: id}
	}
	return list, failed
}

// batchFailure says why a message was not changed, as actionError would,
// and logs what the client is not told.
func (h *handler) batchFailure(id int64, action string, err error) batchFailure {
	if errors.Is(err, errUnreachable) {
		return batchFailure{ID: id, Code: "mail_server_unreachable", Error: "cannot reach the mail server"}
	}
	_, code, msg, known := actionFailure(err)
	switch {
	case !known:
		h.log.Error("change several messages", "action", action, "message", id, "err", err)
	case code == "message_gone" || code == "renumbered":
		h.log.Warn("change several messages", "action", action, "message", id, "err", err)
	}
	return batchFailure{ID: id, Code: code, Error: msg}
}

// errUnreachable stands for the failure to connect to an account's mail
// server, and errNotFound for a message that is not the user's.
var (
	errUnreachable = errors.New("cannot reach the mail server")
	errNotFound    = fmt.Errorf("message: %w", store.ErrNotFound)
)
