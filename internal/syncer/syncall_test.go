package syncer

import (
	"context"
	"errors"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/vedranw/homemail/internal/imap"
	"github.com/vedranw/homemail/internal/mail"
	"github.com/vedranw/homemail/internal/store"
)

// gmailBoxes is how Gmail lists its mailboxes, INBOX not first.
var gmailBoxes = []imap.MailboxInfo{
	{Name: "Travel"},
	{Name: "[Gmail]", Attrs: []string{`\HasChildren`, `\Noselect`}},
	{Name: "[Gmail]/All Mail", Attrs: []string{`\All`}},
	{Name: "INBOX"},
	{Name: "[Gmail]/Spam", Attrs: []string{`\Junk`}},
	{Name: "[Gmail]/Trash", Attrs: []string{`\Trash`}},
}

func TestSyncAllOrderAndRoles(t *testing.T) {
	src := newFakeSource(7, 1, 2, 3)
	src.mailboxes = gmailBoxes
	db := newFakeStore()
	var done []string

	total, err := New(src, db, 1, Options{}).SyncAll(context.Background(), func(name string, _ Result) {
		done = append(done, name)
	})
	if err != nil {
		t.Fatal(err)
	}

	// INBOX first, then All Mail, then the rest in the server's order,
	// without the [Gmail] parent.
	want := []string{"INBOX", "[Gmail]/All Mail", "Travel", "[Gmail]/Spam", "[Gmail]/Trash"}
	if !slices.Equal(src.selected, want) {
		t.Errorf("synced %q, want %q", src.selected, want)
	}
	if !slices.Equal(done, want) {
		t.Errorf("onDone called for %q, want every mailbox in order", done)
	}
	if total.New != 3 {
		t.Errorf("total new = %d, want the 3 messages", total.New)
	}
	wantRoles := map[string]string{"INBOX": "inbox", "Travel": "", "[Gmail]/All Mail": "all", "[Gmail]/Spam": "junk", "[Gmail]/Trash": "trash"}
	for name, role := range wantRoles {
		if got, ok := db.roles[name]; !ok || got != role {
			t.Errorf("role of %s = %q (stored %t), want %q", name, got, ok, role)
		}
	}
}

// Mailboxes deleted or renamed in another program are forgotten: every name
// the server lists is kept, the [Gmail] parent too, also when only some are
// synced. Failing to forget is no reason to stop the sync.
func TestSyncAllForgetsMailboxesTheServerNoLongerHas(t *testing.T) {
	src := newFakeSource(7, 1)
	src.mailboxes = gmailBoxes
	db := newFakeStore()
	db.gone = []string{"Old label"}

	if _, err := New(src, db, 1, Options{Mailboxes: []string{"[Gmail]/Trash"}}).SyncAll(context.Background(), nil); err != nil {
		t.Fatal(err)
	}
	want := []string{"Travel", "[Gmail]", "[Gmail]/All Mail", "INBOX", "[Gmail]/Spam", "[Gmail]/Trash"}
	if !slices.Equal(db.kept, want) {
		t.Errorf("kept %q, want every mailbox on the server %q", db.kept, want)
	}

	src = newFakeSource(7, 1)
	src.mailboxes = gmailBoxes
	db = newFakeStore()
	db.forgetErr = errors.New("database down")
	if _, err := New(src, db, 1, Options{}).SyncAll(context.Background(), nil); err != nil {
		t.Errorf("SyncAll = %v, want the sync to go on", err)
	}
	if len(src.selected) == 0 {
		t.Error("nothing synced after forgetting failed")
	}
}

