package api

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/vedranw/homemail/internal/actions"
	"github.com/vedranw/homemail/internal/auth"
	"github.com/vedranw/homemail/internal/events"
	"github.com/vedranw/homemail/internal/imap"
	"github.com/vedranw/homemail/internal/mail"
	"github.com/vedranw/homemail/internal/search"
	"github.com/vedranw/homemail/internal/store"
	"github.com/vedranw/homemail/internal/syncer"
	"github.com/vedranw/homemail/internal/update"
)

func TestMain(m *testing.M) {
	gin.SetMode(gin.TestMode) // no debug warnings in test output
	os.Exit(m.Run())
}

// testAccountID is the account the router under test serves.
const testAccountID = 7

// fakeStore stands in for the database. Each method returns what its fields
// say and remembers what it was asked.
type fakeStore struct {
	pingErr error

	saveSent map[int64]bool // SetSaveSent

	mailboxes        []store.MailboxStats
	mailboxesErr     error
	gotMailboxesFrom int64 // account id passed to ListMailboxes

	colors   map[int64]string // SetMailboxColor, by mailbox id
	colorErr error

	mailboxErr      error // MailboxByID: nil means the mailbox exists
	mailboxAccount  int64 // MailboxByID: the account it is in; 0 means testAccountID
	gotMailboxID    int64 // the id passed to MailboxByID
	mailboxComplete bool  // MailboxByID: its HistoryComplete

	messages    []store.MessageSummary
	messagesErr error
	gotArchived bool // ListArchived was asked, not ListMessages
	gotOutgoing bool // ListOutgoing was asked

	found       []store.SearchResult // Search
	gotSearch   search.Query         // what Search was asked
	gotSearchIn []int64              // the accounts Search was asked about
	gotLimit    int                  // limit passed to ListMessages
	gotAfter    store.Cursor         // cursor passed to ListMessages

	message    *store.StoredMessage // GetMessage: nil means not found
	messageErr error
	labels     []int64 // LabelsOf

	batchIDs     []int64         // AccountsOf: more messages of testAccountID
	otherAccount map[int64]int64 // AccountsOf: messages of other accounts

	raw    []byte // GetRaw
	rawErr error

	kept map[int][]byte // attachments fetched from the server, by index

	users         map[string]store.User    // GetUser, by lower-case name
	sessions      map[string]store.Session // sessions made by CreateSession, by token hash
	noTestLogin   bool                     // GetSession refuses testToken
	sessionErr    error                    // GetSession fails like a broken database
	extended      int                      // calls of ExtendSession
	deletedHashes [][]byte                 // what DeleteSession was asked to delete

	pushSubs map[string]store.PushSubscription // by session hash

	deletedUsers []int64 // DeleteUser

	readBy   []store.ReadReceipt // ReadBy
	answers  map[string]bool     // AnswerReceipt: answer by Message-ID
	forgot   []string            // ForgetReceiptAnswer: the Message-IDs
	mailRole string              // MailboxByID: its Role

	unsubLinks   map[string]store.UnsubscribeLink // NewsletterLink, by key
	unsubscribed map[string]string                // MarkUnsubscribed: how, by key

	blocked   []string // BlockSender: the senders
	inboxFrom []int64  // InInboxFrom: the same for every account

	calendars   []store.Calendar      // ListCalendars
	calEvents   []store.CalendarEvent // EventsBetween
	calAccounts []int64               // the accounts EventsBetween was asked about
}

func (f *fakeStore) BlockedSenders(context.Context, int64) ([]store.BlockedSender, error) {
	var list []store.BlockedSender
	for i, s := range f.blocked {
		list = append(list, store.BlockedSender{ID: int64(i + 1), Sender: s, CreatedAt: time.Unix(0, 0)})
	}
	return list, nil
}

func (f *fakeStore) BlockSender(_ context.Context, _ int64, sender string) (store.BlockedSender, error) {
	f.blocked = append(f.blocked, sender)
	return store.BlockedSender{ID: int64(len(f.blocked)), Sender: sender, CreatedAt: time.Unix(0, 0)}, nil
}

func (f *fakeStore) UnblockSender(_ context.Context, _, id int64) error {
	if id > int64(len(f.blocked)) {
		return store.ErrNotFound
	}
	f.blocked = slices.Delete(f.blocked, int(id-1), int(id))
	return nil
}

