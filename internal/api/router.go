// Package api serves the mail stored in the database as a JSON HTTP API.
package api

import (
	"context"
	"io"
	"io/fs"
	"log/slog"
	"net/http"
	"net/url"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/vedranw/homemail/internal/actions"
	"github.com/vedranw/homemail/internal/events"
	"github.com/vedranw/homemail/internal/imap"
	"github.com/vedranw/homemail/internal/search"
	"github.com/vedranw/homemail/internal/sender"
	"github.com/vedranw/homemail/internal/store"
	"github.com/vedranw/homemail/internal/syncer"
	"github.com/vedranw/homemail/internal/unsubscribe"
	"github.com/vedranw/homemail/internal/update"
)

// pingTimeout bounds the database check in /api/health, so a hanging
// database makes the health check fail instead of hang.
const pingTimeout = 2 * time.Second

// Store is the part of the database the API needs. It grows with every route
// that needs more; tests replace it with a fake.
type Store interface {
	Ping(ctx context.Context) error
	SetSaveSent(ctx context.Context, accountID int64, on bool) error
	ListMailboxes(ctx context.Context, accountID int64) ([]store.MailboxStats, error)
	MailboxByID(ctx context.Context, id int64) (store.Mailbox, error)
	SetMailboxColor(ctx context.Context, id int64, color string) error
	ListMessages(ctx context.Context, mailboxID int64, limit int, after store.Cursor) ([]store.MessageSummary, error)
	ListArchived(ctx context.Context, mailboxID int64, limit int, after store.Cursor) ([]store.MessageSummary, error)
	ListOutgoing(ctx context.Context, mailboxID int64, limit int, after store.Cursor) ([]store.MessageSummary, error)
	Search(ctx context.Context, accountIDs []int64, q search.Query, limit int, after store.Cursor) ([]store.SearchResult, error)
	GetMessage(ctx context.Context, id int64) (*store.StoredMessage, error)
	LabelsOf(ctx context.Context, id int64) ([]int64, error)
	AccountsOf(ctx context.Context, ids []int64) (map[int64]int64, error)
	GetRaw(ctx context.Context, id int64) ([]byte, error)
	AttachmentContent(ctx context.Context, messageID int64, index int) ([]byte, error)
	SetAttachmentContent(ctx context.Context, messageID int64, index int, content []byte) error

	ReadBy(ctx context.Context, accountID int64, messageID string) ([]store.ReadReceipt, error)
	NewsletterLink(ctx context.Context, accountID int64, key string) (store.UnsubscribeLink, error)
	MarkUnsubscribed(ctx context.Context, accountID int64, key, how string) error
	ReceiptAnswered(ctx context.Context, accountID int64, messageID string) (bool, error)
	AnswerReceipt(ctx context.Context, accountID int64, messageID string, sent bool) (bool, error)
	ForgetReceiptAnswer(ctx context.Context, accountID int64, messageID string) error

	GetUser(ctx context.Context, username string) (store.User, error)
	GetUserByID(ctx context.Context, id int64) (store.User, error)
	CountUsers(ctx context.Context) (int, error)
	CreateFirstUser(ctx context.Context, username, hash string) (store.User, error)
	CreateUser(ctx context.Context, username, hash string) (store.User, error)
	ListUsers(ctx context.Context) ([]store.User, error)
	ResetPassword(ctx context.Context, id int64, hash string) error
	ChangePassword(ctx context.Context, id int64, hash string, keepSession []byte) (int, error)
	DeleteUser(ctx context.Context, id int64) error
	CreateSession(ctx context.Context, tokenHash []byte, userID int64, expires time.Time, userAgent string) error
	GetSession(ctx context.Context, tokenHash []byte) (store.Session, error)
	ExtendSession(ctx context.Context, tokenHash []byte, expires time.Time) error
	DeleteSession(ctx context.Context, tokenHash []byte) error
	DeleteUserSessions(ctx context.Context, username string) (int, error)

	BlockedSenders(ctx context.Context, userID int64) ([]store.BlockedSender, error)
	BlockSender(ctx context.Context, userID int64, sender string) (store.BlockedSender, error)
	UnblockSender(ctx context.Context, userID, id int64) error
	InInboxFrom(ctx context.Context, accountID int64, sender string) ([]int64, error)

	ListCalendars(ctx context.Context, accountIDs []int64) ([]store.Calendar, error)
	EventsBetween(ctx context.Context, accountIDs []int64, from, to time.Time) ([]store.CalendarEvent, error)
	GetCalendar(ctx context.Context, id int64) (store.Calendar, error)
	GetEvent(ctx context.Context, id int64) (store.CalendarEvent, store.Calendar, error)
	EventsWithUID(ctx context.Context, accountID int64, uid string) ([]store.CalendarEvent, error)

	SavePushSubscription(ctx context.Context, sessionHash []byte, sub store.PushSubscription) error
	DeletePushSubscriptionOf(ctx context.Context, sessionHash []byte) error
}

