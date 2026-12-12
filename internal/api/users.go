package api

import (
	"errors"
	"net/http"
	"strconv"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/vedranw/homemail/internal/accounts"
	"github.com/vedranw/homemail/internal/auth"
	"github.com/vedranw/homemail/internal/store"
)

// Each user has mail of their own. The first user is the admin: they add
// users, each with a temporary password the server makes, which the admin
// passes on and the user replaces at the first login.

// passwordChangeRoutes are all a login with a temporary password may use:
// to say who it is, and to choose a password of its own.
var passwordChangeRoutes = map[string]bool{
	"/api/me":          true,
	"/api/me/password": true,
}

// abortBadPassword answers 400 with why a new password is refused.
func abortBadPassword(c *gin.Context, err error) {
	code, params := "password_too_short", map[string]any{"n": auth.MinPasswordLen}
	if errors.Is(err, auth.ErrPasswordTooLong) {
		code, params = "password_too_long", map[string]any{"n": auth.MaxPasswordLen}
	}
	abortWithCode(c, http.StatusBadRequest, code, err.Error(), params)
}

// passwordRequest is the body of PUT /api/me/password.
type passwordRequest struct {
	Current string `json:"current"` // not needed when the password is a temporary one
	New     string `json:"new"`
}

// changePassword answers PUT /api/me/password: the logged-in user sets a
// password of their own. It ends their other logins and answers with who
// they are, as GET /api/me does. Changing a password of one's own asks for
// it first, so a browser left logged in is not enough; a temporary one was
// typed at the login just before.
func (h *handler) changePassword(c *gin.Context) {
	var req passwordRequest
	if !bindJSON(c, &req) {
		return
	}
	sess := currentSession(c)
	ctx := c.Request.Context()
	user, err := h.db.GetUserByID(ctx, sess.UserID)
	if err != nil {
		h.internalError(c, "get user", err)
		return
	}
	if !sess.MustChangePassword {
		// The same limit as for logins: this is a way to try passwords too.
		ip := c.ClientIP()
		if wait := h.logins.wait(ip, user.Username); wait > 0 {
			c.Header("Retry-After", strconv.Itoa(int(wait.Seconds())+1))
			abortWithCode(c, http.StatusTooManyRequests, "too_many_logins",
				"too many wrong passwords; try again later", map[string]any{"n": minutes(wait)})
			return
		}
		ok, err := auth.CheckPassword(req.Current, user.PasswordHash)
		if err != nil {
			h.internalError(c, "check password", err)
			return
		}
		if !ok {
			h.logins.failed(ip, user.Username)
			abortWithCode(c, http.StatusForbidden, "wrong_password", "the current password is not right", nil)
			return
		}
	}
	if err := auth.CheckNewPassword(req.New); err != nil {
		abortBadPassword(c, err)
		return
	}
	if same, _ := auth.CheckPassword(req.New, user.PasswordHash); same {
		abortWithCode(c, http.StatusBadRequest, "same_password", "choose a new password, not the one in use", nil)
		return
	}
	hash, err := auth.HashPassword(req.New)
	if err != nil {
		h.internalError(c, "hash password", err)
		return
	}
	ended, err := h.db.ChangePassword(ctx, user.ID, hash, sess.TokenHash)
	if err != nil {
		h.internalError(c, "change password", err)
		return
	}
	h.log.Info("password changed", "username", user.Username, "other_logins_ended", ended, "ip", c.ClientIP())
	sess.MustChangePassword = false
	c.JSON(http.StatusOK, toUserDTO(sess))
}

// requireAdmin lets only an admin through; it runs after requireLogin.
func (h *handler) requireAdmin(c *gin.Context) {
	if !currentSession(c).IsAdmin {
		abortWithCode(c, http.StatusForbidden, "not_admin", "only an admin may do this", nil)
		return
	}
	c.Next()
}

// listedUserDTO is a user as the admin's list shows them.
type listedUserDTO struct {
	ID                 int64     `json:"id"`
	Username           string    `json:"username"`
	Admin              bool      `json:"admin"`
	MustChangePassword bool      `json:"must_change_password"` // has not logged in since a temporary password
	Accounts           int       `json:"accounts"`
	CreatedAt          time.Time `json:"created_at"`
}

func toListedUserDTO(u store.User) listedUserDTO {
	return listedUserDTO{ID: u.ID, Username: u.Username, Admin: u.IsAdmin,
		MustChangePassword: u.MustChangePassword, Accounts: u.Accounts, CreatedAt: u.CreatedAt}
}

type usersResponse struct {
	Users []listedUserDTO `json:"users"`
}

// listUsers answers GET /api/users with every user, the oldest first.
func (h *handler) listUsers(c *gin.Context) {
	list, err := h.db.ListUsers(c.Request.Context())
	if err != nil {
		h.internalError(c, "list users", err)
		return
	}
	resp := usersResponse{Users: make([]listedUserDTO, len(list))}
	for i, u := range list {
		resp.Users[i] = toListedUserDTO(u)
	}
	c.JSON(http.StatusOK, resp)
}

