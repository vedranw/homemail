package api

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"sync/atomic"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/vedranw/homemail/internal/accounts"
	"github.com/vedranw/homemail/internal/mail"
	"github.com/vedranw/homemail/internal/search"
	"github.com/vedranw/homemail/internal/store"
)

// addAccountTimeout bounds adding an account: logging in to both of its
// servers to check the password, which with a slow one takes a while.
const addAccountTimeout = time.Minute

// Account is one mail account and what the API works with it through.
type Account struct {
	ID         int64
	Email      string
	Name       string
	FromConfig bool // set up in .env, not added here
	// Owner is the user whose account it is, the only one who sees it; 0
	// for none yet, which the admins see (see sees).
	Owner   int64
	Servers accounts.Servers
	// SaveSent is whether a copy of what is sent goes into Sent
	// (accounts.Account.SavesSent); PATCH /api/accounts/:id changes it.
	SaveSent atomic.Bool

	Self     mail.Address // the user's own address in this account
	Connect  Connect      // for changes on the mail server
	Download Connect      // for attachments left on the server; nil uses Connect
	Mailer   Mailer       // sends from this account
	Sync     SyncRunner
	Older    FetchOlder // nil: older mail cannot be fetched
	Stats    Stats      // nil: no dashboard
	Calendar Calendar   // changes its calendars; nil: it has none
	// SearchServer searches the mail server for messages that are not
	// stored; nil: it cannot.
	SearchServer SearchServer
}

// SearchServer asks the account's mail server for the messages that match q
// and are older than what the sync stored, and stores up to max of them,
// newest first. It says how many it stored and whether it left more.
type SearchServer func(ctx context.Context, q search.Query, max int) (stored int, more bool, err error)

// Accounts is the mail accounts the server works for. Tests replace it with
// a fake.
type Accounts interface {
	// List returns every account, the one in .env first.
	List() []*Account
	// Get returns the account with the id, or false.
	Get(id int64) (*Account, bool)
	// Add checks that a new account can log in to its servers, stores it
	// and starts syncing it. Its errors wrap accounts.ErrInvalid,
	// accounts.ErrNoKey, accounts.ErrLogin or store.ErrExists.
	Add(ctx context.Context, in accounts.Input) (*Account, error)
	// Remove stops the account's work and deletes it with its local copy
	// of the mail; nothing changes on the mail server. Its errors wrap
	// accounts.ErrFromConfig or store.ErrNotFound.
	Remove(ctx context.Context, id int64) error
	// Discover returns where the mail of an address probably is, and who
	// runs it.
	Discover(ctx context.Context, email string) (accounts.Discovery, error)
	// Reorder puts the accounts in the order of ids, for List and for the
	// next start. ids must name each account once; else its error wraps
	// accounts.ErrBadOrder.
	Reorder(ctx context.Context, ids []int64) error
}

// sees reports whether the request may see the account: the logged-in
// user's own, or for an admin one that belongs to nobody yet (the account
// in .env before the first user). An attachment asked for with a signed
// address has no login; the signature, made for the owner, is the proof.
func sees(c *gin.Context, a *Account) bool {
	if c.GetBool(signedKey) {
		return true
	}
	v, ok := c.Get(sessionKey)
	if !ok {
		return false
	}
	sess := v.(store.Session)
	return a.Owner == sess.UserID || (a.Owner == 0 && sess.IsAdmin)
}

// myAccounts returns the accounts the logged-in user sees, in their order.
func (h *handler) myAccounts(c *gin.Context) []*Account {
	var mine []*Account
	for _, a := range h.accounts.List() {
		if sees(c, a) {
			mine = append(mine, a)
		}
	}
	return mine
}

// myAccount returns the account with the id if the logged-in user sees it.
// Another user's account does not exist as far as they are concerned.
func (h *handler) myAccount(c *gin.Context, id int64) (*Account, bool) {
	a, ok := h.accounts.Get(id)
	if !ok || !sees(c, a) {
		return nil, false
	}
	return a, true
}

// queryAccount returns the account named by ?account=, or without it the
// first one, from .env: what every route meant before there were more. On
// failure it has answered, and the caller just returns.
func (h *handler) queryAccount(c *gin.Context) (*Account, bool) {
	v := c.Query("account")
	if v == "" {
		list := h.myAccounts(c)
		if len(list) == 0 {
			abortWithCode(c, http.StatusNotFound, "no_account", "no account", nil)
			return nil, false
		}
		return list[0], true
	}
	id, err := strconv.ParseInt(v, 10, 64)
	if err != nil || id < 1 {
		abortWithError(c, http.StatusBadRequest, "invalid account id")
		return nil, false
	}
	a, ok := h.myAccount(c, id)
	if !ok {
		abortWithCode(c, http.StatusNotFound, "account_not_found", "account not found", nil)
		return nil, false
	}
	return a, true
}

