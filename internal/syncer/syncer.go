// Package syncer copies messages from an IMAP mailbox into the database.
//
// The package is called syncer and not sync because "sync" is the name of a
// standard library package; a project package with that name would shadow it
// in every file that imports both.
package syncer

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/vedranw/homemail/internal/imap"
	"github.com/vedranw/homemail/internal/mail"
	"github.com/vedranw/homemail/internal/store"
)

const (
	defaultInitialLimit = 50
	defaultBatchSize    = 50
	// defaultParallel is how many mailboxes SyncAll syncs at a time, given
	// Options.Connect. Most of a sync is waiting for the server to send the
	// mail, and a server sends to several connections at once about as fast
	// as to one. More would not help much, and servers limit how many
	// connections an account may have: Gmail 15, and the server keeps a few
	// open already (changes, watching for new mail, attachments).
	defaultParallel = 3
)

// MailSource is the part of an IMAP connection the syncer needs. It is an
// interface so tests can use a fake instead of a real server.
type MailSource interface {
	// Select opens a mailbox; the other methods work on the selected one.
	Select(ctx context.Context, mailbox string) (imap.MailboxState, error)
	// UIDsAfter returns the UIDs greater than after, ascending.
	UIDsAfter(ctx context.Context, after uint32) ([]uint32, error)
	// LatestUIDs returns the UIDs of the n newest messages, ascending.
	LatestUIDs(ctx context.Context, n int) ([]uint32, error)
	// Describe says what the messages with the given UIDs are, without
	// downloading them: enough to recognise one stored already.
	Describe(ctx context.Context, uids []uint32) ([]imap.MessageInfo, error)
	// FetchDescribed downloads messages Describe described.
	FetchDescribed(ctx context.Context, infos []imap.MessageInfo) ([]imap.RawMessage, error)
	// Flags returns the flags of every message with a UID of from or
	// higher, by UID.
	Flags(ctx context.Context, from uint32) (map[uint32][]string, error)
	// ListMailboxes returns every mailbox on the server.
	ListMailboxes(ctx context.Context) ([]imap.MailboxInfo, error)
	// UIDsBefore returns up to n UIDs lower than before, ascending.
	UIDsBefore(ctx context.Context, before uint32, n int) ([]uint32, error)
	// FlagsOf returns the flags of the messages with the given UIDs.
	FlagsOf(ctx context.Context, uids []uint32) (map[uint32][]string, error)
	// Search returns the UIDs of the messages that match, ascending.
	Search(ctx context.Context, cr imap.Criteria) ([]uint32, error)
	// Statuses says of each named mailbox, without selecting it, what it
	// holds now, all at once.
	Statuses(ctx context.Context, names []string) (map[string]imap.MailboxStatus, error)
}

// MessageStore is the part of the database the syncer needs.
type MessageStore interface {
	UpsertMailbox(ctx context.Context, accountID int64, name string) (store.Mailbox, error)
	SaveMessage(ctx context.Context, mailboxID int64, uid uint32, raw []byte, flags []string, m *mail.Message, facts store.ServerFacts) (bool, error)
	UpdateMailboxState(ctx context.Context, mailboxID int64, uidValidity, lastUID uint32) error
	ResetMailbox(ctx context.Context, mailboxID int64, uidValidity uint32) error
	MessageFlags(ctx context.Context, mailboxID int64) (map[uint32][]string, error)
	SetFlags(ctx context.Context, mailboxID int64, uid uint32, flags []string) error
	DeleteMessages(ctx context.Context, mailboxID int64, uids []uint32) (int, error)
	SetMailboxRole(ctx context.Context, accountID int64, name, role string) error
	OldestUID(ctx context.Context, mailboxID int64) (uint32, error)
	SetHistoryComplete(ctx context.Context, mailboxID int64) error
	SaveFoundMessage(ctx context.Context, mailboxID int64, uid uint32, raw []byte, flags []string, m *mail.Message, facts store.ServerFacts) (bool, error)
	FindCopies(ctx context.Context, accountID int64, keys []store.CopyKey) (map[store.CopyKey]int64, error)
	CopyMessage(ctx context.Context, from, mailboxID int64, uid uint32, flags []string, fromSearch bool) (bool, error)
	FoundUIDs(ctx context.Context, mailboxID int64) ([]uint32, error)
	StoredUIDs(ctx context.Context, mailboxID int64, uids []uint32) (map[uint32]bool, error)
	JoinFound(ctx context.Context, mailboxID int64, from uint32) (int, error)
	SetServerState(ctx context.Context, mailboxID int64, st store.ServerState) error
	ForgetMailboxes(ctx context.Context, accountID int64, keep []string) ([]string, error)
}