// newUserRequest is the body of POST /api/users.
type newUserRequest struct {
	Username string `json:"username"`
}

// temporaryPasswordResponse carries a temporary password, the only time
// the server says it: it keeps only the hash.
type temporaryPasswordResponse struct {
	User     listedUserDTO `json:"user"`
	Password string        `json:"password"`
}

// newTemporaryPassword makes a temporary password and its hash. On failure
// it has answered.
func (h *handler) newTemporaryPassword(c *gin.Context) (password, hash string, ok bool) {
	password, err := auth.NewTemporaryPassword()
	if err == nil {
		hash, err = auth.HashPassword(password)
	}
	if err != nil {
		h.internalError(c, "make a password", err)
		return "", "", false
	}
	return password, hash, true
}

// createUser answers POST /api/users with 201 and the new user with a
// temporary password, which they must change at the first login. They
// start without mail and add their accounts themselves.
func (h *handler) createUser(c *gin.Context) {
	var req newUserRequest
	if !bindJSON(c, &req) {
		return
	}
	username := store.NormalizeUsername(req.Username)
	if err := auth.CheckUsername(username); err != nil {
		abortWithCode(c, http.StatusBadRequest, "bad_username", err.Error(), nil)
		return
	}
	password, hash, ok := h.newTemporaryPassword(c)
	if !ok {
		return
	}
	user, err := h.db.CreateUser(c.Request.Context(), username, hash)
	if errors.Is(err, store.ErrExists) {
		abortWithCode(c, http.StatusConflict, "user_exists_already", "there is a user of that name", map[string]any{"name": username})
		return
	}
	if err != nil {
		h.internalError(c, "create user", err)
		return
	}
	h.log.Info("user added", "username", user.Username, "by", currentSession(c).Username)
	c.JSON(http.StatusCreated, temporaryPasswordResponse{User: toListedUserDTO(user), Password: password})
}

// pathUser reads the :id of the path as a user other than the one logged
// in: an admin changes their own password the usual way, and does not
// delete themselves. On failure it has answered.
func (h *handler) pathUser(c *gin.Context) (store.User, bool) {
	id, ok := pathID(c, "invalid user id")
	if !ok {
		return store.User{}, false
	}
	if id == currentSession(c).UserID {
		abortWithCode(c, http.StatusConflict, "own_user", "not for your own user", nil)
		return store.User{}, false
	}
	user, err := h.db.GetUserByID(c.Request.Context(), id)
	if errors.Is(err, store.ErrNotFound) {
		abortWithCode(c, http.StatusNotFound, "user_not_found", "user not found", nil)
		return store.User{}, false
	}
	if err != nil {
		h.internalError(c, "get user", err)
		return store.User{}, false
	}
	return user, true
}

// resetPassword answers POST /api/users/:id/password, for a user who forgot
// theirs: a new temporary password, and every login they have ends.
func (h *handler) resetPassword(c *gin.Context) {
	user, ok := h.pathUser(c)
	if !ok {
		return
	}
	password, hash, ok := h.newTemporaryPassword(c)
	if !ok {
		return
	}
	if err := h.db.ResetPassword(c.Request.Context(), user.ID, hash); err != nil {
		h.internalError(c, "reset password", err)
		return
	}
	user.MustChangePassword = true
	h.log.Info("password reset", "username", user.Username, "by", currentSession(c).Username)
	c.JSON(http.StatusOK, temporaryPasswordResponse{User: toListedUserDTO(user), Password: password})
}

// deleteUser answers DELETE /api/users/:id: the user goes, with their
// logins, their accounts and the mail stored of those. Nothing changes on
// the mail servers.
func (h *handler) deleteUser(c *gin.Context) {
	user, ok := h.pathUser(c)
	if !ok {
		return
	}
	ctx := c.Request.Context()
	// Their accounts stop first: a sync must not write into mail that is
	// being deleted.
	for _, a := range h.accounts.List() {
		if a.Owner != user.ID {
			continue
		}
		err := h.accounts.Remove(ctx, a.ID)
		if errors.Is(err, accounts.ErrFromConfig) {
			abortWithCode(c, http.StatusConflict, "from_config", "this user's account is set up in .env; take it out of .env first", nil)
			return
		}
		if err != nil && !errors.Is(err, store.ErrNotFound) {
			h.internalError(c, "remove account of user", err)
			return
		}
	}
	if err := h.db.DeleteUser(ctx, user.ID); err != nil && !errors.Is(err, store.ErrNotFound) {
		h.internalError(c, "delete user", err)
		return
	}
	h.log.Info("user removed", "username", user.Username, "by", currentSession(c).Username)
	c.Status(http.StatusNoContent)
}