func (f *fakeStore) InInboxFrom(context.Context, int64, string) ([]int64, error) {
	return f.inboxFrom, nil
}

func (f *fakeStore) NewsletterLink(_ context.Context, _ int64, key string) (store.UnsubscribeLink, error) {
	l, ok := f.unsubLinks[key]
	if !ok {
		return store.UnsubscribeLink{}, store.ErrNotFound
	}
	return l, nil
}

func (f *fakeStore) MarkUnsubscribed(_ context.Context, _ int64, key, how string) error {
	if f.unsubscribed == nil {
		f.unsubscribed = map[string]string{}
	}
	f.unsubscribed[key] = how
	return nil
}

func (f *fakeStore) ReadBy(context.Context, int64, string) ([]store.ReadReceipt, error) {
	return f.readBy, nil
}

func (f *fakeStore) ReceiptAnswered(_ context.Context, _ int64, messageID string) (bool, error) {
	_, ok := f.answers[messageID]
	return ok, nil
}

func (f *fakeStore) AnswerReceipt(_ context.Context, _ int64, messageID string, sent bool) (bool, error) {
	if _, ok := f.answers[messageID]; ok {
		return false, nil
	}
	if f.answers == nil {
		f.answers = map[string]bool{}
	}
	f.answers[messageID] = sent
	return true, nil
}

func (f *fakeStore) ForgetReceiptAnswer(_ context.Context, _ int64, messageID string) error {
	delete(f.answers, messageID)
	f.forgot = append(f.forgot, messageID)
	return nil
}

// testToken is the session token newRequest sends: the fake store takes it
// as a login of testUser, so most tests run logged in.
const testToken = "test-session-token"

var testUser = store.User{ID: 1, Username: "tester", IsAdmin: true}

func (f *fakeStore) GetUser(_ context.Context, username string) (store.User, error) {
	if u, ok := f.users[store.NormalizeUsername(username)]; ok {
		return u, nil
	}
	return store.User{}, store.ErrNotFound
}

func (f *fakeStore) CountUsers(context.Context) (int, error) {
	return len(f.users), nil
}

// CreateFirstUser adds the user, as id 1 and the admin, if users is empty.
func (f *fakeStore) CreateFirstUser(_ context.Context, username, hash string) (store.User, error) {
	if len(f.users) > 0 {
		return store.User{}, store.ErrUsersExist
	}
	u := store.User{ID: 1, Username: store.NormalizeUsername(username), PasswordHash: hash, IsAdmin: true}
	f.users = map[string]store.User{u.Username: u}
	return u, nil
}

func (f *fakeStore) CreateSession(_ context.Context, hash []byte, userID int64, expires time.Time, _ string) error {
	if f.sessions == nil {
		f.sessions = map[string]store.Session{}
	}
	sess := store.Session{UserID: userID, ExpiresAt: expires}
	for _, u := range f.users {
		if u.ID == userID {
			sess.Username, sess.IsAdmin, sess.MustChangePassword = u.Username, u.IsAdmin, u.MustChangePassword
		}
	}
	f.sessions[string(hash)] = sess
	return nil
}

func (f *fakeStore) GetUserByID(_ context.Context, id int64) (store.User, error) {
	for _, u := range f.users {
		if u.ID == id {
			return u, nil
		}
	}
	return store.User{}, store.ErrNotFound
}

// CreateUser adds a user who must change the password, with the next id.
func (f *fakeStore) CreateUser(_ context.Context, username, hash string) (store.User, error) {
	name := store.NormalizeUsername(username)
	if _, ok := f.users[name]; ok {
		return store.User{}, store.ErrExists
	}
	if f.users == nil {
		f.users = map[string]store.User{}
	}
	u := store.User{ID: int64(len(f.users) + 2), Username: name, PasswordHash: hash, MustChangePassword: true}
	f.users[name] = u
	return u, nil
}

func (f *fakeStore) ListUsers(context.Context) ([]store.User, error) {
	list := make([]store.User, 0, len(f.users))
	for _, u := range f.users {
		list = append(list, u)
	}
	slices.SortFunc(list, func(a, b store.User) int { return int(a.ID - b.ID) })
	return list, nil
}

