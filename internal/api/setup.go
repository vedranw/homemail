package api

import (
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"sync"

	"github.com/gin-gonic/gin"

	"github.com/vedranw/homemail/internal/auth"
	"github.com/vedranw/homemail/internal/store"
)

// setupState is the setup code of a server that started without a user
// (see auth.NewSetupCode). With the code, the first user is created in the
// browser; after that the code is gone, and only logging in is left.
type setupState struct {
	mu   sync.Mutex
	code string // "" once there is a user, or if the server started with one
}

// take returns the code, "" if setup is over.
func (s *setupState) take() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.code
}

// done ends the setup for good.
func (s *setupState) done() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.code = ""
}

type setupRequest struct {
	Code     string `json:"code"`
	Username string `json:"username"`
	Password string `json:"password"`
}

type setupStatus struct {
	Needed bool `json:"needed"` // true: no user yet, the interface shows the setup form
}

// setupStatus answers GET /api/setup: is there a first user to create? The
// interface asks when nobody is logged in, to show the right form.
func (h *handler) setupStatus(c *gin.Context) {
	if h.setup.take() == "" {
		c.JSON(http.StatusOK, setupStatus{Needed: false})
		return
	}
	// The user may also have been made with "homemail passwd" meanwhile.
	n, err := h.db.CountUsers(c.Request.Context())
	if err != nil {
		h.internalError(c, "count users", err)
		return
	}
	if n > 0 {
		h.setup.done()
	}
	c.JSON(http.StatusOK, setupStatus{Needed: n == 0})
}

// createFirstUser answers POST /api/setup with {"code", "username",
// "password"}: with the right code it creates the first user and logs them
// in, like a login does. Wrong codes count like failed logins.
func (h *handler) createFirstUser(c *gin.Context) {
	var req setupRequest
	if !bindJSON(c, &req) {
		return
	}
	code := h.setup.take()
	if code == "" {
		abortWithCode(c, http.StatusConflict, "user_exists", "there is a user already; log in", nil)
		return
	}

	ip := c.ClientIP()
	if wait := h.logins.waitSetup(ip); wait > 0 {
		h.log.Warn("setup refused: too many wrong codes", "ip", ip)
		c.Header("Retry-After", strconv.Itoa(int(wait.Seconds())+1))
		abortWithCode(c, http.StatusTooManyRequests, "too_many_setup_codes",
			fmt.Sprintf("too many wrong codes; try again in %d minutes", minutes(wait)),
			map[string]any{"n": minutes(wait)})
		return
	}
	if !auth.CheckSetupCode(req.Code, code) {
		h.logins.failedSetup(ip)
		h.log.Warn("wrong setup code", "ip", ip)
		abortWithCode(c, http.StatusUnauthorized, "wrong_setup_code", "wrong setup code: take it from the server's log", nil)
		return
	}

	// The code is right: from here on, the answer may say what is wrong.
	username := store.NormalizeUsername(req.Username)
	if err := auth.CheckUsername(username); err != nil {
		abortWithCode(c, http.StatusBadRequest, "bad_username", err.Error(), nil)
		return
	}
	if err := auth.CheckNewPassword(req.Password); err != nil {
		abortBadPassword(c, err)
		return
	}
	hash, err := auth.HashPassword(req.Password)
	if err != nil {
		h.internalError(c, "hash password", err)
		return
	}
	ctx := c.Request.Context()
	user, err := h.db.CreateFirstUser(ctx, username, hash)
	if errors.Is(err, store.ErrUsersExist) {
		// Another browser was quicker, or "homemail passwd".
		h.setup.done()
		abortWithCode(c, http.StatusConflict, "user_exists", "there is a user already; log in", nil)
		return
	}
	if err != nil {
		h.internalError(c, "create first user", err)
		return
	}
	h.setup.done()
	h.logins.succeededSetup(ip)
	h.log.Info("first user created; the setup code no longer works", "username", user.Username, "ip", ip)
	h.startSession(c, user)
}