// loadMailbox returns the mailbox with the id and the account it belongs
// to. A mailbox of an account the server does not run, removed or left out
// for want of its key, does not exist as far as the API is concerned. On
// failure it has answered, and the caller just returns.
func (h *handler) loadMailbox(c *gin.Context, id int64) (store.Mailbox, *Account, bool) {
	mb, err := h.db.MailboxByID(c.Request.Context(), id)
	if errors.Is(err, store.ErrNotFound) {
		abortWithCode(c, http.StatusNotFound, "mailbox_not_found", "mailbox not found", nil)
		return store.Mailbox{}, nil, false
	}
	if err != nil {
		h.internalError(c, "get mailbox", err)
		return store.Mailbox{}, nil, false
	}
	a, ok := h.myAccount(c, mb.AccountID)
	if !ok {
		abortWithCode(c, http.StatusNotFound, "mailbox_not_found", "mailbox not found", nil)
		return store.Mailbox{}, nil, false
	}
	return mb, a, true
}

// listAccounts answers GET /api/accounts with the logged-in user's
// accounts, in their order.
func (h *handler) listAccounts(c *gin.Context) {
	list := h.myAccounts(c)
	resp := accountsResponse{Accounts: make([]accountDTO, len(list))}
	for i, a := range list {
		resp.Accounts[i] = toAccountDTO(a)
	}
	c.JSON(http.StatusOK, resp)
}

// orderRequest is the body of PUT /api/accounts/order.
type orderRequest struct {
	IDs []int64 `json:"ids"` // every account, the first first
}

// orderAccounts answers PUT /api/accounts/order: it puts the accounts in
// the order given, for every device, and answers with the list as GET
// /api/accounts does.
func (h *handler) orderAccounts(c *gin.Context) {
	var req orderRequest
	if !bindJSON(c, &req) {
		return
	}
	// The order is of the user's own accounts; the others' keep their
	// places among all of them.
	all := h.accounts.List()
	var have []int64
	for _, a := range all {
		if sees(c, a) {
			have = append(have, a.ID)
		}
	}
	if err := accounts.CheckOrder(have, req.IDs); err != nil {
		abortWithCode(c, http.StatusConflict, "bad_order", err.Error(), nil)
		return
	}
	order := make([]int64, len(all))
	next := 0
	for i, a := range all {
		if sees(c, a) {
			order[i] = req.IDs[next]
			next++
		} else {
			order[i] = a.ID
		}
	}
	err := h.accounts.Reorder(c.Request.Context(), order)
	switch {
	case errors.Is(err, accounts.ErrBadOrder):
		abortWithCode(c, http.StatusConflict, "bad_order", err.Error(), nil)
		return
	case err != nil:
		h.internalError(c, "order accounts", err)
		return
	}
	h.listAccounts(c)
}

// guessServers answers GET /api/accounts/guess?email=... with where the mail
// of the address probably is and who runs it, with what it takes to log in
// there: the wizard that adds an account shows it.
func (h *handler) guessServers(c *gin.Context) {
	d, err := h.accounts.Discover(c.Request.Context(), c.Query("email"))
	if err != nil {
		abortWithCode(c, http.StatusBadRequest, "not_an_address", "not an e-mail address", nil)
		return
	}
	c.JSON(http.StatusOK, discoveryDTO{Servers: toServersDTO(d.Servers), Provider: toProviderDTO(d.Provider)})
}

// addAccountRequest is the body of POST /api/accounts. Only email and
// password are needed; the servers are guessed when left out.
type addAccountRequest struct {
	Email        string `json:"email"`
	Password     string `json:"password"`
	Name         string `json:"name"`
	Username     string `json:"username"` // for logging in, if not the address
	IMAPHost     string `json:"imap_host"`
	IMAPPort     int    `json:"imap_port"`
	SMTPHost     string `json:"smtp_host"`
	SMTPPort     int    `json:"smtp_port"`
	SMTPSecurity string `json:"smtp_security"` // tls, starttls or plain
}