func (f *fakeStore) ResetPassword(ctx context.Context, id int64, hash string) error {
	u, err := f.GetUserByID(ctx, id)
	if err != nil {
		return err
	}
	u.PasswordHash, u.MustChangePassword = hash, true
	f.users[u.Username] = u
	_, _ = f.DeleteUserSessions(ctx, u.Username)
	return nil
}

// ChangePassword stores the hash and ends the user's other sessions.
func (f *fakeStore) ChangePassword(ctx context.Context, id int64, hash string, keep []byte) (int, error) {
	u, err := f.GetUserByID(ctx, id)
	if err != nil {
		return 0, err
	}
	u.PasswordHash, u.MustChangePassword = hash, false
	f.users[u.Username] = u
	n := 0
	for key, s := range f.sessions {
		if s.UserID == id && key != string(keep) {
			delete(f.sessions, key)
			n++
		}
	}
	return n, nil
}

func (f *fakeStore) DeleteUser(ctx context.Context, id int64) error {
	u, err := f.GetUserByID(ctx, id)
	if err != nil {
		return err
	}
	delete(f.users, u.Username)
	f.deletedUsers = append(f.deletedUsers, id)
	return nil
}

func (f *fakeStore) GetSession(_ context.Context, hash []byte) (store.Session, error) {
	if f.sessionErr != nil {
		return store.Session{}, f.sessionErr
	}
	if s, ok := f.sessions[string(hash)]; ok && s.ExpiresAt.After(time.Now()) {
		s.TokenHash = hash
		// As the real store, which joins the users table: what the user
		// is now, not when they logged in.
		for _, u := range f.users {
			if u.ID == s.UserID {
				s.IsAdmin, s.MustChangePassword = u.IsAdmin, u.MustChangePassword
			}
		}
		return s, nil
	}
	if !f.noTestLogin && string(hash) == string(auth.HashToken(testToken)) {
		// A fresh session, so requireLogin does not extend it.
		return store.Session{TokenHash: hash, UserID: testUser.ID, Username: testUser.Username,
			IsAdmin: testUser.IsAdmin, ExpiresAt: time.Now().Add(auth.SessionLifetime)}, nil
	}
	return store.Session{}, store.ErrNotFound
}

func (f *fakeStore) ExtendSession(_ context.Context, hash []byte, expires time.Time) error {
	f.extended++
	if s, ok := f.sessions[string(hash)]; ok {
		s.ExpiresAt = expires
		f.sessions[string(hash)] = s
	}
	return nil
}

func (f *fakeStore) DeleteUserSessions(_ context.Context, username string) (int, error) {
	n := 0
	for key, s := range f.sessions {
		if s.Username == username {
			delete(f.sessions, key)
			n++
		}
	}
	if username == testUser.Username {
		f.noTestLogin = true // testToken is a session of testUser too
		n++
	}
	return n, nil
}

func (f *fakeStore) DeleteSession(_ context.Context, hash []byte) error {
	f.deletedHashes = append(f.deletedHashes, hash)
	delete(f.sessions, string(hash))
	return nil
}

func (f *fakeStore) Ping(context.Context) error { return f.pingErr }

func (f *fakeStore) SetSaveSent(_ context.Context, id int64, on bool) error {
	if f.saveSent == nil {
		f.saveSent = map[int64]bool{}
	}
	f.saveSent[id] = on
	return nil
}

func (f *fakeStore) SavePushSubscription(_ context.Context, hash []byte, sub store.PushSubscription) error {
	if f.pushSubs == nil {
		f.pushSubs = map[string]store.PushSubscription{}
	}
	f.pushSubs[string(hash)] = sub
	return nil
}

func (f *fakeStore) DeletePushSubscriptionOf(_ context.Context, hash []byte) error {
	delete(f.pushSubs, string(hash))
	return nil
}

func (f *fakeStore) ListMailboxes(_ context.Context, accountID int64) ([]store.MailboxStats, error) {
	f.gotMailboxesFrom = accountID
	return f.mailboxes, f.mailboxesErr
}

func (f *fakeStore) Search(_ context.Context, accountIDs []int64, q search.Query, limit int, _ store.Cursor) ([]store.SearchResult, error) {
	f.gotSearch, f.gotSearchIn = q, accountIDs
	return f.found[:min(limit, len(f.found))], nil
}