// ErrNotSynced is returned by Backfill for a mailbox that was never synced:
// there is no newest part yet to continue from.
var ErrNotSynced = errors.New("the mailbox has not been synced yet; run sync first")

// The real types must satisfy the interfaces; this fails to compile if not.
var (
	_ MailSource   = (*imap.Client)(nil)
	_ MessageStore = (*store.Store)(nil)
)

// Options tune a Syncer. Zero values select the defaults.
type Options struct {
	// InitialLimit is how many of the newest messages the first sync
	// downloads; older ones come with Backfill. Default 50.
	InitialLimit int
	// BatchSize is how many messages are downloaded and saved at a time.
	// Progress is recorded after each batch. Default 50.
	BatchSize int
	// Logger receives progress messages. Default slog.Default().
	Logger *slog.Logger
	// Mailboxes, if not empty, limits SyncAll to these mailboxes; INBOX is
	// always synced. Empty means every mailbox the server has.
	Mailboxes []string
	// Connect, if not nil, opens another connection to the same account,
	// and the function that closes it. When there is much to download (see
	// SyncAll), SyncAll then syncs the mailboxes after INBOX side by side,
	// Parallel at a time, each connection one mailbox. Without it, one
	// after another over the one connection.
	Connect func(ctx context.Context) (MailSource, func(), error)
	// Parallel is how many mailboxes SyncAll syncs at a time with Connect.
	// Default 3.
	Parallel int
}

// Result says what a sync changed in the local copy of a mailbox.
type Result struct {
	New     int // messages downloaded
	Updated int // stored messages whose flags changed on the server
	Removed int // stored messages that no longer exist on the server
}

// Syncer downloads new messages of one account into the database.
type Syncer struct {
	source       MailSource
	db           MessageStore
	accountID    int64
	initialLimit int
	batchSize    int
	log          *slog.Logger
	only         []string // Options.Mailboxes
	connect      func(ctx context.Context) (MailSource, func(), error)
	parallel     int
}

// New creates a Syncer for the account with the given id.
func New(source MailSource, db MessageStore, accountID int64, opts Options) *Syncer {
	s := &Syncer{
		source:       source,
		db:           db,
		accountID:    accountID,
		initialLimit: opts.InitialLimit,
		batchSize:    opts.BatchSize,
		log:          opts.Logger,
		only:         opts.Mailboxes,
		connect:      opts.Connect,
		parallel:     opts.Parallel,
	}
	if s.initialLimit <= 0 {
		s.initialLimit = defaultInitialLimit
	}
	if s.batchSize <= 0 {
		s.batchSize = defaultBatchSize
	}
	if s.log == nil {
		s.log = slog.Default()
	}
	if s.parallel <= 0 {
		s.parallel = defaultParallel
	}
	return s
}

