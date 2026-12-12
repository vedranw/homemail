package syncer

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/vedranw/homemail/internal/imap"
)

// foundUIDs is what the store holds as found by a search, not in the run.
func foundUIDs(db *fakeStore) []uint32 {
	uids, _ := db.FoundUIDs(context.Background(), 1)
	return uids
}

func TestSearchServerStoresOlderMatches(t *testing.T) {
	src := newFakeSource(100, 1, 2, 3, 4, 5, 6, 7, 8, 9, 10)
	src.matches = []uint32{2, 5, 9} // 9 is in the run already
	db := newFakeStore()
	s := newTestSyncer(src, db, Options{InitialLimit: 3})
	mustSync(t, s) // the run: 8, 9, 10
	ctx := context.Background()

	stored, more, err := s.SearchServer(ctx, "INBOX", imap.Criteria{Text: []string{"x"}}, 1)
	if err != nil || stored != 1 || !more {
		t.Fatalf("first search: stored %d, more %t, %v; want 1 and more", stored, more, err)
	}
	wantUIDs(t, "found", foundUIDs(db), 5) // the newest first
	stored, more, err = s.SearchServer(ctx, "INBOX", imap.Criteria{Text: []string{"x"}}, 1)
	if err != nil || stored != 1 || more {
		t.Fatalf("second search: stored %d, more %t, %v; want 1, no more", stored, more, err)
	}
	wantUIDs(t, "found", foundUIDs(db), 2, 5)
	wantUIDs(t, "stored", db.storedUIDs(), 2, 5, 8, 9, 10)
	if oldest, _ := db.OldestUID(ctx, 1); oldest != 8 {
		t.Errorf("the run starts at %d, want 8: found messages are not part of it", oldest)
	}

	// Nothing new: no download.
	calls := len(src.fetchCalls)
	if stored, _, _ := s.SearchServer(ctx, "INBOX", imap.Criteria{}, 5); stored != 0 || len(src.fetchCalls) != calls {
		t.Errorf("a third search stored %d and fetched %d times", stored, len(src.fetchCalls)-calls)
	}
}

func TestSearchServerNeedsASyncedMailbox(t *testing.T) {
	s := newTestSyncer(newFakeSource(100, 1, 2), newFakeStore(), Options{})
	if _, _, err := s.SearchServer(context.Background(), "INBOX", imap.Criteria{}, 5); !errors.Is(err, ErrNotSynced) {
		t.Errorf("err = %v, want ErrNotSynced", err)
	}
}

func TestSyncChecksFoundMessages(t *testing.T) {
	src := newFakeSource(100, 1, 2, 3, 4, 5, 6, 7, 8, 9, 10)
	src.matches = []uint32{2, 5}
	db := newFakeStore()
	s := newTestSyncer(src, db, Options{InitialLimit: 3})
	mustSync(t, s)
	ctx := context.Background()
	if _, _, err := s.SearchServer(ctx, "INBOX", imap.Criteria{}, 10); err != nil {
		t.Fatal(err)
	}

	// On the server 5 is deleted and 2 is read.
	delete(src.msgs, 5)
	src.flags[2] = []string{`\Seen`}
	src.flagsFrom, src.flagsOf = nil, nil
	mustSync(t, s)

	wantUIDs(t, "stored", db.storedUIDs(), 2, 8, 9, 10)
	if !slices.Contains(db.flags[2], `\Seen`) {
		t.Errorf("flags of 2 = %v, want \\Seen from the server", db.flags[2])
	}
	// The run is asked from its oldest message on, not from 2: that would
	// be the whole mailbox on Gmail's All Mail.
	if len(src.flagsFrom) != 1 || src.flagsFrom[0] != 8 {
		t.Errorf("Flags asked from %v, want [8]", src.flagsFrom)
	}
	if len(src.flagsOf) != 1 || !slices.Equal(sorted(src.flagsOf[0]), []uint32{2, 5}) {
		t.Errorf("FlagsOf asked for %v, want [[2 5]]", src.flagsOf)
	}
}

func TestBackfillTakesFoundMessagesIntoTheRun(t *testing.T) {
	src := newFakeSource(100, 1, 2, 3, 4, 5, 6, 7, 8, 9, 10)
	src.matches = []uint32{6}
	db := newFakeStore()
	s := newTestSyncer(src, db, Options{InitialLimit: 3})
	mustSync(t, s) // the run: 8, 9, 10
	ctx := context.Background()
	if _, _, err := s.SearchServer(ctx, "INBOX", imap.Criteria{}, 10); err != nil {
		t.Fatal(err)
	}

	// The next 3 older ones are 5, 6, 7; 6 is there already and is not
	// downloaded again, but joins the run and counts.
	stored, _, err := s.Backfill(ctx, "INBOX", 3)
	if err != nil {
		t.Fatal(err)
	}
	if stored != 3 {
		t.Errorf("stored %d, want 3 (two downloaded, one joined)", stored)
	}
	last := src.fetchCalls[len(src.fetchCalls)-1]
	if slices.Contains(last, 6) {
		t.Errorf("fetched %v again, want 6 left out", last)
	}
	wantUIDs(t, "found", foundUIDs(db))
	wantUIDs(t, "stored", db.storedUIDs(), 5, 6, 7, 8, 9, 10)
}

func sorted(uids []uint32) []uint32 {
	out := slices.Clone(uids)
	slices.Sort(out)
	return out
}

// As on a small Gmail All Mail: everything below the run was found by a
// search already. Fetching older mail downloads nothing, and they all join.
func TestBackfillJoinsWhenEverythingOlderWasFound(t *testing.T) {
	src := newFakeSource(100, 1, 2, 3, 4, 5)
	src.matches = []uint32{1, 2, 3}
	db := newFakeStore()
	s := newTestSyncer(src, db, Options{InitialLimit: 2})
	mustSync(t, s) // the run: 4, 5
	ctx := context.Background()
	if _, _, err := s.SearchServer(ctx, "INBOX", imap.Criteria{}, 10); err != nil {
		t.Fatal(err)
	}
	calls := len(src.fetchCalls)

	stored, complete, err := s.Backfill(ctx, "INBOX", 50)
	if err != nil || stored != 3 || !complete {
		t.Fatalf("Backfill = %d, %t, %v; want 3 joined and complete", stored, complete, err)
	}
	if len(src.fetchCalls) != calls {
		t.Errorf("fetched %v, want nothing downloaded", src.fetchCalls[calls:])
	}
	wantUIDs(t, "found", foundUIDs(db))
}