func (f *fakeStore) SetMailboxColor(_ context.Context, id int64, color string) error {
	if f.colors == nil {
		f.colors = map[int64]string{}
	}
	f.colors[id] = color
	return f.colorErr
}

func (f *fakeStore) MailboxByID(_ context.Context, id int64) (store.Mailbox, error) {
	f.gotMailboxID = id
	if f.mailboxErr != nil {
		return store.Mailbox{}, f.mailboxErr
	}
	account := f.mailboxAccount
	if account == 0 {
		account = testAccountID
	}
	return store.Mailbox{ID: id, AccountID: account, Name: "INBOX", Role: f.mailRole, HistoryComplete: f.mailboxComplete}, nil
}

func (f *fakeStore) GetMessage(_ context.Context, id int64) (*store.StoredMessage, error) {
	if f.messageErr != nil {
		return nil, f.messageErr
	}
	if f.message == nil || f.message.ID != id {
		return nil, store.ErrNotFound
	}
	return f.message, nil
}

func (f *fakeStore) LabelsOf(context.Context, int64) ([]int64, error) {
	if f.labels == nil {
		return []int64{}, nil
	}
	return f.labels, nil
}

// AccountsOf answers testAccountID for message, the one GetMessage knows,
// and for those in otherAccount the account given there.
func (f *fakeStore) AccountsOf(_ context.Context, ids []int64) (map[int64]int64, error) {
	got := map[int64]int64{}
	for _, id := range ids {
		if a, ok := f.otherAccount[id]; ok {
			got[id] = a
		} else if f.message != nil && (id == f.message.ID || slices.Contains(f.batchIDs, id)) {
			got[id] = testAccountID
		}
	}
	return got, nil
}

func (f *fakeStore) GetRaw(context.Context, int64) ([]byte, error) {
	return f.raw, f.rawErr
}

func (f *fakeStore) AttachmentContent(_ context.Context, _ int64, index int) ([]byte, error) {
	return f.kept[index], nil
}

func (f *fakeStore) SetAttachmentContent(_ context.Context, _ int64, index int, content []byte) error {
	if f.kept == nil {
		f.kept = map[int][]byte{}
	}
	f.kept[index] = content
	return nil
}

func (f *fakeStore) ListMessages(_ context.Context, _ int64, limit int, after store.Cursor) ([]store.MessageSummary, error) {
	f.gotLimit, f.gotAfter = limit, after
	return f.messages, f.messagesErr
}

func (f *fakeStore) ListOutgoing(ctx context.Context, id int64, limit int, after store.Cursor) ([]store.MessageSummary, error) {
	f.gotOutgoing = true
	return f.ListMessages(ctx, id, limit, after)
}

func (f *fakeStore) ListArchived(ctx context.Context, id int64, limit int, after store.Cursor) ([]store.MessageSummary, error) {
	f.gotArchived = true
	return f.ListMessages(ctx, id, limit, after)
}

// serve sends one request to a router built on db and returns the answer.
func serve(t *testing.T, db Store, method, path string) *httptest.ResponseRecorder {
	t.Helper()
	return do(t, db, nil, newRequest(method, path, ""))
}

// newRequest builds a request the way a browser on this machine sends it. A
// non-empty body is sent as JSON.
func newRequest(method, path, body string) *http.Request {
	req := newAnonymousRequest(method, path, body)
	req.AddCookie(&http.Cookie{Name: sessionCookie, Value: testToken})
	return req
}

// newAnonymousRequest is newRequest from a browser that is not logged in.
func newAnonymousRequest(method, path, body string) *http.Request {
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.Host = "localhost:8081" // httptest's default, example.com, is refused by checkHost
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	return req
}

// do sends req to a router built on the fakes and returns the answer. act may
// be nil when the test needs no mail server.
func do(t *testing.T, db Store, act *fakeActions, req *http.Request) *httptest.ResponseRecorder {
	t.Helper()
	return doWithMailer(t, db, act, &fakeMailer{}, req)
}