// SyncAll brings every mailbox the server has in line with it: INBOX first
// and by itself, so that new mail is in the database as early as possible,
// then by itself the mailbox that holds all mail if there is one (Gmail's
// All Mail, see toSync), then the others in the order the server lists
// them, side by side if Options.Connect is set. Parents that cannot hold messages, such as
// "[Gmail]", are skipped. A mailbox that fails is reported and the others
// are still synced. It returns the sum of what changed.
//
// onDone, if not nil, is called after each mailbox with what changed in it,
// so that news about INBOX need not wait for the rest. The calls come one at
// a time, also when mailboxes are synced side by side.
func (s *Syncer) SyncAll(ctx context.Context, onDone func(mailbox string, res Result)) (Result, error) {
	boxes, err := s.source.ListMailboxes(ctx)
	if err != nil {
		return Result{}, fmt.Errorf("list mailboxes: %w", err)
	}
	s.forgetGone(ctx, boxes)
	alone, rest := s.toSync(boxes)
	now := s.statuses(ctx, append(slices.Clone(alone), rest...))

	var (
		mu    sync.Mutex // guards total, errs and the calls of onDone
		total Result
		errs  []error
	)
	syncOne := func(source MailSource, b imap.MailboxInfo) {
		if ctx.Err() != nil {
			return // reported once, below
		}
		on := *s // the same Syncer, over this connection
		on.source = source
		res, err := on.syncUnlessUnchanged(ctx, b.Name, now)
		if err == nil {
			err = s.db.SetMailboxRole(ctx, s.accountID, b.Name, b.Role())
		}
		mu.Lock()
		defer mu.Unlock()
		total.New += res.New
		total.Updated += res.Updated
		total.Removed += res.Removed
		if err != nil {
			s.log.Warn("sync of a mailbox failed; going on with the others", "mailbox", b.Name, "err", err)
			errs = append(errs, fmt.Errorf("%s: %w", b.Name, err))
		}
		if onDone != nil {
			onDone(b.Name, res)
		}
	}

	// Each connection takes the next mailbox from the queue until none is
	// left. The others log in while INBOX and All Mail sync, so they are ready
	// then; one that cannot leaves its share to the others.
	queue := make(chan imap.MailboxInfo)
	work := func(source MailSource) {
		for b := range queue {
			syncOne(source, b)
		}
	}
	var workers sync.WaitGroup
	if s.connect != nil {
		for range min(s.parallel, s.neverSynced(ctx, rest)) - 1 {
			workers.Go(func() {
				source, closeSource, err := s.connect(ctx)
				if err != nil {
					s.log.Warn("could not open another connection to sync on; going on with fewer", "err", err)
					return
				}
				defer closeSource()
				work(source)
			})
		}
	}

	for _, b := range alone {
		syncOne(s.source, b)
	}
	workers.Go(func() { work(s.source) })
	for _, b := range rest {
		queue <- b
	}
	close(queue)
	workers.Wait()

	if err := ctx.Err(); err != nil {
		errs = append(errs, err)
	}
	return total, errors.Join(errs...)
}

// forgetGone forgets the mailboxes the server no longer has, with what was
// stored of them: labels deleted or renamed in another program, such as
// Gmail on the web. A renamed one comes back under its new name with this
// sync. It is not an error if that fails; the mail is still there.
func (s *Syncer) forgetGone(ctx context.Context, boxes []imap.MailboxInfo) {
	names := make([]string, len(boxes))
	for i, b := range boxes {
		names[i] = b.Name
	}
	gone, err := s.db.ForgetMailboxes(ctx, s.accountID, names)
	if err != nil {
		s.log.Warn("could not forget the mailboxes the server no longer has", "err", err)
		return
	}
	if len(gone) > 0 {
		s.log.Info("forgot mailboxes the server no longer has", "mailboxes", gone)
	}
}

// statuses asks the server what each of the mailboxes holds now, in one
// round trip, before any is synced. nil if it cannot tell: then every
// mailbox is synced in full, as without it.
func (s *Syncer) statuses(ctx context.Context, boxes []imap.MailboxInfo) map[string]imap.MailboxStatus {
	names := make([]string, len(boxes))
	for i, b := range boxes {
		names[i] = b.Name
	}
	now, err := s.source.Statuses(ctx, names)
	if err != nil {
		s.log.Debug("no mailbox status; syncing every mailbox in full", "err", err)
		return nil
	}
	return now
}

