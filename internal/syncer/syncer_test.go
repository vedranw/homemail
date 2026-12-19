package syncer

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"slices"
	"testing"
	"time"

	"github.com/vedranw/homemail/internal/imap"
	"github.com/vedranw/homemail/internal/mail"
	"github.com/vedranw/homemail/internal/store"
)

var errBoom = errors.New("boom")

// fakeSource is an in-memory mailbox standing in for an IMAP server.
type fakeSource struct {
	validity uint32
	msgs     map[uint32][]byte   // UID -> raw message
	flags    map[uint32][]string // UID -> flags

	selectErr       error
	failFetchOnCall int // 1-based number of the Fetch call that fails; 0 = never
	fetchCalls      [][]uint32
	flagsFrom       []uint32   // the from of every Flags call
	flagsOf         [][]uint32 // the UIDs of every FlagsOf call
	matches         []uint32   // the UIDs Search finds

	// For SyncAll: the mailboxes the server lists, which were selected, and
	// errors for selecting particular ones.
	mailboxes  []imap.MailboxInfo
	listErr    error
	selected   []string
	selectErrs map[string]error
	onSelect   func(name string) // if not nil, called by every Select

	// For Statuses: the HIGHESTMODSEQ every mailbox reports (0: the server
	// keeps none), an error, and how often it was asked.
	modSeq    uint64
	statusErr error
	statuses  int
}

func (f *fakeSource) Statuses(_ context.Context, names []string) (map[string]imap.MailboxStatus, error) {
	f.statuses++
	if f.statusErr != nil {
		return nil, f.statusErr
	}
	all := f.sortedUIDs()
	st := imap.MailboxStatus{UIDValidity: f.validity, UIDNext: 1, Messages: uint32(len(all)), ModSeq: f.modSeq}
	if len(all) > 0 {
		st.UIDNext = all[len(all)-1] + 1
	}
	out := map[string]imap.MailboxStatus{}
	for _, name := range names {
		out[name] = st
	}
	return out, nil
}

func (f *fakeSource) ListMailboxes(context.Context) ([]imap.MailboxInfo, error) {
	return f.mailboxes, f.listErr
}

func (f *fakeSource) UIDsBefore(_ context.Context, before uint32, n int) ([]uint32, error) {
	var out []uint32
	for _, uid := range f.sortedUIDs() {
		if uid < before {
			out = append(out, uid)
		}
	}
	if len(out) > n {
		out = out[len(out)-n:]
	}
	return out, nil
}

func newFakeSource(validity uint32, uids ...uint32) *fakeSource {
	f := &fakeSource{validity: validity, msgs: map[uint32][]byte{}, flags: map[uint32][]string{}}
	for _, uid := range uids {
		f.add(uid)
	}
	return f
}

func (f *fakeSource) add(uid uint32) {
	f.msgs[uid] = []byte(fmt.Sprintf(
		"From: a@example.com\r\nSubject: mail %d\r\nDate: Tue, 20 Oct 2026 14:03:00 +0000\r\n\r\nbody %d\r\n", uid, uid))
}

func (f *fakeSource) sortedUIDs() []uint32 {
	uids := make([]uint32, 0, len(f.msgs))
	for uid := range f.msgs {
		uids = append(uids, uid)
	}
	slices.Sort(uids)
	return uids
}

func (f *fakeSource) Select(_ context.Context, name string) (imap.MailboxState, error) {
	f.selected = append(f.selected, name)
	if f.onSelect != nil {
		f.onSelect(name)
	}
	if f.selectErr != nil {
		return imap.MailboxState{}, f.selectErr
	}
	if err := f.selectErrs[name]; err != nil {
		return imap.MailboxState{}, err
	}
	all := f.sortedUIDs()
	state := imap.MailboxState{UIDValidity: f.validity, NumMessages: uint32(len(all)), UIDNext: 1}
	if len(all) > 0 {
		state.UIDNext = all[len(all)-1] + 1
	}
	return state, nil
}