func TestSyncAllOnlyChosenMailboxes(t *testing.T) {
	src := newFakeSource(7, 1)
	src.mailboxes = gmailBoxes

	_, err := New(src, newFakeStore(), 1, Options{Mailboxes: []string{"[Gmail]/Trash"}}).SyncAll(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	// INBOX always, then only what was asked for.
	if want := []string{"INBOX", "[Gmail]/Trash"}; !slices.Equal(src.selected, want) {
		t.Errorf("synced %q, want %q", src.selected, want)
	}
}

func TestSyncAllGoesOnAfterAFailure(t *testing.T) {
	src := newFakeSource(7, 1)
	src.mailboxes = gmailBoxes
	boom := errors.New("NO [UNAVAILABLE] temporary failure")
	src.selectErrs = map[string]error{"[Gmail]/All Mail": boom}

	_, err := New(src, newFakeStore(), 1, Options{}).SyncAll(context.Background(), nil)

	if !errors.Is(err, boom) {
		t.Errorf("error = %v, want the failure reported", err)
	}
	if !slices.Contains(src.selected, "[Gmail]/Trash") {
		t.Errorf("synced %q: the mailboxes after the failing one must still be synced", src.selected)
	}
}

func TestSyncAllWithoutInboxInTheList(t *testing.T) {
	src := newFakeSource(7, 1)
	src.mailboxes = []imap.MailboxInfo{{Name: "Archive"}}

	if _, err := New(src, newFakeStore(), 1, Options{}).SyncAll(context.Background(), nil); err != nil {
		t.Fatal(err)
	}
	if want := []string{"INBOX", "Archive"}; !slices.Equal(src.selected, want) {
		t.Errorf("synced %q, want INBOX as well", src.selected)
	}
}

func TestSyncAllListFailure(t *testing.T) {
	src := newFakeSource(7, 1)
	src.listErr = errors.New("connection reset")

	if _, err := New(src, newFakeStore(), 1, Options{}).SyncAll(context.Background(), nil); err == nil {
		t.Error("error = nil, want the list failure")
	}
	if len(src.selected) != 0 {
		t.Errorf("synced %q without a mailbox list", src.selected)
	}
}

func TestSyncAllSideBySide(t *testing.T) {
	first := newFakeSource(7, 1, 2, 3)
	first.mailboxes = gmailBoxes
	// Each mailbox takes a moment, so that the connections overlap.
	var mu sync.Mutex
	running, most := 0, 0
	slow := func(name string) {
		mu.Lock()
		running++
		most = max(most, running)
		mu.Unlock()
		time.Sleep(30 * time.Millisecond)
		mu.Lock()
		running--
		mu.Unlock()
	}
	first.onSelect = slow
	var others []*fakeSource
	closed := 0
	connect := func(context.Context) (MailSource, func(), error) {
		src := &fakeSource{validity: first.validity, msgs: first.msgs, flags: first.flags, onSelect: slow}
		mu.Lock()
		others = append(others, src)
		mu.Unlock()
		return src, func() { mu.Lock(); closed++; mu.Unlock() }, nil
	}
	var done []string

	total, err := New(first, &lockedStore{db: newFakeStore()}, 1, Options{Connect: connect}).SyncAll(context.Background(),
		func(name string, _ Result) { done = append(done, name) })
	if err != nil {
		t.Fatal(err)
	}

	if len(others) != 2 || closed != 2 {
		t.Errorf("opened %d more connections and closed %d, want 2 and 2", len(others), closed)
	}
	if most < 2 {
		t.Errorf("at most %d mailboxes synced at a time, want them side by side", most)
	}
	// INBOX by itself first, on the first connection; every other mailbox
	// once, on whichever connection was free.
	if len(first.selected) == 0 || first.selected[0] != "INBOX" || len(done) == 0 || done[0] != "INBOX" {
		t.Errorf("first connection synced %q, onDone %q; want INBOX first", first.selected, done)
	}
	all := slices.Clone(first.selected)
	for _, o := range others {
		all = append(all, o.selected...)
	}
	slices.Sort(all)
	want := []string{"INBOX", "Travel", "[Gmail]/All Mail", "[Gmail]/Spam", "[Gmail]/Trash"}
	if !slices.Equal(all, want) || len(done) != len(want) {
		t.Errorf("synced %q, onDone for %q; want each of %q once", all, done, want)
	}
	if total.New != 3 {
		t.Errorf("total new = %d, want the 3 messages", total.New)
	}
}

func TestSyncAllWithoutMoreConnections(t *testing.T) {
	// A server that refuses more connections: the first does it all.
	src := newFakeSource(7, 1)
	src.mailboxes = gmailBoxes
	connect := func(context.Context) (MailSource, func(), error) {
		return nil, nil, errors.New("NO [LIMIT] too many simultaneous connections")
	}

	if _, err := New(src, newFakeStore(), 1, Options{Connect: connect}).SyncAll(context.Background(), nil); err != nil {
		t.Fatal(err)
	}
	if want := []string{"INBOX", "[Gmail]/All Mail", "Travel", "[Gmail]/Spam", "[Gmail]/Trash"}; !slices.Equal(src.selected, want) {
		t.Errorf("synced %q, want %q", src.selected, want)
	}
}

// Mailboxes synced before are synced again over the one connection: more
// would cost more logins than they save.
func TestSyncAllAgainOverOneConnection(t *testing.T) {
	src := newFakeSource(7, 1)
	src.mailboxes = gmailBoxes
	db := newFakeStore()
	db.created = true
	db.mb = store.Mailbox{ID: 1, AccountID: 1, UIDValidity: 7, LastUID: 1, LastSyncedAt: time.Now()}
	connected := 0
	connect := func(context.Context) (MailSource, func(), error) {
		connected++
		return &fakeSource{validity: 7}, func() {}, nil
	}

	if _, err := New(src, db, 1, Options{Connect: connect}).SyncAll(context.Background(), nil); err != nil {
		t.Fatal(err)
	}
	if connected != 0 {
		t.Errorf("opened %d more connections, want none", connected)
	}
	if want := []string{"INBOX", "[Gmail]/All Mail", "Travel", "[Gmail]/Spam", "[Gmail]/Trash"}; !slices.Equal(src.selected, want) {
		t.Errorf("synced %q, want %q", src.selected, want)
	}
}

// A mailbox the server says the same of as when its last sync began is not
// synced again; one it says something else of is. Without HIGHESTMODSEQ,
// or when the server cannot say, every sync is a whole one.
func TestSyncAllSkipsWhatDidNotChange(t *testing.T) {
	tests := []struct {
		name     string
		modSeq   uint64
		err      error
		change   func(src *fakeSource) // between the two syncs
		selected int                   // by the second sync
	}{
		{"unchanged", 7, nil, func(*fakeSource) {}, 0},
		{"new mail", 7, nil, func(src *fakeSource) { src.msgs[9] = []byte("Subject: new\r\n\r\nx") }, 1},
		{"one deleted", 7, nil, func(src *fakeSource) { delete(src.msgs, 1) }, 1},
		{"a flag changed", 7, nil, func(src *fakeSource) { src.modSeq = 8 }, 1},
		{"no HIGHESTMODSEQ", 0, nil, func(*fakeSource) {}, 1},
		{"no answer", 7, errors.New("BAD unknown command"), func(*fakeSource) {}, 1},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// One mailbox: fakeStore keeps one mailbox's state for all.
			src := newFakeSource(7, 1, 2)
			src.mailboxes = []imap.MailboxInfo{{Name: "INBOX"}}
			src.modSeq, src.statusErr = tt.modSeq, tt.err
			db := newFakeStore()
			syncer := New(src, db, 1, Options{})
			if _, err := syncer.SyncAll(context.Background(), nil); err != nil {
				t.Fatal(err)
			}
			src.selected = nil
			tt.change(src)

			var done []string
			if _, err := syncer.SyncAll(context.Background(), func(name string, _ Result) { done = append(done, name) }); err != nil {
				t.Fatal(err)
			}
			if len(src.selected) != tt.selected {
				t.Errorf("second sync selected %q, want %d mailboxes", src.selected, tt.selected)
			}
			// Skipped or not, the mailbox is done: INBOX's new mail is
			// announced after it.
			if !slices.Equal(done, []string{"INBOX"}) {
				t.Errorf("onDone for %q, want INBOX", done)
			}
			if src.statuses != 2 {
				t.Errorf("Statuses asked %d times, want once per sync", src.statuses)
			}
		})
	}
}