// syncUnlessUnchanged syncs the named mailbox, unless the server says of it
// what it said when its last complete sync began (now holds what it says
// now): the same UIDNEXT (no new mail), the same number of messages (none
// deleted) and the same HIGHESTMODSEQ (no flag changed, nothing else
// either). Then there is nothing to do, and the three commands of a sync
// (SELECT, new UIDs, flags) are saved: on Gmail, a second or more for each
// mailbox. Without HIGHESTMODSEQ a changed flag would go unseen, so a
// server that keeps none always gets the whole sync.
//
// What the server said now is kept once the sync completes. Something that
// changes during the sync changes it again, so the next sync looks.
func (s *Syncer) syncUnlessUnchanged(ctx context.Context, name string, now map[string]imap.MailboxStatus) (Result, error) {
	st, known := now[name]
	known = known && st.ModSeq != 0
	seen := store.ServerState{UIDNext: st.UIDNext, Messages: st.Messages, ModSeq: st.ModSeq}
	if known {
		mb, err := s.db.UpsertMailbox(ctx, s.accountID, name)
		if err != nil {
			return Result{}, err
		}
		if !mb.LastSyncedAt.IsZero() && mb.UIDValidity == st.UIDValidity && mb.Seen == seen {
			s.log.Debug("mailbox unchanged", "mailbox", name)
			// Looked at all the same, as a sync would record.
			return Result{}, s.db.UpdateMailboxState(ctx, mb.ID, mb.UIDValidity, mb.LastUID)
		}
	}
	res, err := s.SyncMailbox(ctx, name)
	if err != nil || !known {
		return res, err
	}
	mb, err := s.db.UpsertMailbox(ctx, s.accountID, name)
	if err != nil {
		return res, err
	}
	return res, s.db.SetServerState(ctx, mb.ID, seen)
}

// neverSynced counts the mailboxes of boxes that were never synced. Only
// those are worth more connections: their first sync downloads up to
// InitialLimit messages each, as when an account was just added. A sync of
// mailboxes synced before finds a few new messages at most, and over one
// connection takes about as long as the logins of more would; logging in
// again and again also makes Gmail slow down, seconds per login.
func (s *Syncer) neverSynced(ctx context.Context, boxes []imap.MailboxInfo) int {
	n := 0
	for _, b := range boxes {
		mb, err := s.db.UpsertMailbox(ctx, s.accountID, b.Name)
		if err == nil && mb.LastSyncedAt.IsZero() {
			n++
		}
	}
	return n
}

// toSync picks the mailboxes SyncAll syncs. alone come first, one after
// another: INBOX, where new mail arrives, and then the mailbox that holds
// all mail if there is one (Gmail's All Mail). The others, which may go side
// by side, then find most of their messages stored already, and copy them
// instead of downloading them (see fetchAndSave).
func (s *Syncer) toSync(boxes []imap.MailboxInfo) (alone, others []imap.MailboxInfo) {
	var inbox, all *imap.MailboxInfo
	for _, b := range boxes {
		switch {
		case !b.Selectable():
		case strings.EqualFold(b.Name, "INBOX"):
			inbox = &b
		case len(s.only) > 0 && !slices.Contains(s.only, b.Name):
		case b.Role() == "all" && all == nil:
			all = &b
		default:
			others = append(others, b)
		}
	}
	if inbox == nil { // every server has one, even if it forgot to list it
		inbox = &imap.MailboxInfo{Name: "INBOX"}
	}
	alone = []imap.MailboxInfo{*inbox}
	if all != nil {
		alone = append(alone, *all)
	}
	return alone, others
}