// UIDsAfter behaves like a real server: "after+1:*" also returns the newest
// message when nothing is newer than after. The syncer must cope with that.
func (f *fakeSource) UIDsAfter(_ context.Context, after uint32) ([]uint32, error) {
	all := f.sortedUIDs()
	var out []uint32
	for _, uid := range all {
		if uid > after {
			out = append(out, uid)
		}
	}
	if len(out) == 0 && len(all) > 0 {
		out = []uint32{all[len(all)-1]}
	}
	return out, nil
}

func (f *fakeSource) LatestUIDs(_ context.Context, n int) ([]uint32, error) {
	all := f.sortedUIDs()
	if len(all) > n {
		all = all[len(all)-n:]
	}
	return all, nil
}

// fakeDate is when every fake message arrived on the server.
var fakeDate = time.Date(2026, 10, 20, 14, 3, 0, 0, time.UTC)

func (f *fakeSource) Describe(_ context.Context, uids []uint32) ([]imap.MessageInfo, error) {
	var out []imap.MessageInfo
	for _, uid := range uids {
		if raw, ok := f.msgs[uid]; ok {
			out = append(out, imap.MessageInfo{UID: uid, Flags: f.flags[uid], Size: int64(len(raw)),
				Date: fakeDate, MessageID: mail.HeaderMessageID(raw)})
		}
	}
	return out, nil
}

// FetchDescribed records the UIDs of every call: those are the downloads.
func (f *fakeSource) FetchDescribed(_ context.Context, infos []imap.MessageInfo) ([]imap.RawMessage, error) {
	if len(infos) == 0 {
		return nil, nil
	}
	var uids []uint32
	for _, info := range infos {
		uids = append(uids, info.UID)
	}
	f.fetchCalls = append(f.fetchCalls, uids)
	if f.failFetchOnCall == len(f.fetchCalls) {
		return nil, errBoom
	}
	var out []imap.RawMessage
	for _, uid := range uids {
		if raw, ok := f.msgs[uid]; ok {
			out = append(out, imap.RawMessage{UID: uid, Raw: raw, Flags: f.flags[uid], Size: int64(len(raw)), Date: fakeDate})
		}
	}
	return out, nil
}

func (f *fakeSource) FlagsOf(_ context.Context, uids []uint32) (map[uint32][]string, error) {
	f.flagsOf = append(f.flagsOf, slices.Clone(uids))
	out := map[uint32][]string{}
	for _, uid := range uids {
		if _, ok := f.msgs[uid]; ok {
			out[uid] = f.flags[uid]
		}
	}
	return out, nil
}

// Search finds the messages whose UID is in f.matches.
func (f *fakeSource) Search(context.Context, imap.Criteria) ([]uint32, error) {
	var out []uint32
	for _, uid := range f.sortedUIDs() {
		if slices.Contains(f.matches, uid) {
			out = append(out, uid)
		}
	}
	return out, nil
}

func (f *fakeSource) Flags(_ context.Context, from uint32) (map[uint32][]string, error) {
	f.flagsFrom = append(f.flagsFrom, from)
	out := map[uint32][]string{}
	for uid := range f.msgs {
		if uid >= from {
			out[uid] = f.flags[uid]
		}
	}
	return out, nil
}

type stateCall struct{ validity, lastUID uint32 }

// fakeStore keeps one mailbox and its messages in memory.
type fakeStore struct {
	created  bool
	mb       store.Mailbox
	subjects map[uint32]string   // UID -> parsed subject of the stored message
	flags    map[uint32][]string // UID -> stored flags
	states   []stateCall         // every UpdateMailboxState call, in order
	resets   []uint32            // UIDVALIDITY values passed to ResetMailbox
	roles    map[string]string   // mailbox name -> role, from SetMailboxRole
	complete bool                // SetHistoryComplete was called
	found    map[uint32]bool     // UIDs stored by SaveFoundMessage, not joined yet

	elsewhere     map[store.CopyKey]int64 // messages stored in other mailboxes, for FindCopies
	elsewhereGone bool                    // CopyMessage finds them deleted meanwhile

	kept      []string // the names ForgetMailboxes was told to keep
	gone      []string // what ForgetMailboxes answers
	forgetErr error
}

