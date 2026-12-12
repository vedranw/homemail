package api

import (
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"sync"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/vedranw/homemail/internal/auth"
	"github.com/vedranw/homemail/internal/store"
	"github.com/vedranw/homemail/internal/version"
)

const (
	// sessionCookie is the name of the cookie that holds the session token.
	sessionCookie = "session"
	// sessionKey is where requireLogin leaves the store.Session for the route.
	sessionKey = "session"
	// signedKey is set by requireLoginOrSignature for a request let through
	// by the signature in its address, without a login.
	signedKey = "signed"
	// extendAfter: a session is extended when it was last extended more than
	// this long ago, so a busy user does not cause a write per request.
	extendAfter = 24 * time.Hour
)

type loginRequest struct {
	Username string `json:"username"`
	Password string `json:"password"`
}

// userDTO is who is logged in, and the version of the server, which the
// interface shows in its menu. Only to someone logged in: a version tells
// an attacker which known bugs to try.
type userDTO struct {
	Username string `json:"username"`
	Version  string `json:"version"`
	Admin    bool   `json:"admin"` // may add and remove users
	// MustChangePassword: logged in with a temporary password; the user
	// chooses their own before anything else (PUT /api/me/password).
	MustChangePassword bool `json:"must_change_password"`
}

func toUserDTO(sess store.Session) userDTO {
	return userDTO{Username: sess.Username, Version: version.String(),
		Admin: sess.IsAdmin, MustChangePassword: sess.MustChangePassword}
}

// dummyHash is checked when the username is unknown. Checking a password
// takes about a tenth of a second; answering an unknown name at once would
// tell an attacker which names exist. sync.OnceValue computes it on first
// use, not at every program start.
var dummyHash = sync.OnceValue(func() string {
	h, err := auth.HashPassword("no user has this password")
	if err != nil {
		panic(err) // only if the system has no randomness, at which point nothing works
	}
	return h
})

// login answers POST /api/login with {"username": ..., "password": ...}. On
// success it starts a session, see startSession.
func (h *handler) login(c *gin.Context) {
	var req loginRequest
	if !bindJSON(c, &req) {
		return
	}
	ctx := c.Request.Context()

	// Too many failed logins from this address, or for this name: wait,
	// without even checking the password.
	ip, name := c.ClientIP(), store.NormalizeUsername(req.Username)
	if wait := h.logins.wait(ip, name); wait > 0 {
		h.log.Warn("login refused: too many failed logins", "username", name, "ip", ip)
		c.Header("Retry-After", strconv.Itoa(int(wait.Seconds())+1))
		abortWithCode(c, http.StatusTooManyRequests, "too_many_logins",
			fmt.Sprintf("too many failed logins; try again in %d minutes", minutes(wait)),
			map[string]any{"n": minutes(wait)})
		return
	}
	// One of a few password checks at a time; the others wait.
	select {
	case h.logins.checks <- struct{}{}:
		defer func() { <-h.logins.checks }()
	case <-ctx.Done():
		return
	}

	user, err := h.db.GetUser(ctx, req.Username)
	hash := user.PasswordHash
	switch {
	case errors.Is(err, store.ErrNotFound):
		hash = dummyHash()
	case err != nil:
		h.internalError(c, "get user", err)
		return
	}
	ok, err := auth.CheckPassword(req.Password, hash)
	if err != nil {
		h.internalError(c, "check password", err)
		return
	}
	if !ok || user.ID == 0 {
		// The same answer for a wrong name and a wrong password: which of the
		// two was wrong is none of the asker's business.
		h.logins.failed(ip, name)
		h.log.Warn("failed login", "username", name, "ip", ip)
		abortWithCode(c, http.StatusUnauthorized, "wrong_login", "wrong username or password", nil)
		return
	}
	h.logins.succeeded(ip, name)

	if h.startSession(c, user) {
		h.log.Info("login", "username", user.Username, "ip", ip)
	}
}

// startSession logs user in on this browser and answers with the user: a
// new random token goes to the browser in a cookie, and its hash into the
// database. It reports whether that worked; if not, it has answered 500.
func (h *handler) startSession(c *gin.Context, user store.User) bool {
	token, err := auth.NewSessionToken()
	if err != nil {
		h.internalError(c, "new session token", err)
		return false
	}
	expires := time.Now().Add(auth.SessionLifetime)
	if err := h.db.CreateSession(c.Request.Context(), auth.HashToken(token), user.ID, expires, c.Request.UserAgent()); err != nil {
		h.internalError(c, "create session", err)
		return false
	}
	h.setSessionCookie(c, token, expires)
	c.JSON(http.StatusOK, toUserDTO(store.Session{UserID: user.ID, Username: user.Username,
		IsAdmin: user.IsAdmin, MustChangePassword: user.MustChangePassword}))
	return true
}