// SyncMailbox brings the local copy of the named mailbox in line with the
// server: it downloads messages that are not stored yet, updates the flags of
// stored ones and removes those that were deleted or moved away on the server.
//
// The first run downloads only the newest InitialLimit messages. Later runs
// take everything with a UID above the last one stored. Progress is recorded
// after every batch, so an interrupted sync continues where it stopped.
func (s *Syncer) SyncMailbox(ctx context.Context, name string) (Result, error) {
	started := time.Now()
	log := s.log.With("mailbox", name)
	log.Info("sync started")

	remote, err := s.source.Select(ctx, name)
	if err != nil {
		return Result{}, fmt.Errorf("select %s: %w", name, err)
	}
	mb, err := s.db.UpsertMailbox(ctx, s.accountID, name)
	if err != nil {
		return Result{}, err
	}

	// A message is identified by the pair (UIDVALIDITY, UID). If the server
	// changed UIDVALIDITY, the UIDs we stored may now point to other messages.
	// UIDVALIDITY 0 means "never synced": servers never use 0.
	if mb.UIDValidity != 0 && mb.UIDValidity != remote.UIDValidity {
		log.Warn("UIDVALIDITY changed, discarding the local copy",
			"old", mb.UIDValidity, "new", remote.UIDValidity)
		if err := s.db.ResetMailbox(ctx, mb.ID, remote.UIDValidity); err != nil {
			return Result{}, err
		}
		mb.UIDValidity, mb.LastUID, mb.LastSyncedAt = remote.UIDValidity, 0, time.Time{}
	}

	firstSync := mb.LastSyncedAt.IsZero()
	uids, err := s.pending(ctx, mb)
	if err != nil {
		return Result{}, err
	}

	var res Result
	res.New, err = s.download(ctx, log, mb, remote.UIDValidity, uids)
	if err != nil {
		return res, err
	}
	// The first sync takes only the newest messages. If that was all of them,
	// there is nothing older to fetch later.
	if firstSync && remote.NumMessages <= uint32(s.initialLimit) {
		if err := s.db.SetHistoryComplete(ctx, mb.ID); err != nil {
			return res, err
		}
	}

	if len(uids) == 0 {
		// Nothing to download, but remember that we looked (and the UIDVALIDITY).
		if err := s.db.UpdateMailboxState(ctx, mb.ID, remote.UIDValidity, mb.LastUID); err != nil {
			return res, err
		}
	}

	res.Updated, res.Removed, err = s.reconcile(ctx, log, mb)
	if err != nil {
		return res, err
	}

	log.Info("sync finished", "new", res.New, "updated", res.Updated, "removed", res.Removed,
		"duration", time.Since(started).Round(time.Millisecond))
	return res, nil
}

// Backfill downloads up to n messages of the named mailbox that are older
// than the oldest one stored. The first sync takes only the newest messages;
// older mail is fetched like this when someone scrolls to it. It reports how
// many messages it stored and whether the mailbox is now complete, with
// nothing older left on the server. The mailbox must have been synced.
func (s *Syncer) Backfill(ctx context.Context, name string, n int) (stored int, complete bool, err error) {
	remote, err := s.source.Select(ctx, name)
	if err != nil {
		return 0, false, fmt.Errorf("select %s: %w", name, err)
	}
	mb, err := s.db.UpsertMailbox(ctx, s.accountID, name)
	if err != nil {
		return 0, false, err
	}
	if mb.LastSyncedAt.IsZero() {
		return 0, false, fmt.Errorf("%s: %w", name, ErrNotSynced)
	}
	if mb.UIDValidity != remote.UIDValidity {
		// The stored UIDs mean nothing any more; a sync starts over.
		return 0, false, fmt.Errorf("%s: %w", name, imap.ErrUIDValidityChanged)
	}

	oldest, err := s.db.OldestUID(ctx, mb.ID)
	if err != nil {
		return 0, false, err
	}
	if oldest == 0 { // nothing stored: the mailbox was empty at the last sync
		if err := s.db.SetHistoryComplete(ctx, mb.ID); err != nil {
			return 0, false, err
		}
		return 0, true, nil
	}

	// One more than wanted: if it comes, there is still older mail after
	// these n, the same trick as the API's page size + 1.
	uids, err := s.source.UIDsBefore(ctx, oldest, n+1)
	if err != nil {
		return 0, false, fmt.Errorf("list older uids: %w", err)
	}
	complete = len(uids) <= n
	if !complete {
		uids = uids[1:] // drop the oldest; it comes with the next call
	}
	// How far down this call reaches: messages a search found at or above
	// it become part of the run. When nothing older is left, all of them.
	var reach uint32
	if !complete && len(uids) > 0 {
		reach = uids[0]
	}

	// Newest first, so an interrupted backfill leaves no hole: what is stored
	// is always everything from some UID up, and the next call continues
	// below the oldest. Oldest first, an interruption would keep the oldest
	// few, and the next call would start below them and skip the rest.
	slices.Reverse(uids)
	log := s.log.With("mailbox", name)

	// A search on the server may have stored some of them already; those
	// need no download, they join the run below.
	have, err := s.db.StoredUIDs(ctx, mb.ID, uids)
	if err != nil {
		return 0, false, err
	}
	uids = slices.DeleteFunc(uids, func(uid uint32) bool { return have[uid] })

	for batch := range slices.Chunk(uids, s.batchSize) {
		n, err := s.fetchAndSave(ctx, log, mb.ID, batch, false)
		stored += n
		if err != nil {
			return stored, false, fmt.Errorf("fetch older messages: %w", err)
		}
		// Unlike download, no UpdateMailboxState: LastUID marks the newest
		// message, and these are older.
	}
	// Messages a search found that the run has now reached become part of
	// it, and show in the list.
	joined, err := s.db.JoinFound(ctx, mb.ID, reach)
	if err != nil {
		return stored, false, err
	}
	stored += joined
	if complete {
		if err := s.db.SetHistoryComplete(ctx, mb.ID); err != nil {
			return stored, false, err
		}
	}
	log.Info("older messages fetched", "stored", stored, "complete", complete)
	return stored, complete, nil
}

