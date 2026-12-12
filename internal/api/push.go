package api

import (
	"context"
	"errors"
	"net/http"

	"github.com/gin-gonic/gin"

	"github.com/vedranw/homemail/internal/notify"
	"github.com/vedranw/homemail/internal/push"
	"github.com/vedranw/homemail/internal/store"
)

// Notifications tells browsers about new mail (internal/notify). Tests
// replace it with a fake.
type Notifications interface {
	Key() string                                           // the server's public key, for subscribing
	Test(ctx context.Context, sub push.Subscription) error // a notification that says they work
}

var _ Notifications = (*notify.Notifier)(nil)

type pushKeyResponse struct {
	Key string `json:"key"` // base64url, for PushManager.subscribe's applicationServerKey
}

// pushKey answers GET /api/push/key with the key a browser subscribes with.
func (h *handler) pushKey(c *gin.Context) {
	c.JSON(http.StatusOK, pushKeyResponse{Key: h.notifications.Key()})
}

// subscriptionRequest is what PushSubscription.toJSON() gives in the
// browser, and test.
type subscriptionRequest struct {
	Endpoint       string   `json:"endpoint"`
	ExpirationTime *float64 `json:"expirationTime"` // the browser sends it, mostly null; not used
	Keys           struct {
		P256dh string `json:"p256dh"`
		Auth   string `json:"auth"`
	} `json:"keys"`
	// Test asks for a notification right away, to see that they work.
	Test bool `json:"test"`
}

// saveSubscription answers PUT /api/push/subscription: this browser wants
// notifications of new mail, here is where to send them. It replaces what
// the browser sent before, and lasts as long as this login.
func (h *handler) saveSubscription(c *gin.Context) {
	var req subscriptionRequest
	if !bindJSON(c, &req) {
		return
	}
	p256dh, err1 := push.DecodeKey(req.Keys.P256dh)
	auth, err2 := push.DecodeKey(req.Keys.Auth)
	sub := push.Subscription{Endpoint: req.Endpoint, P256dh: p256dh, Auth: auth}
	if err := errors.Join(err1, err2); err != nil {
		abortWithError(c, http.StatusBadRequest, "the keys must be base64url")
		return
	}
	if err := sub.Check(); err != nil {
		abortWithError(c, http.StatusBadRequest, "invalid push subscription: "+err.Error())
		return
	}

	ctx := c.Request.Context()
	sess := c.MustGet(sessionKey).(store.Session)
	if err := h.db.SavePushSubscription(ctx, sess.TokenHash, store.PushSubscription{
		Endpoint: sub.Endpoint, P256dh: sub.P256dh, Auth: sub.Auth,
	}); err != nil {
		h.internalError(c, "save push subscription", err)
		return
	}

	if req.Test {
		if err := h.notifications.Test(ctx, sub); err != nil {
			h.log.Warn("test notification", "err", err)
			// It would not work either for new mail: better not keep it.
			if err := h.db.DeletePushSubscriptionOf(ctx, sess.TokenHash); err != nil {
				h.log.Warn("delete push subscription", "err", err)
			}
			// The push service's answer says why; it names no browser.
			abortWithCode(c, http.StatusBadGateway, "push_refused", "the push service refused the notification: "+err.Error(),
				map[string]any{"reason": err.Error()})
			return
		}
	}
	c.Status(http.StatusNoContent)
}

// deleteSubscription answers DELETE /api/push/subscription: no more
// notifications for this browser.
func (h *handler) deleteSubscription(c *gin.Context) {
	sess := c.MustGet(sessionKey).(store.Session)
	if err := h.db.DeletePushSubscriptionOf(c.Request.Context(), sess.TokenHash); err != nil {
		h.internalError(c, "delete push subscription", err)
		return
	}
	c.Status(http.StatusNoContent)
}