func (f *fakeStore) ForgetMailboxes(_ context.Context, _ int64, keep []string) ([]string, error) {
	f.kept = keep
	return f.gone, f.forgetErr
}

func (f *fakeStore) OldestUID(context.Context, int64) (uint32, error) {
	for _, uid := range f.storedUIDs() {
		if !f.found[uid] {
			return uid, nil
		}
	}
	return 0, nil
}

func (f *fakeStore) SaveFoundMessage(ctx context.Context, id int64, uid uint32, raw []byte, flags []string, m *mail.Message, facts store.ServerFacts) (bool, error) {
	inserted, err := f.SaveMessage(ctx, id, uid, raw, flags, m, facts)
	if inserted {
		if f.found == nil {
			f.found = map[uint32]bool{}
		}
		f.found[uid] = true
	}
	return inserted, err
}

func (f *fakeStore) FoundUIDs(context.Context, int64) ([]uint32, error) {
	var out []uint32
	for _, uid := range f.storedUIDs() {
		if f.found[uid] {
			out = append(out, uid)
		}
	}
	return out, nil
}

func (f *fakeStore) StoredUIDs(_ context.Context, _ int64, uids []uint32) (map[uint32]bool, error) {
	out := map[uint32]bool{}
	for _, uid := range uids {
		if _, ok := f.subjects[uid]; ok {
			out[uid] = true
		}
	}
	return out, nil
}

func (f *fakeStore) JoinFound(_ context.Context, _ int64, from uint32) (int, error) {
	n := 0
	for uid := range f.found {
		if uid >= from {
			delete(f.found, uid)
			n++
		}
	}
	return n, nil
}

func (f *fakeStore) SetHistoryComplete(context.Context, int64) error {
	f.complete = true
	return nil
}

func (f *fakeStore) SetMailboxRole(_ context.Context, _ int64, name, role string) error {
	if f.roles == nil {
		f.roles = map[string]string{}
	}
	f.roles[name] = role
	return nil
}

func newFakeStore() *fakeStore {
	return &fakeStore{subjects: map[uint32]string{}, flags: map[uint32][]string{}}
}

func (f *fakeStore) UpsertMailbox(_ context.Context, accountID int64, name string) (store.Mailbox, error) {
	if !f.created {
		f.mb = store.Mailbox{ID: 1, AccountID: accountID, Name: name}
		f.created = true
	}
	return f.mb, nil
}

func (f *fakeStore) SaveMessage(_ context.Context, _ int64, uid uint32, _ []byte, flags []string, m *mail.Message, _ store.ServerFacts) (bool, error) {
	if _, exists := f.subjects[uid]; exists {
		return false, nil
	}
	f.subjects[uid] = m.Subject
	f.flags[uid] = flags
	return true, nil
}

// FindCopies finds what the test put in stored: messages of other
// mailboxes, by their key.
func (f *fakeStore) FindCopies(_ context.Context, _ int64, keys []store.CopyKey) (map[store.CopyKey]int64, error) {
	out := map[store.CopyKey]int64{}
	for _, k := range keys {
		if id, ok := f.elsewhere[k]; ok {
			out[k] = id
		}
	}
	return out, nil
}

func (f *fakeStore) CopyMessage(_ context.Context, from, _ int64, uid uint32, flags []string, fromSearch bool) (bool, error) {
	if f.elsewhereGone {
		return false, store.ErrNotFound
	}
	if _, exists := f.subjects[uid]; exists {
		return false, nil
	}
	f.subjects[uid] = fmt.Sprintf("copy of %d", from)
	f.flags[uid] = flags
	if fromSearch {
		if f.found == nil {
			f.found = map[uint32]bool{}
		}
		f.found[uid] = true
	}
	return true, nil
}

func (f *fakeStore) MessageFlags(context.Context, int64) (map[uint32][]string, error) {
	out := map[uint32][]string{}
	for uid, flags := range f.flags {
		out[uid] = flags
	}
	return out, nil
}