// pending returns the UIDs that still have to be downloaded, ascending.
func (s *Syncer) pending(ctx context.Context, mb store.Mailbox) ([]uint32, error) {
	if mb.LastSyncedAt.IsZero() {
		uids, err := s.source.LatestUIDs(ctx, s.initialLimit)
		if err != nil {
			return nil, fmt.Errorf("list latest uids: %w", err)
		}
		return uids, nil
	}

	uids, err := s.source.UIDsAfter(ctx, mb.LastUID)
	if err != nil {
		return nil, fmt.Errorf("list new uids: %w", err)
	}
	// IMAP quirk: "UID FETCH n:*" always returns the newest message, even when
	// its UID is below n. Without this filter an up-to-date mailbox would look
	// like it has a new message on every sync.
	return slices.DeleteFunc(uids, func(uid uint32) bool { return uid <= mb.LastUID }), nil
}

// download fetches and saves uids in batches, recording progress after each.
func (s *Syncer) download(ctx context.Context, log *slog.Logger, mb store.Mailbox, uidValidity uint32, uids []uint32) (int, error) {
	newCount := 0
	for batch := range slices.Chunk(uids, s.batchSize) {
		if err := ctx.Err(); err != nil {
			return newCount, err
		}

		n, err := s.fetchAndSave(ctx, log, mb.ID, batch, false)
		newCount += n
		if err != nil {
			return newCount, fmt.Errorf("fetch messages: %w", err)
		}

		// Batches are ascending, so the last UID is the highest. Recorded even
		// if the server no longer had some of them (deleted in the meantime).
		last := batch[len(batch)-1]
		if err := s.db.UpdateMailboxState(ctx, mb.ID, uidValidity, last); err != nil {
			return newCount, err
		}
		log.Info("batch saved", "last_uid", last, "new", newCount)
	}
	return newCount, nil
}

