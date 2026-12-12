package api

import (
	"net/http"

	"github.com/gin-gonic/gin"
)

// listMailboxes answers GET /api/mailboxes?account=<id> with the account's
// stored mailboxes and how many messages each holds.
func (h *handler) listMailboxes(c *gin.Context) {
	a, ok := h.queryAccount(c)
	if !ok {
		return
	}
	list, err := h.db.ListMailboxes(c.Request.Context(), a.ID)
	if err != nil {
		h.internalError(c, "list mailboxes", err)
		return
	}

	// make, not var: an empty list must be [] in JSON, a nil slice is null.
	resp := mailboxesResponse{Mailboxes: make([]mailboxDTO, 0, len(list))}
	for _, m := range list {
		resp.Mailboxes = append(resp.Mailboxes, toMailboxDTO(m))
	}
	c.JSON(http.StatusOK, resp)
}