func (f *fakeStore) SetFlags(_ context.Context, _ int64, uid uint32, flags []string) error {
	f.flags[uid] = flags
	return nil
}

func (f *fakeStore) DeleteMessages(_ context.Context, _ int64, uids []uint32) (int, error) {
	for _, uid := range uids {
		delete(f.subjects, uid)
		delete(f.flags, uid)
		delete(f.found, uid)
	}
	return len(uids), nil
}

func (f *fakeStore) UpdateMailboxState(_ context.Context, _ int64, validity, lastUID uint32) error {
	f.mb.UIDValidity, f.mb.LastUID, f.mb.LastSyncedAt = validity, lastUID, time.Now()
	f.states = append(f.states, stateCall{validity, lastUID})
	return nil
}

func (f *fakeStore) SetServerState(_ context.Context, _ int64, st store.ServerState) error {
	f.mb.Seen = st
	return nil
}

func (f *fakeStore) ResetMailbox(_ context.Context, _ int64, validity uint32) error {
	f.subjects = map[uint32]string{}
	f.flags = map[uint32][]string{}
	f.mb.UIDValidity, f.mb.LastUID, f.mb.LastSyncedAt = validity, 0, time.Time{}
	f.resets = append(f.resets, validity)
	return nil
}

func (f *fakeStore) storedUIDs() []uint32 {
	uids := make([]uint32, 0, len(f.subjects))
	for uid := range f.subjects {
		uids = append(uids, uid)
	}
	slices.Sort(uids)
	return uids
}

func newTestSyncer(src MailSource, db MessageStore, opts Options) *Syncer {
	opts.Logger = slog.New(slog.NewTextHandler(io.Discard, nil))
	return New(src, db, 1, opts)
}

func mustSync(t *testing.T, s *Syncer) Result {
	t.Helper()
	res, err := s.SyncMailbox(context.Background(), "INBOX")
	if err != nil {
		t.Fatalf("SyncMailbox() error: %v", err)
	}
	return res
}

func wantUIDs(t *testing.T, what string, got []uint32, want ...uint32) {
	t.Helper()
	if !slices.Equal(got, want) {
		t.Errorf("%s = %v, want %v", what, got, want)
	}
}

func TestFirstSyncTakesOnlyTheNewest(t *testing.T) {
	src := newFakeSource(100, 1, 2, 3, 4, 5, 6, 7, 8, 9, 10)
	db := newFakeStore()
	s := newTestSyncer(src, db, Options{InitialLimit: 3})

	n := mustSync(t, s).New

	if n != 3 {
		t.Errorf("new = %d, want 3", n)
	}
	wantUIDs(t, "stored uids", db.storedUIDs(), 8, 9, 10)
	if db.mb.LastUID != 10 || db.mb.UIDValidity != 100 {
		t.Errorf("mailbox state = uidvalidity %d, last_uid %d, want 100 and 10", db.mb.UIDValidity, db.mb.LastUID)
	}
}

func TestSecondSyncFindsNothing(t *testing.T) {
	src := newFakeSource(100, 1, 2, 3)
	db := newFakeStore()
	s := newTestSyncer(src, db, Options{})

	mustSync(t, s)
	callsAfterFirst := len(src.fetchCalls)
	n := mustSync(t, s).New

	if n != 0 {
		t.Errorf("second sync new = %d, want 0", n)
	}
	if len(src.fetchCalls) != callsAfterFirst {
		t.Errorf("second sync downloaded messages again: %v", src.fetchCalls[callsAfterFirst:])
	}
}

func TestIncrementalSyncFetchesOnlyNewMessages(t *testing.T) {
	src := newFakeSource(100, 1, 2, 3)
	db := newFakeStore()
	s := newTestSyncer(src, db, Options{})
	mustSync(t, s)

	src.add(4)
	src.add(5)
	n := mustSync(t, s).New

	if n != 2 {
		t.Errorf("new = %d, want 2", n)
	}
	wantUIDs(t, "last fetch", src.fetchCalls[len(src.fetchCalls)-1], 4, 5)
	wantUIDs(t, "stored uids", db.storedUIDs(), 1, 2, 3, 4, 5)
}