// Actions changes messages, first on the mail server and then in the
// database. It grows with every route that needs more.
type Actions interface {
	SetFlag(ctx context.Context, id int64, flag string, on bool) error
	Move(ctx context.Context, id int64, dest string) error
	Delete(ctx context.Context, id int64) (string, error)
	Archive(ctx context.Context, id int64) (string, error)
	SaveSent(ctx context.Context, msg []byte, date time.Time) (string, error)
	Mailboxes(ctx context.Context) ([]imap.MailboxInfo, error)
	ReadPart(ctx context.Context, id int64, part string, read func(io.Reader) error) error
	DeleteForever(ctx context.Context, id int64) error
	Empty(ctx context.Context, mailboxID int64) (int, error)
	CreateLabel(ctx context.Context, name string) (store.Mailbox, error)
	RenameLabel(ctx context.Context, mailboxID int64, newName string) (store.Mailbox, error)
	DeleteLabel(ctx context.Context, mailboxID int64) error
	ChangeLabels(ctx context.Context, id int64, add, remove []int64) (actions.LabelChange, error)

	SetFlagOf(ctx context.Context, ids []int64, flag string, on bool) ([]int64, actions.Failures)
	MoveOf(ctx context.Context, ids []int64, dest string) ([]int64, actions.Failures)
	DeleteOf(ctx context.Context, ids []int64) ([]int64, actions.Failures, string)
	SpamOf(ctx context.Context, ids []int64) ([]int64, actions.Failures, string)
	ArchiveOf(ctx context.Context, ids []int64) ([]int64, actions.Failures, string)
	DeleteForeverOf(ctx context.Context, ids []int64) ([]int64, actions.Failures)
	ChangeLabelsOf(ctx context.Context, ids []int64, add, remove []int64) (map[int64]actions.LabelChange, actions.Failures)
}

// Connect opens a connection to the mail server for one request. It returns
// Actions working over it and a function that closes it, which the caller
// must call. Tests replace it with a fake.
type Connect func(ctx context.Context) (Actions, func(), error)

// Mailer delivers a finished message over SMTP. Tests replace it with a fake,
// so no test ever sends real mail.
type Mailer interface {
	Send(ctx context.Context, from string, to []string, msg []byte) error
}

// SyncRunner runs syncs in the background, one at a time.
type SyncRunner interface {
	Start() bool // false if one is already running
	Status() syncer.Status
}

// The real types must satisfy the interfaces; this fails to compile if not.
var (
	_ Store      = (*store.Store)(nil)
	_ Actions    = (*actions.Actions)(nil)
	_ Mailer     = (*sender.Sender)(nil)
	_ SyncRunner = (*syncer.Runner)(nil)
)