// fetchAndSave stores the messages with the given UIDs in the mailbox, in
// the order of uids, and reports how many were new; found is as for
// store.SaveFoundMessage. A message stored already in another mailbox of
// the account is copied from there instead of downloaded again (see
// store.CopyKey): Gmail keeps one message in INBOX, All Mail, Important and
// its labels.
func (s *Syncer) fetchAndSave(ctx context.Context, log *slog.Logger, mailboxID int64, uids []uint32, found bool) (int, error) {
	infos, err := s.source.Describe(ctx, uids)
	if err != nil {
		return 0, err
	}
	byUID := make(map[uint32]imap.MessageInfo, len(infos))
	keyOf := map[uint32]store.CopyKey{}
	var keys []store.CopyKey
	for _, info := range infos {
		byUID[info.UID] = info
		if k, ok := store.NewCopyKey(info.MessageID, store.ServerFacts{Size: info.Size, Date: info.Date}); ok {
			keyOf[info.UID] = k
			keys = append(keys, k)
		}
	}
	copies, err := s.db.FindCopies(ctx, s.accountID, keys)
	if err != nil {
		return 0, err
	}
	copyFrom := func(uid uint32) (int64, bool) {
		k, ok := keyOf[uid]
		if !ok {
			return 0, false
		}
		from, ok := copies[k]
		return from, ok
	}

	var download []imap.MessageInfo
	for _, info := range infos {
		if _, ok := copyFrom(info.UID); !ok {
			download = append(download, info)
		}
	}
	msgs, err := s.source.FetchDescribed(ctx, download)
	if err != nil {
		return 0, err
	}
	fetched := make(map[uint32]imap.RawMessage, len(msgs))
	for _, m := range msgs {
		fetched[m.UID] = m
	}

	// In the order the caller asked for: an interrupted backfill must leave
	// no hole (see Backfill).
	stored, copied := 0, 0
	for _, uid := range uids {
		info, ok := byUID[uid]
		if !ok {
			continue // gone from the server meanwhile
		}
		var inserted bool
		if from, ok := copyFrom(uid); ok {
			inserted, err = s.db.CopyMessage(ctx, from, mailboxID, uid, imap.NormalizeFlags(info.Flags), found)
			if errors.Is(err, store.ErrNotFound) {
				// The stored one was deleted meanwhile: download it after all.
				inserted, err = s.fetchOneAndSave(ctx, log, mailboxID, info, found)
			} else if inserted {
				copied++
			}
		} else if m, ok := fetched[uid]; ok {
			inserted, err = s.save(ctx, log, mailboxID, m, found)
		}
		if err != nil {
			return stored, err
		}
		if inserted {
			stored++
		}
	}
	if copied > 0 {
		log.Info("copied from other mailboxes instead of downloading", "copied", copied)
	}
	return stored, nil
}

// fetchOneAndSave downloads one described message and stores it.
func (s *Syncer) fetchOneAndSave(ctx context.Context, log *slog.Logger, mailboxID int64, info imap.MessageInfo, found bool) (bool, error) {
	msgs, err := s.source.FetchDescribed(ctx, []imap.MessageInfo{info})
	if err != nil || len(msgs) == 0 {
		return false, err // none: gone from the server too
	}
	return s.save(ctx, log, mailboxID, msgs[0], found)
}

// save parses one message and stores it, as found by a search on the server
// if found is true. A message that cannot be parsed is still stored (raw,
// with a placeholder subject): skipping it would leave it missing forever,
// and keeping the raw bytes lets us parse it again later.
func (s *Syncer) save(ctx context.Context, log *slog.Logger, mailboxID int64, m imap.RawMessage, found bool) (bool, error) {
	msg, err := mail.Parse(bytes.NewReader(m.Raw))
	switch {
	case msg == nil:
		log.Warn("message is unreadable, storing it unparsed", "uid", m.UID, "error", err)
		msg = &mail.Message{Subject: "(unreadable message)"}
	case err != nil:
		log.Warn("message is only partly readable", "uid", m.UID, "error", err)
	}

	saveMessage := s.db.SaveMessage
	if found {
		saveMessage = s.db.SaveFoundMessage
	}
	facts := store.ServerFacts{Size: m.Size, Date: m.Date}
	inserted, err := saveMessage(ctx, mailboxID, m.UID, m.Raw, imap.NormalizeFlags(m.Flags), msg, facts)
	if err != nil {
		return false, fmt.Errorf("save message uid %d: %w", m.UID, err)
	}
	return inserted, nil
}