func TestProgressIsRecordedAfterEveryBatch(t *testing.T) {
	src := newFakeSource(100, 1, 2, 3, 4, 5)
	db := newFakeStore()
	s := newTestSyncer(src, db, Options{BatchSize: 2})

	mustSync(t, s)

	want := []stateCall{{100, 2}, {100, 4}, {100, 5}}
	if !slices.Equal(db.states, want) {
		t.Errorf("recorded states = %v, want %v", db.states, want)
	}
	if len(src.fetchCalls) != 3 {
		t.Errorf("fetch calls = %v, want 3 batches", src.fetchCalls)
	}
}

func TestInterruptedSyncResumes(t *testing.T) {
	src := newFakeSource(100, 1, 2, 3, 4, 5)
	src.failFetchOnCall = 2 // the second batch fails
	db := newFakeStore()
	s := newTestSyncer(src, db, Options{BatchSize: 2})

	res, err := s.SyncMailbox(context.Background(), "INBOX")

	if !errors.Is(err, errBoom) {
		t.Fatalf("SyncMailbox() error = %v, want errBoom", err)
	}
	if n := res.New; n != 2 {
		t.Errorf("new before the failure = %d, want 2", n)
	}
	wantUIDs(t, "stored uids", db.storedUIDs(), 1, 2)
	if db.mb.LastUID != 2 {
		t.Errorf("last_uid = %d, want 2", db.mb.LastUID)
	}

	// The next run must not download the first batch again.
	src.failFetchOnCall = 0
	src.fetchCalls = nil
	n := mustSync(t, s).New

	if n != 3 {
		t.Errorf("new after resume = %d, want 3", n)
	}
	if want := [][]uint32{{3, 4}, {5}}; !slices.EqualFunc(src.fetchCalls, want, slices.Equal) {
		t.Errorf("fetch calls after resume = %v, want %v", src.fetchCalls, want)
	}
	wantUIDs(t, "stored uids", db.storedUIDs(), 1, 2, 3, 4, 5)
}

func TestUIDValidityChangeStartsOver(t *testing.T) {
	src := newFakeSource(100, 1, 2, 3)
	db := newFakeStore()
	s := newTestSyncer(src, db, Options{})
	mustSync(t, s)

	// The server renumbered the mailbox: the same UIDs now mean other messages.
	src = newFakeSource(200, 1, 2)
	src.msgs[1] = []byte("From: b@example.com\r\nSubject: renumbered\r\n\r\nx\r\n")
	s.source = src
	n := mustSync(t, s).New

	wantUIDs(t, "resets", db.resets, 200)
	if n != 2 {
		t.Errorf("new after reset = %d, want 2", n)
	}
	wantUIDs(t, "stored uids", db.storedUIDs(), 1, 2)
	if db.subjects[1] != "renumbered" {
		t.Errorf("subject of uid 1 = %q, want the new message, not the old one", db.subjects[1])
	}
	if db.mb.UIDValidity != 200 {
		t.Errorf("uidvalidity = %d, want 200", db.mb.UIDValidity)
	}
}

func TestEmptyMailboxIsRemembered(t *testing.T) {
	src := newFakeSource(100)
	db := newFakeStore()
	s := newTestSyncer(src, db, Options{})

	if n := mustSync(t, s).New; n != 0 {
		t.Errorf("new = %d, want 0", n)
	}
	if db.mb.UIDValidity != 100 || db.mb.LastSyncedAt.IsZero() {
		t.Errorf("mailbox = %+v, want uidvalidity recorded and marked as synced", db.mb)
	}

	// Mail arrives later; it is found like in any later sync.
	src.add(1)
	if n := mustSync(t, s).New; n != 1 {
		t.Errorf("new after arrival = %d, want 1", n)
	}
}