// lockedStore lets several connections use one fakeStore at once.
type lockedStore struct {
	mu sync.Mutex
	db *fakeStore
}

func (l *lockedStore) ForgetMailboxes(ctx context.Context, accountID int64, keep []string) ([]string, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.db.ForgetMailboxes(ctx, accountID, keep)
}

func (l *lockedStore) SetServerState(ctx context.Context, id int64, st store.ServerState) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.db.SetServerState(ctx, id, st)
}

func (l *lockedStore) UpsertMailbox(ctx context.Context, accountID int64, name string) (store.Mailbox, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.db.UpsertMailbox(ctx, accountID, name)
}

func (l *lockedStore) SaveMessage(ctx context.Context, id int64, uid uint32, raw []byte, flags []string, m *mail.Message, facts store.ServerFacts) (bool, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.db.SaveMessage(ctx, id, uid, raw, flags, m, facts)
}

func (l *lockedStore) FindCopies(ctx context.Context, accountID int64, keys []store.CopyKey) (map[store.CopyKey]int64, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.db.FindCopies(ctx, accountID, keys)
}

func (l *lockedStore) CopyMessage(ctx context.Context, from, id int64, uid uint32, flags []string, fromSearch bool) (bool, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.db.CopyMessage(ctx, from, id, uid, flags, fromSearch)
}

func (l *lockedStore) UpdateMailboxState(ctx context.Context, id int64, validity, lastUID uint32) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.db.UpdateMailboxState(ctx, id, validity, lastUID)
}

func (l *lockedStore) ResetMailbox(ctx context.Context, id int64, validity uint32) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.db.ResetMailbox(ctx, id, validity)
}

func (l *lockedStore) MessageFlags(ctx context.Context, id int64) (map[uint32][]string, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.db.MessageFlags(ctx, id)
}

func (l *lockedStore) SetFlags(ctx context.Context, id int64, uid uint32, flags []string) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.db.SetFlags(ctx, id, uid, flags)
}

func (l *lockedStore) DeleteMessages(ctx context.Context, id int64, uids []uint32) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.db.DeleteMessages(ctx, id, uids)
}

func (l *lockedStore) SetMailboxRole(ctx context.Context, accountID int64, name, role string) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.db.SetMailboxRole(ctx, accountID, name, role)
}

func (l *lockedStore) OldestUID(ctx context.Context, id int64) (uint32, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.db.OldestUID(ctx, id)
}

func (l *lockedStore) SetHistoryComplete(ctx context.Context, id int64) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.db.SetHistoryComplete(ctx, id)
}

func (l *lockedStore) SaveFoundMessage(ctx context.Context, id int64, uid uint32, raw []byte, flags []string, m *mail.Message, facts store.ServerFacts) (bool, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.db.SaveFoundMessage(ctx, id, uid, raw, flags, m, facts)
}

func (l *lockedStore) FoundUIDs(ctx context.Context, id int64) ([]uint32, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.db.FoundUIDs(ctx, id)
}

func (l *lockedStore) StoredUIDs(ctx context.Context, id int64, uids []uint32) (map[uint32]bool, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.db.StoredUIDs(ctx, id, uids)
}

func (l *lockedStore) JoinFound(ctx context.Context, id int64, from uint32) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.db.JoinFound(ctx, id, from)
}