// doWithMailer is do with a fake SMTP server the test can look at.
func doWithMailer(t *testing.T, db Store, act *fakeActions, m *fakeMailer, req *http.Request) *httptest.ResponseRecorder {
	t.Helper()
	return testEnv{db: db, act: act, mailer: m}.do(t, req)
}

// testEnv is everything a router under test is built from. Parts left nil
// get a harmless fake.
type testEnv struct {
	db     Store
	act    *fakeActions // nil: no mail server
	mailer *fakeMailer
	sync   *fakeRunner
	older  FetchOlder // nil: older mail cannot be fetched
	stats  Stats      // nil: no dashboard
	// calendar changes events; nil: the account has no calendars.
	calendar Calendar
	// accounts, if set, replaces the one account made of the fields above.
	accounts *fakeAccounts
	public   []*url.URL      // PUBLIC_URL
	proxies  []string        // TRUSTED_PROXIES
	web      fs.FS           // nil: no interface
	broker   *events.Broker  // nil: no /api/events
	notify   Notifications   // nil: no /api/push
	setup    string          // the setup code; "": none
	releases *update.Checker // nil: UPDATE_CHECK=false
	updater  update.Updater
	oneClick func(ctx context.Context, link string) error // nil: always works
}

// do sends req to a router built from e and returns the answer.
func (e testEnv) do(t *testing.T, req *http.Request) *httptest.ResponseRecorder {
	t.Helper()
	rec := httptest.NewRecorder()
	e.router().ServeHTTP(rec, req)
	return rec
}

// router builds the router from e, with fakes for what is left nil.
func (e testEnv) router() http.Handler {
	if e.db == nil {
		e.db = &fakeStore{}
	}
	if e.mailer == nil {
		e.mailer = &fakeMailer{}
	}
	if e.sync == nil {
		e.sync = &fakeRunner{}
	}
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	accounts := e.accounts
	if accounts == nil {
		accounts = &fakeAccounts{list: []*Account{e.account()}}
	}
	if e.oneClick == nil {
		e.oneClick = func(context.Context, string) error { return nil }
	}
	return NewRouter(Options{
		Store:    e.db,
		Accounts: accounts,
		Web:      e.web,
		Events:   e.broker,
		Log:      log,

		Notifications: e.notify,

		PublicURLs:     e.public,
		TrustedProxies: e.proxies,
		SetupCode:      e.setup,

		Releases: e.releases,
		Updater:  e.updater,
		OneClick: e.oneClick,
	})
}

// account is the one account most tests work with, made of e's fields.
func (e testEnv) account() *Account {
	return &Account{
		ID:         testAccountID,
		Email:      testSelf.Email,
		FromConfig: true,
		Self:       testSelf,
		Connect:    e.act.connect,
		Mailer:     e.mailer,
		Sync:       e.sync,
		Older:      e.older,
		Stats:      e.stats,
		Calendar:   e.calendar,
	}
}

// fakeRunner stands in for the background sync. It never runs anything;
// tests set its status directly.
type fakeRunner struct {
	status syncer.Status
	starts int
}

func (f *fakeRunner) Start() bool {
	if f.status.Running {
		return false
	}
	f.starts++
	f.status.Running = true
	f.status.StartedAt = time.Date(2026, 11, 15, 10, 0, 0, 0, time.UTC)
	return true
}

func (f *fakeRunner) Status() syncer.Status { return f.status }

// testSelf is the user's own address in the tests.
var testSelf = mail.Address{Email: "me@example.com"}

// fakeMailer stands in for the SMTP server and keeps what it was given.
type fakeMailer struct {
	err   error
	sent  bool
	from  string
	to    []string
	raw   string
	calls int
}

func (f *fakeMailer) Send(_ context.Context, from string, to []string, msg []byte) error {
	f.calls++
	f.sent, f.from, f.to, f.raw = f.err == nil, from, to, string(msg)
	return f.err
}

// fakeActions stands in for the connection to the mail server.
type fakeActions struct {
	connectErr error
	setFlagErr error
	moveErr    error // for Move and Delete
	trash      string
	mailboxes  []imap.MailboxInfo
	listErr    error
	labelErr   error               // for CreateLabel, RenameLabel, DeleteLabel and ChangeLabels
	change     actions.LabelChange // what ChangeLabels answers
	batchFail  []int64             // the ids the changes of several fail, with labelErr
	calls      []string            // what was done, e.g. `SetFlag 5 \Seen true`
	saved      []string            // SaveSent: the copies put in Sent
	saveErr    error
	closed     bool // the connection was closed

	parts     map[string]string // ReadPart: decoded content by part number
	readErr   error             // ReadPart fails with this,
	failAfter int               // after handing out this many encoded bytes
}