// logout answers POST /api/logout: it ends this browser's session and tells
// the browser to forget the cookie.
func (h *handler) logout(c *gin.Context) {
	if token, err := c.Cookie(sessionCookie); err == nil && token != "" {
		if err := h.db.DeleteSession(c.Request.Context(), auth.HashToken(token)); err != nil {
			h.internalError(c, "delete session", err)
			return
		}
	}
	h.clearSessionCookie(c)
	c.Status(http.StatusNoContent)
}

// logoutEverywhere answers POST /api/logout/everywhere: it ends every
// session of the user, on every device, this one included. For a phone that
// was lost, or a login on a computer that was not one's own.
func (h *handler) logoutEverywhere(c *gin.Context) {
	sess := c.MustGet(sessionKey).(store.Session)
	n, err := h.db.DeleteUserSessions(c.Request.Context(), sess.Username)
	if err != nil {
		h.internalError(c, "delete sessions", err)
		return
	}
	h.clearSessionCookie(c)
	h.log.Info("logged out everywhere", "username", sess.Username, "sessions", n, "ip", c.ClientIP())
	c.JSON(http.StatusOK, logoutEverywhereResponse{Sessions: n})
}

type logoutEverywhereResponse struct {
	Sessions int `json:"sessions"` // how many logins ended, this one included
}

// currentSession is the login of the request, which requireLogin found.
func currentSession(c *gin.Context) store.Session {
	return c.MustGet(sessionKey).(store.Session)
}

// me answers GET /api/me with who is logged in; the interface asks it to
// decide between the login form and the mail.
func (h *handler) me(c *gin.Context) {
	c.JSON(http.StatusOK, toUserDTO(currentSession(c)))
}

// requireLogin lets a request through only with a valid session cookie, and
// answers 401 otherwise. It also extends the session, about once a day, so
// that someone who uses the client stays logged in.
func (h *handler) requireLogin(c *gin.Context) {
	token, err := c.Cookie(sessionCookie)
	if err != nil || token == "" {
		abortWithError(c, http.StatusUnauthorized, "not logged in")
		return
	}
	ctx := c.Request.Context()
	hash := auth.HashToken(token)

	sess, err := h.db.GetSession(ctx, hash)
	if errors.Is(err, store.ErrNotFound) { // expired, logged out, or made up
		h.clearSessionCookie(c)
		abortWithError(c, http.StatusUnauthorized, "not logged in")
		return
	}
	if err != nil {
		h.internalError(c, "get session", err)
		return
	}

	if time.Until(sess.ExpiresAt) < auth.SessionLifetime-extendAfter {
		expires := time.Now().Add(auth.SessionLifetime)
		if err := h.db.ExtendSession(ctx, hash, expires); err != nil {
			h.log.Warn("extend session", "err", err) // the session still works
		} else {
			sess.ExpiresAt = expires
			h.setSessionCookie(c, token, expires)
		}
	}

	// A temporary password opens nothing but the way to a password of
	// one's own.
	if sess.MustChangePassword && !passwordChangeRoutes[c.FullPath()] {
		abortWithCode(c, http.StatusForbidden, "password_change_required", "choose a password of your own first", nil)
		return
	}
	c.Set(sessionKey, sess)
	c.Next()
}

// setSessionCookie gives the browser the session token. The flags matter:
//   - HttpOnly: JavaScript cannot read the cookie, so even a script slipped
//     into the page could not steal the session.
//   - SameSite=Lax: the browser leaves the cookie off requests other sites
//     start in the background, one more guard against CSRF.
//   - Secure: over HTTPS, the cookie is never sent over plain HTTP. That is
//     also behind a reverse proxy that takes the TLS off, see secureCookie.
func (h *handler) setSessionCookie(c *gin.Context, token string, expires time.Time) {
	http.SetCookie(c.Writer, &http.Cookie{
		Name:     sessionCookie,
		Value:    token,
		Path:     "/",
		Expires:  expires,
		MaxAge:   int(time.Until(expires).Seconds()),
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
		Secure:   h.secureCookie(c),
	})
}

// clearSessionCookie tells the browser to delete the cookie.
func (h *handler) clearSessionCookie(c *gin.Context) {
	http.SetCookie(c.Writer, &http.Cookie{
		Name:     sessionCookie,
		Value:    "",
		Path:     "/",
		MaxAge:   -1,
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
		Secure:   h.secureCookie(c),
	})
}

// secureCookie reports whether the request came over https: straight to
// this server, or to an https PUBLIC_URL through a reverse proxy, which
// passes it on in plain HTTP on this machine.
func (h *handler) secureCookie(c *gin.Context) bool {
	return c.Request.TLS != nil || h.hosts.secure(c.Request.Host)
}
