package api

import (
	"net/http"

	"github.com/gin-gonic/gin"
)

// startSync answers POST /api/sync?account=<id> by starting a sync of the
// account in the background. It answers at once with 202 Accepted, "taken on, not done
// yet"; GET /api/sync then tells when it is finished. If a sync is already
// running, it starts no second one and answers 409.
func (h *handler) startSync(c *gin.Context) {
	a, ok := h.queryAccount(c)
	if !ok {
		return
	}
	if !a.Sync.Start() {
		abortWithCode(c, http.StatusConflict, "sync_running", "a sync is already running", nil)
		return
	}
	c.JSON(http.StatusAccepted, toSyncStatusDTO(a.Sync.Status()))
}

// syncStatus answers GET /api/sync?account=<id>: whether a sync of the
// account is running, and how the last one went.
func (h *handler) syncStatus(c *gin.Context) {
	a, ok := h.queryAccount(c)
	if !ok {
		return
	}
	c.JSON(http.StatusOK, toSyncStatusDTO(a.Sync.Status()))
}