func (f *fakeActions) SaveSent(_ context.Context, msg []byte, _ time.Time) (string, error) {
	if f.saveErr != nil {
		return "", f.saveErr
	}
	f.saved = append(f.saved, string(msg))
	return "Sent", nil
}

func (f *fakeActions) SetFlag(_ context.Context, id int64, flag string, on bool) error {
	f.calls = append(f.calls, fmt.Sprintf("SetFlag %d %s %t", id, flag, on))
	return f.setFlagErr
}

func (f *fakeActions) Move(_ context.Context, id int64, dest string) error {
	f.calls = append(f.calls, fmt.Sprintf("Move %d %s", id, dest))
	return f.moveErr
}

func (f *fakeActions) Delete(_ context.Context, id int64) (string, error) {
	f.calls = append(f.calls, fmt.Sprintf("Delete %d", id))
	if f.moveErr != nil {
		return "", f.moveErr
	}
	return f.trash, nil
}

func (f *fakeActions) Archive(_ context.Context, id int64) (string, error) {
	f.calls = append(f.calls, fmt.Sprintf("Archive %d", id))
	if f.moveErr != nil {
		return "", f.moveErr
	}
	return "[Gmail]/All Mail", nil
}

func (f *fakeActions) DeleteForever(_ context.Context, id int64) error {
	f.calls = append(f.calls, fmt.Sprintf("DeleteForever %d", id))
	return f.moveErr
}

func (f *fakeActions) Empty(_ context.Context, mailboxID int64) (int, error) {
	f.calls = append(f.calls, fmt.Sprintf("Empty %d", mailboxID))
	if f.moveErr != nil {
		return 0, f.moveErr
	}
	return 3, nil
}

func (f *fakeActions) CreateLabel(_ context.Context, name string) (store.Mailbox, error) {
	f.calls = append(f.calls, "CreateLabel "+name)
	return store.Mailbox{ID: 50, AccountID: testAccountID, Name: name}, f.labelErr
}

func (f *fakeActions) RenameLabel(_ context.Context, id int64, newName string) (store.Mailbox, error) {
	f.calls = append(f.calls, fmt.Sprintf("RenameLabel %d %s", id, newName))
	return store.Mailbox{ID: id, AccountID: testAccountID, Name: newName}, f.labelErr
}

func (f *fakeActions) DeleteLabel(_ context.Context, id int64) error {
	f.calls = append(f.calls, fmt.Sprintf("DeleteLabel %d", id))
	return f.labelErr
}

func (f *fakeActions) ChangeLabels(_ context.Context, id int64, add, remove []int64) (actions.LabelChange, error) {
	f.calls = append(f.calls, fmt.Sprintf("ChangeLabels %d +%v -%v", id, add, remove))
	return f.change, f.labelErr
}

// The changes of several messages: recorded, each failing the ids in
// batchFail with labelErr.
func (f *fakeActions) batch(what string, ids []int64) ([]int64, actions.Failures) {
	f.calls = append(f.calls, fmt.Sprintf("%s %v", what, ids))
	var done []int64
	failed := actions.Failures{}
	for _, id := range ids {
		if slices.Contains(f.batchFail, id) {
			failed[id] = f.labelErr
		} else {
			done = append(done, id)
		}
	}
	return done, failed
}

func (f *fakeActions) SetFlagOf(_ context.Context, ids []int64, flag string, on bool) ([]int64, actions.Failures) {
	return f.batch(fmt.Sprintf("SetFlagOf %s %t", flag, on), ids)
}

func (f *fakeActions) MoveOf(_ context.Context, ids []int64, dest string) ([]int64, actions.Failures) {
	return f.batch("MoveOf "+dest, ids)
}

func (f *fakeActions) DeleteOf(_ context.Context, ids []int64) ([]int64, actions.Failures, string) {
	done, failed := f.batch("DeleteOf", ids)
	return done, failed, "Trash"
}