// Options is what the API is built from.
type Options struct {
	Store    Store
	Accounts Accounts       // the mail accounts and what each works through
	Web      fs.FS          // the browser interface, served at /; nil for none
	Events   *events.Broker // news for GET /api/events; nil for none
	// Notifications tells browsers about new mail; nil for none.
	Notifications Notifications
	Log           *slog.Logger
	// PublicURLs are where the interface is reached from other devices,
	// through a reverse proxy or Tailscale (config.HTTP.PublicURLs).
	PublicURLs []*url.URL
	// TrustedProxies are the reverse proxies whose X-Forwarded-For is
	// believed (config.HTTP.TrustedProxies); nil for none.
	TrustedProxies []string
	// SetupCode lets the first user be created in the browser; "" when
	// there is a user already (see auth.NewSetupCode).
	SetupCode string
	// Releases asks GitHub for the newest release; nil with
	// UPDATE_CHECK=false. Updater is the folder shared with the machine's
	// updater (config.Update.Dir).
	Releases *update.Checker
	Updater  update.Updater

	// OneClick makes a one-click unsubscribe (RFC 8058); nil uses
	// unsubscribe.New, which only reaches public addresses. Tests fake it.
	OneClick func(ctx context.Context, link string) error
}

// handler holds what the route functions share.
type handler struct {
	db            Store
	accounts      Accounts
	broker        *events.Broker
	notifications Notifications
	log           *slog.Logger
	urlKey        []byte      // signs addresses of inline images, see signed.go
	hosts         hosts       // the names the server answers to
	logins        *loginLimit // counts failed logins
	setup         *setupState // the setup code, until the first user exists
	releases      *update.Checker
	updater       update.Updater
	oneClick      func(ctx context.Context, link string) error
}

// NewRouter builds the HTTP handler with all API routes.
func NewRouter(o Options) *gin.Engine {
	h := &handler{
		db:            o.Store,
		accounts:      o.Accounts,
		broker:        o.Events,
		notifications: o.Notifications,
		log:           o.Log,
		urlKey:        newURLKey(),
		hosts:         newHosts(o.PublicURLs),
		logins:        newLoginLimit(),
		setup:         &setupState{code: o.SetupCode},
		releases:      o.Releases,
		updater:       o.Updater,
		oneClick:      o.OneClick,
	}
	if h.oneClick == nil {
		h.oneClick = unsubscribe.New().OneClick
	}
	log := o.Log

	r := gin.New()
	// The client's address is the one of the TCP connection, unless that is
	// a trusted reverse proxy: then its X-Forwarded-For header says whose
	// request it passes on. Believing anyone else's header would let a
	// client pick its own address, and escape the limit on failed logins.
	if err := r.SetTrustedProxies(o.TrustedProxies); err != nil {
		log.Error("trusted proxies", "err", err)
		_ = r.SetTrustedProxies(nil)
	}

	// Middleware runs around every request, in this order. The two checks
	// come before any route, so a refused request never reaches the data.
	r.Use(logRequests(log), recoverPanics(), checkHost(h.hosts), blockCrossOrigin())

	// Open to everyone: whether the server runs, logging in and out, and
	// creating the first user with the setup code.
	api := r.Group("/api")
	api.GET("/health", h.health)
	api.POST("/login", h.login)
	api.POST("/logout", h.logout)
	api.GET("/setup", h.setupStatus)
	api.POST("/setup", h.createFirstUser)
	// Attachments also open with a signed address, for the images in a mail.
	api.GET("/messages/:id/attachments/:index", h.requireLoginOrSignature, h.messageAttachment)

	// Everything else needs a login: requireLogin runs before each of these
	// routes and answers 401 without a valid session. A user sees only
	// their own accounts (see sees). Routes about one account take
	// ?account=<id>; without it they mean the user's first.
	private := api.Group("", h.requireLogin)
	private.GET("/me", h.me)
	private.PUT("/me/password", h.changePassword)
	private.POST("/logout/everywhere", h.logoutEverywhere)
	private.GET("/accounts", h.listAccounts)
	private.GET("/accounts/guess", h.guessServers)
	private.POST("/accounts", h.addAccount)
	private.PATCH("/accounts/:id", h.updateAccount)
	private.DELETE("/accounts/:id", h.removeAccount)
	private.PUT("/accounts/order", h.orderAccounts)
	private.GET("/mailboxes", h.listMailboxes)
	private.GET("/mailboxes/:id/messages", h.listMessages)
	private.GET("/search", h.searchMessages)
	private.POST("/search/server", h.searchServer)
	private.POST("/mailboxes/:id/older", h.fetchOlder)
	private.POST("/mailboxes", h.createLabel)
	private.PATCH("/mailboxes/:id", h.updateLabel)
	private.DELETE("/mailboxes/:id", h.deleteLabel)
	private.POST("/mailboxes/:id/empty", h.emptyMailbox)
	private.GET("/messages/:id", h.getMessage)
	private.GET("/messages/:id/html", h.messageHTML)
	private.PATCH("/messages/:id", h.updateMessage)
	private.POST("/messages/:id/move", h.moveMessage)
	private.POST("/messages/:id/archive", h.archiveMessage)
	private.PATCH("/messages/:id/labels", h.changeLabels)
	private.POST("/messages/batch", h.batchMessages)
	private.DELETE("/messages/:id", h.deleteMessage)
	private.GET("/blocked", h.listBlocked)
	private.POST("/blocked", h.blockSender)
	private.DELETE("/blocked/:id", h.unblockSender)
	private.GET("/calendars", h.listCalendars)
	private.GET("/calendar/events", h.listEvents)
	private.POST("/calendar/events", h.createEvent)
	private.PATCH("/calendar/events/:id", h.updateEvent)
	private.DELETE("/calendar/events/:id", h.deleteEvent)
	private.POST("/calendar/events/:id/answer", h.answerEvent)
	private.GET("/server/mailboxes", h.listServerMailboxes)
	private.POST("/send", h.send)
	private.POST("/messages/:id/reply", h.reply)
	private.POST("/messages/:id/receipt", h.answerReceipt)
	private.POST("/messages/:id/invitation", h.answerInvitation)
	private.POST("/sync", h.startSync)
	private.GET("/sync", h.syncStatus)
	private.GET("/stats", h.getStats)
	private.POST("/stats/refresh", h.refreshStats)
	private.POST("/stats/unsubscribe", h.unsubscribe)
	if o.Events != nil {
		private.GET("/events", h.events)
	}
	if o.Notifications != nil {
		private.GET("/push/key", h.pushKey)
		private.PUT("/push/subscription", h.saveSubscription)
		private.DELETE("/push/subscription", h.deleteSubscription)
	}

	// Adding and removing users is for an admin.
	admin := private.Group("/users", h.requireAdmin)
	admin.GET("", h.listUsers)
	admin.POST("", h.createUser)
	admin.POST("/:id/password", h.resetPassword)
	admin.DELETE("/:id", h.deleteUser)
	// So is updating HomeMail.
	updates := private.Group("/update", h.requireAdmin)
	updates.GET("", h.getUpdate)
	updates.POST("", h.startUpdate)

	// Every path that is not an API route is a file of the interface.
	if o.Web != nil {
		r.NoRoute(webFiles(o.Web))
	} else {
		r.NoRoute(func(c *gin.Context) {
			abortWithError(c, http.StatusNotFound, "not found")
		})
	}
	return r
}