// addAccount answers POST /api/accounts. It logs in to both servers first
// and stores nothing if either refuses; then it stores the account, with
// the password encrypted, and starts syncing it. It answers 201 with the
// account.
func (h *handler) addAccount(c *gin.Context) {
	var req addAccountRequest
	if !bindJSON(c, &req) {
		return
	}
	ctx, cancel := context.WithTimeout(c.Request.Context(), addAccountTimeout)
	defer cancel()

	a, err := h.accounts.Add(ctx, accounts.Input{
		Owner: currentSession(c).UserID,
		Email: req.Email, Password: req.Password, Name: req.Name, Username: req.Username,
		IMAPHost: req.IMAPHost, IMAPPort: req.IMAPPort,
		SMTPHost: req.SMTPHost, SMTPPort: req.SMTPPort, SMTPSecurity: req.SMTPSecurity,
	})
	switch {
	case errors.Is(err, accounts.ErrInvalid):
		abortWithError(c, http.StatusBadRequest, err.Error())
	case errors.Is(err, store.ErrExists):
		abortWithCode(c, http.StatusConflict, "account_exists", "this address is added already", nil)
	case errors.Is(err, accounts.ErrLogin):
		// How each server answered, and what that means, so the wizard can
		// say what to fix. The servers' own answers ("Invalid credentials")
		// name the user's own servers and never hold the password.
		h.log.Warn("add account: login failed", "err", err)
		resp := loginFailedResponse{Error: err.Error(), IMAP: loginCheckDTO{OK: true}, SMTP: loginCheckDTO{OK: true}}
		var login *accounts.LoginError
		if errors.As(err, &login) {
			resp.IMAP, resp.SMTP = toLoginCheckDTO(login.IMAP), toLoginCheckDTO(login.SMTP)
		}
		c.AbortWithStatusJSON(http.StatusUnprocessableEntity, resp)
	case errors.Is(err, accounts.ErrNoKey):
		abortWithCode(c, http.StatusServiceUnavailable, "no_secret_key", accounts.ErrNoKey.Error(), nil)
	case err != nil:
		h.internalError(c, "add account", err)
	default:
		h.log.Info("account added", "account", a.ID)
		c.JSON(http.StatusCreated, toAccountDTO(a))
	}
}

// accountChange is the body of PATCH /api/accounts/:id.
type accountChange struct {
	SaveSent *bool `json:"save_sent"`
}

// updateAccount answers PATCH /api/accounts/:id: it changes a setting of
// the account, and answers with it as GET /api/accounts lists it.
func (h *handler) updateAccount(c *gin.Context) {
	id, ok := pathID(c, "invalid account id")
	if !ok {
		return
	}
	a, mine := h.myAccount(c, id)
	if !mine {
		abortWithCode(c, http.StatusNotFound, "account_not_found", "account not found", nil)
		return
	}
	var req accountChange
	if !bindJSON(c, &req) {
		return
	}
	if req.SaveSent == nil {
		abortWithError(c, http.StatusBadRequest, "nothing to change: give save_sent")
		return
	}
	err := h.db.SetSaveSent(c.Request.Context(), a.ID, *req.SaveSent)
	if errors.Is(err, store.ErrNotFound) {
		abortWithCode(c, http.StatusNotFound, "account_not_found", "account not found", nil)
		return
	}
	if err != nil {
		h.internalError(c, "change account", err)
		return
	}
	a.SaveSent.Store(*req.SaveSent)
	c.JSON(http.StatusOK, toAccountDTO(a))
}

// removeAccount answers DELETE /api/accounts/:id. It stops syncing the
// account and deletes it with everything stored of it; nothing changes on
// the mail server. The account in .env cannot be removed here.
func (h *handler) removeAccount(c *gin.Context) {
	id, ok := pathID(c, "invalid account id")
	if !ok {
		return
	}
	// Another user's account is not there for this one. One that is stored
	// but does not run, for want of the right SECRET_KEY, is nobody's to
	// see; only an admin removes it.
	if a, running := h.accounts.Get(id); (running && !sees(c, a)) || (!running && !currentSession(c).IsAdmin) {
		abortWithCode(c, http.StatusNotFound, "account_not_found", "account not found", nil)
		return
	}
	err := h.accounts.Remove(c.Request.Context(), id)
	switch {
	case errors.Is(err, store.ErrNotFound):
		abortWithCode(c, http.StatusNotFound, "account_not_found", "account not found", nil)
	case errors.Is(err, accounts.ErrFromConfig):
		abortWithCode(c, http.StatusConflict, "from_config", accounts.ErrFromConfig.Error(), nil)
	case err != nil:
		h.internalError(c, "remove account", err)
	default:
		h.log.Info("account removed", "account", id)
		c.Status(http.StatusNoContent)
	}
}