func TestUnreadableMessageIsStillStored(t *testing.T) {
	src := newFakeSource(100, 1)
	src.msgs[2] = []byte("this is not an email at all")
	db := newFakeStore()
	s := newTestSyncer(src, db, Options{})

	n := mustSync(t, s).New

	if n != 2 {
		t.Errorf("new = %d, want 2 (the unreadable message counts too)", n)
	}
	if db.subjects[2] != "(unreadable message)" {
		t.Errorf("subject of unreadable message = %q", db.subjects[2])
	}
	if db.mb.LastUID != 2 {
		t.Errorf("last_uid = %d, want 2: progress must not get stuck on a bad message", db.mb.LastUID)
	}
}

func TestSelectErrorIsReturned(t *testing.T) {
	src := newFakeSource(100, 1)
	src.selectErr = errBoom
	s := newTestSyncer(src, newFakeStore(), Options{})

	_, err := s.SyncMailbox(context.Background(), "INBOX")

	if !errors.Is(err, errBoom) {
		t.Errorf("SyncMailbox() error = %v, want errBoom", err)
	}
}

func TestCancelledContextStopsSync(t *testing.T) {
	src := newFakeSource(100, 1, 2, 3)
	db := newFakeStore()
	s := newTestSyncer(src, db, Options{})
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	_, err := s.SyncMailbox(ctx, "INBOX")

	if !errors.Is(err, context.Canceled) {
		t.Errorf("SyncMailbox() error = %v, want context.Canceled", err)
	}
	if len(src.fetchCalls) != 0 {
		t.Errorf("messages were downloaded despite the cancelled context: %v", src.fetchCalls)
	}
}

func TestNewMessagesKeepTheirFlags(t *testing.T) {
	src := newFakeSource(100, 1, 2)
	src.flags[1] = []string{`\Seen`, `\Flagged`}
	src.flags[2] = []string{`\Recent`}
	db := newFakeStore()
	s := newTestSyncer(src, db, Options{})

	mustSync(t, s)

	if want := []string{`\Flagged`, `\Seen`}; !slices.Equal(db.flags[1], want) {
		t.Errorf("flags of uid 1 = %q, want %q (sorted)", db.flags[1], want)
	}
	if f := db.flags[2]; f == nil || len(f) != 0 {
		t.Errorf("flags of uid 2 = %#v, want empty (\\Recent is not stored)", f)
	}
}

func TestSyncCopiesFlagChanges(t *testing.T) {
	src := newFakeSource(100, 1, 2, 3)
	db := newFakeStore()
	s := newTestSyncer(src, db, Options{})
	mustSync(t, s)

	src.flags[2] = []string{`\Seen`}
	src.flags[3] = []string{`\Seen`, `\Flagged`}
	res := mustSync(t, s)

	if res.Updated != 2 || res.New != 0 || res.Removed != 0 {
		t.Errorf("result = %+v, want 2 updated and nothing else", res)
	}
	if !slices.Equal(db.flags[2], []string{`\Seen`}) || !slices.Equal(db.flags[3], []string{`\Flagged`, `\Seen`}) {
		t.Errorf("stored flags = %v", db.flags)
	}
}

func TestFlagOrderAndRecentAreNotChanges(t *testing.T) {
	src := newFakeSource(100, 1)
	src.flags[1] = []string{`\Seen`, `\Flagged`}
	db := newFakeStore()
	s := newTestSyncer(src, db, Options{})
	mustSync(t, s)

	// Same flags, other order, plus the session-only \Recent.
	src.flags[1] = []string{`\Recent`, `\Flagged`, `\Seen`}
	res := mustSync(t, s)

	if res.Updated != 0 {
		t.Errorf("updated = %d, want 0", res.Updated)
	}
}

func TestSyncRemovesMessagesGoneFromServer(t *testing.T) {
	src := newFakeSource(100, 1, 2, 3)
	db := newFakeStore()
	s := newTestSyncer(src, db, Options{})
	mustSync(t, s)

	delete(src.msgs, 1) // deleted or moved away on the server
	delete(src.msgs, 3)
	res := mustSync(t, s)

	if res.Removed != 2 || res.New != 0 || res.Updated != 0 {
		t.Errorf("result = %+v, want 2 removed and nothing else", res)
	}
	wantUIDs(t, "stored uids", db.storedUIDs(), 2)
}
