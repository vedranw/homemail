package syncer

import (
	"fmt"
	"slices"
	"testing"

	"github.com/vedranw/homemail/internal/store"
)

// withMessageIDs gives the fake messages a Message-ID each, and returns the
// key of uid as Describe makes it.
func withMessageIDs(src *fakeSource) func(uid uint32) store.CopyKey {
	for uid := range src.msgs {
		src.msgs[uid] = fmt.Appendf(nil, "Message-ID: <m%d@example.com>\r\n%s", uid, src.msgs[uid])
	}
	return func(uid uint32) store.CopyKey {
		k, _ := store.NewCopyKey(fmt.Sprintf("m%d@example.com", uid),
			store.ServerFacts{Size: int64(len(src.msgs[uid])), Date: fakeDate})
		return k
	}
}

func TestSyncCopiesWhatIsStoredElsewhere(t *testing.T) {
	src := newFakeSource(100, 1, 2, 3)
	key := withMessageIDs(src)
	db := newFakeStore()
	db.elsewhere = map[store.CopyKey]int64{key(2): 77} // in INBOX, say, and this is All Mail
	src.flags[2] = []string{`\Seen`}

	n := mustSync(t, newTestSyncer(src, db, Options{})).New

	if n != 3 {
		t.Errorf("new = %d, want all 3", n)
	}
	if want := [][]uint32{{1, 3}}; !slices.EqualFunc(src.fetchCalls, want, slices.Equal) {
		t.Errorf("downloaded %v, want %v: message 2 is copied, not downloaded", src.fetchCalls, want)
	}
	if db.subjects[2] != "copy of 77" || !slices.Equal(db.flags[2], []string{`\Seen`}) {
		t.Errorf("message 2 = %q with flags %q, want a copy of 77 with its own flags", db.subjects[2], db.flags[2])
	}
}

func TestSyncDownloadsWhenTheStoredOneIsGone(t *testing.T) {
	src := newFakeSource(100, 1, 2)
	key := withMessageIDs(src)
	db := newFakeStore()
	db.elsewhere = map[store.CopyKey]int64{key(2): 77}
	db.elsewhereGone = true // deleted between FindCopies and CopyMessage

	if n := mustSync(t, newTestSyncer(src, db, Options{})).New; n != 2 {
		t.Errorf("new = %d, want 2", n)
	}
	if db.subjects[2] != "mail 2" {
		t.Errorf("message 2 = %q, want it downloaded after all", db.subjects[2])
	}
}

func TestMessagesWithoutMessageIDAreDownloaded(t *testing.T) {
	src := newFakeSource(100, 1, 2) // no Message-ID: nothing to recognise them by
	db := newFakeStore()

	mustSync(t, newTestSyncer(src, db, Options{}))

	if want := [][]uint32{{1, 2}}; !slices.EqualFunc(src.fetchCalls, want, slices.Equal) {
		t.Errorf("downloaded %v, want %v", src.fetchCalls, want)
	}
}