// reconcile compares the stored messages with the server: flags that changed
// there (read, starred) are copied, and messages that no longer exist there
// (deleted or moved away) are removed from the local copy.
func (s *Syncer) reconcile(ctx context.Context, log *slog.Logger, mb store.Mailbox) (updated, removed int, err error) {
	// Local first: only messages stored by now are compared. One that
	// Backfill stores meanwhile is older than the range asked for below and
	// would look deleted from the server.
	local, err := s.db.MessageFlags(ctx, mb.ID)
	if err != nil {
		return 0, 0, err
	}
	if len(local) == 0 {
		return 0, 0, nil
	}
	// After the local flags: a message a search stores meanwhile is in
	// neither, one that joins the run meanwhile is taken as part of it.
	found, err := s.db.FoundUIDs(ctx, mb.ID)
	if err != nil {
		return 0, 0, err
	}
	isFound := make(map[uint32]bool, len(found))
	for _, uid := range found {
		isFound[uid] = true
	}

	// The older messages on the server are not stored, so there is nothing
	// to compare them with; asking only from the oldest one of the run keeps
	// the answer small on a mailbox like Gmail's All Mail. The messages a
	// search found below the run are asked for by their UIDs.
	remote := map[uint32][]string{}
	var from uint32
	for uid := range local {
		if !isFound[uid] && (from == 0 || uid < from) {
			from = uid
		}
	}
	if from != 0 {
		if remote, err = s.source.Flags(ctx, from); err != nil {
			return 0, 0, fmt.Errorf("list server flags: %w", err)
		}
	}
	var ask []uint32
	for uid := range local {
		if isFound[uid] && (from == 0 || uid < from) {
			ask = append(ask, uid)
		}
	}
	if len(ask) > 0 {
		flags, err := s.source.FlagsOf(ctx, ask)
		if err != nil {
			return 0, 0, fmt.Errorf("list server flags of found messages: %w", err)
		}
		maps.Copy(remote, flags)
	}

	var gone []uint32
	for uid, localFlags := range local {
		remoteFlags, exists := remote[uid]
		if !exists {
			gone = append(gone, uid)
			continue
		}
		want := imap.NormalizeFlags(remoteFlags)
		if slices.Equal(want, imap.NormalizeFlags(localFlags)) {
			continue
		}
		if err := s.db.SetFlags(ctx, mb.ID, uid, want); err != nil {
			return updated, 0, err
		}
		updated++
	}

	slices.Sort(gone) // map order is random; keep logs and tests stable
	if len(gone) > 0 {
		log.Info("removing messages that are gone from the server", "uids", gone)
	}
	removed, err = s.db.DeleteMessages(ctx, mb.ID, gone)
	if err != nil {
		return updated, 0, err
	}
	return updated, removed, nil
}

// SearchServer asks the mail server for the messages of the named mailbox
// that match cr, and stores those that are older than the run the sync
// keeps and not stored yet: up to max of them, the newest first. They show
// in a search, not yet in the mailbox's list (see store.SaveFoundMessage).
// Newer messages are left to the sync. It reports how many it stored and
// whether it left more behind. The mailbox must have been synced.
func (s *Syncer) SearchServer(ctx context.Context, name string, cr imap.Criteria, max int) (stored int, more bool, err error) {
	remote, err := s.source.Select(ctx, name)
	if err != nil {
		return 0, false, fmt.Errorf("select %s: %w", name, err)
	}
	mb, err := s.db.UpsertMailbox(ctx, s.accountID, name)
	if err != nil {
		return 0, false, err
	}
	if mb.LastSyncedAt.IsZero() {
		return 0, false, fmt.Errorf("%s: %w", name, ErrNotSynced)
	}
	if mb.UIDValidity != remote.UIDValidity {
		return 0, false, fmt.Errorf("%s: %w", name, imap.ErrUIDValidityChanged)
	}
	oldest, err := s.db.OldestUID(ctx, mb.ID)
	if err != nil {
		return 0, false, err
	}

	uids, err := s.source.Search(ctx, cr)
	if err != nil {
		return 0, false, fmt.Errorf("search %s: %w", name, err)
	}
	// Only below the run: anything at or above its oldest message is
	// stored already, or new mail the next sync brings.
	uids = slices.DeleteFunc(uids, func(uid uint32) bool { return oldest != 0 && uid >= oldest })
	have, err := s.db.StoredUIDs(ctx, mb.ID, uids)
	if err != nil {
		return 0, false, err
	}
	uids = slices.DeleteFunc(uids, func(uid uint32) bool { return have[uid] })

	slices.Reverse(uids) // newest first
	if len(uids) > max {
		uids, more = uids[:max], true
	}
	log := s.log.With("mailbox", name)
	for batch := range slices.Chunk(uids, s.batchSize) {
		n, err := s.fetchAndSave(ctx, log, mb.ID, batch, true)
		stored += n
		if err != nil {
			return stored, more, fmt.Errorf("fetch found messages: %w", err)
		}
	}
	log.Info("searched the server", "stored", stored, "more", more)
	return stored, more, nil
}
