package api

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"strconv"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/vedranw/homemail/internal/block"
	"github.com/vedranw/homemail/internal/store"
)

// Blocked senders: mail from them goes to Spam as it comes into the inbox,
// see sweepBlocked in cmd/homemail. Each user has a list of their own, for
// all their accounts.

type blockedDTO struct {
	ID        int64     `json:"id"`
	Sender    string    `json:"sender"` // an address, or a domain
	CreatedAt time.Time `json:"created_at"`
}

func toBlockedDTO(b store.BlockedSender) blockedDTO {
	return blockedDTO{ID: b.ID, Sender: b.Sender, CreatedAt: b.CreatedAt.UTC()}
}

// listBlocked answers GET /api/blocked: the senders the user blocked.
func (h *handler) listBlocked(c *gin.Context) {
	list, err := h.db.BlockedSenders(c.Request.Context(), currentSession(c).UserID)
	if err != nil {
		h.internalError(c, "list blocked senders", err)
		return
	}
	dtos := make([]blockedDTO, len(list))
	for i, b := range list {
		dtos[i] = toBlockedDTO(b)
	}
	c.JSON(http.StatusOK, gin.H{"blocked": dtos})
}

type blockRequest struct {
	Sender string `json:"sender"` // an address, or a domain
	Move   bool   `json:"move"`   // their mail in the inbox to Spam now
}

type blockResponse struct {
	blockedDTO
	// How many messages went to Spam, and how many could not, with move.
	Moved  int `json:"moved"`
	Failed int `json:"failed"`
}

// blockSender answers POST /api/blocked with {"sender": "spam@example.com"}
// or a domain: mail from there goes to Spam from now on. With "move": true
// what the inboxes hold of it goes there too. The sender stays blocked also
// when that fails for some.
func (h *handler) blockSender(c *gin.Context) {
	var req blockRequest
	if !bindJSON(c, &req) {
		return
	}
	sender, err := block.Parse(req.Sender)
	switch {
	case errors.Is(err, block.ErrShared):
		abortWithCode(c, http.StatusBadRequest, "shared_domain", err.Error(), nil)
		return
	case err != nil:
		abortWithCode(c, http.StatusBadRequest, "invalid_sender", err.Error(), nil)
		return
	}
	mine := h.myAccounts(c)
	if isOwn(mine, sender) {
		abortWithCode(c, http.StatusBadRequest, "own_address", "this is an address of your own, or its domain", nil)
		return
	}

	b, err := h.db.BlockSender(c.Request.Context(), currentSession(c).UserID, sender)
	if err != nil {
		h.internalError(c, "block sender", err)
		return
	}
	resp := blockResponse{blockedDTO: toBlockedDTO(b)}
	if req.Move {
		ctx, cancel := context.WithTimeout(c.Request.Context(), batchTimeout)
		defer cancel()
		for _, a := range mine {
			moved, failed, err := h.sendersToSpam(ctx, a, sender)
			if err != nil {
				h.log.Error("move a blocked sender's mail", "account", a.ID, "moved", moved, "failed", failed, "err", err)
			}
			resp.Moved += moved
			resp.Failed += failed
		}
	}
	h.log.Info("blocked a sender", "moved", resp.Moved, "failed", resp.Failed)
	c.JSON(http.StatusOK, resp)
}

// isOwn says whether blocking sender would block one of the accounts.
func isOwn(accounts []*Account, sender string) bool {
	return slices.ContainsFunc(accounts, func(a *Account) bool { return block.Matches(sender, a.Self.Email) })
}

// blockableDomain returns the domain POST /api/blocked takes for everyone
// where addr is from, or "" if it would refuse it.
func (h *handler) blockableDomain(c *gin.Context, addr string) string {
	domain := block.DomainOf(addr)
	if domain == "" || isOwn(h.myAccounts(c), domain) {
		return ""
	}
	return domain
}

// sendersToSpam moves the sender's mail in the account's inbox to Spam, and
// says how many messages it moved and how many it could not; err is one of
// the reasons.
func (h *handler) sendersToSpam(ctx context.Context, a *Account, sender string) (moved, failed int, err error) {
	ids, err := h.db.InInboxFrom(ctx, a.ID, sender)
	if err != nil || len(ids) == 0 {
		return 0, 0, err
	}
	act, closeConn, err := a.Connect(ctx)
	if err != nil {
		return 0, len(ids), err
	}
	defer closeConn()
	for part := range slices.Chunk(ids, maxBatch) {
		done, failures, _ := act.SpamOf(ctx, part)
		moved += len(done)
		for _, e := range failures {
			err = e
		}
	}
	return moved, len(ids) - moved, err
}

// unblockSender answers DELETE /api/blocked/:id. What went to Spam stays
// there.
func (h *handler) unblockSender(c *gin.Context) {
	id, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil || id < 1 {
		abortWithError(c, http.StatusBadRequest, "invalid id")
		return
	}
	err = h.db.UnblockSender(c.Request.Context(), currentSession(c).UserID, id)
	if errors.Is(err, store.ErrNotFound) {
		abortWithCode(c, http.StatusNotFound, "not_blocked", "this sender is not blocked", nil)
		return
	}
	if err != nil {
		h.internalError(c, "unblock sender", err)
		return
	}
	c.Status(http.StatusNoContent)
}