func (f *fakeActions) SpamOf(_ context.Context, ids []int64) ([]int64, actions.Failures, string) {
	done, failed := f.batch("SpamOf", ids)
	return done, failed, "Spam"
}

func (f *fakeActions) ArchiveOf(_ context.Context, ids []int64) ([]int64, actions.Failures, string) {
	done, failed := f.batch("ArchiveOf", ids)
	return done, failed, "[Gmail]/All Mail"
}

func (f *fakeActions) DeleteForeverOf(_ context.Context, ids []int64) ([]int64, actions.Failures) {
	return f.batch("DeleteForeverOf", ids)
}

func (f *fakeActions) ChangeLabelsOf(_ context.Context, ids []int64, add, remove []int64) (map[int64]actions.LabelChange, actions.Failures) {
	done, failed := f.batch(fmt.Sprintf("ChangeLabelsOf +%v -%v", add, remove), ids)
	changes := map[int64]actions.LabelChange{}
	for _, id := range done {
		changes[id] = f.change
	}
	return changes, failed
}

func (f *fakeActions) Mailboxes(context.Context) ([]imap.MailboxInfo, error) {
	f.calls = append(f.calls, "Mailboxes")
	return f.mailboxes, f.listErr
}

// ReadPart hands out parts[part], written in base64 as a server would, or
// fails with readErr after failAfter bytes.
func (f *fakeActions) ReadPart(_ context.Context, id int64, part string, read func(io.Reader) error) error {
	f.calls = append(f.calls, fmt.Sprintf("ReadPart %d %s", id, part))
	if f.readErr != nil && f.failAfter == 0 {
		return f.readErr
	}
	encoded := base64.StdEncoding.EncodeToString([]byte(f.parts[part]))
	if f.readErr != nil {
		if err := read(strings.NewReader(encoded[:f.failAfter])); err != nil {
			return err
		}
		return f.readErr
	}
	return read(strings.NewReader(encoded))
}

// connect is the router's Connect. A nil *fakeActions has no mail server;
// calling a method on a nil pointer is fine as long as it checks.
func (f *fakeActions) connect(context.Context) (Actions, func(), error) {
	if f == nil {
		return nil, nil, errors.New("this test has no mail server")
	}
	if f.connectErr != nil {
		return nil, nil, f.connectErr
	}
	return f, func() { f.closed = true }, nil
}

func TestHealth(t *testing.T) {
	tests := []struct {
		name       string
		pingErr    error
		wantStatus int
		wantBody   string
	}{
		{name: "database up", wantStatus: http.StatusOK, wantBody: `{"status":"ok"}`},
		{
			// The real error stays in the log; the client gets a generic message.
			name:       "database down",
			pingErr:    errors.New("password authentication failed for user mail"),
			wantStatus: http.StatusServiceUnavailable,
			wantBody:   `{"error":"database unavailable","code":"database_unavailable"}`,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rec := serve(t, &fakeStore{pingErr: tt.pingErr}, http.MethodGet, "/api/health")

			if rec.Code != tt.wantStatus {
				t.Errorf("status = %d, want %d", rec.Code, tt.wantStatus)
			}
			if got := rec.Body.String(); got != tt.wantBody {
				t.Errorf("body = %s, want %s", got, tt.wantBody)
			}
			if ct := rec.Header().Get("Content-Type"); ct != "application/json; charset=utf-8" {
				t.Errorf("Content-Type = %q, want JSON", ct)
			}
		})
	}
}

func TestUnknownRouteIsJSON404(t *testing.T) {
	rec := serve(t, &fakeStore{}, http.MethodGet, "/api/nope")

	if rec.Code != http.StatusNotFound {
		t.Errorf("status = %d, want %d", rec.Code, http.StatusNotFound)
	}
	if got, want := rec.Body.String(), `{"error":"not found"}`; got != want {
		t.Errorf("body = %s, want %s", got, want)
	}
}

// decodeJSON parses body into a T or fails the test.
func decodeJSON[T any](t *testing.T, body string) T {
	t.Helper()
	var v T
	if err := json.Unmarshal([]byte(body), &v); err != nil {
		t.Fatalf("answer is not the expected JSON: %v; body %s", err, body)
	}
	return v
}