// health reports whether the server and its database work.
func (h *handler) health(c *gin.Context) {
	ctx, cancel := context.WithTimeout(c.Request.Context(), pingTimeout)
	defer cancel()

	if err := h.db.Ping(ctx); err != nil {
		h.log.Error("health check: database", "err", err)
		abortWithCode(c, http.StatusServiceUnavailable, "database_unavailable", "database unavailable", nil)
		return
	}
	c.JSON(http.StatusOK, healthResponse{Status: "ok"})
}

// logRequests logs one line per request after it has been handled.
func logRequests(log *slog.Logger) gin.HandlerFunc {
	return func(c *gin.Context) {
		start := time.Now()
		c.Next() // run the rest of the chain: other middleware and the route
		log.Info("request",
			"method", c.Request.Method,
			"path", c.Request.URL.Path,
			"status", c.Writer.Status(),
			"duration", time.Since(start).Round(time.Microsecond),
		)
	}
}

// recoverPanics turns a panic in a route into a 500 answer instead of a
// dropped connection. Gin prints the panic and its stack trace to stderr.
func recoverPanics() gin.HandlerFunc {
	return gin.CustomRecovery(func(c *gin.Context, _ any) {
		abortWithCode(c, http.StatusInternalServerError, "internal_error", "internal error", nil)
	})
}
