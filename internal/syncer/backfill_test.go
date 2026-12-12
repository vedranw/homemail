package syncer

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/vedranw/homemail/internal/imap"
)

func TestFirstSyncMarksASmallMailboxComplete(t *testing.T) {
	tests := []struct {
		name     string
		uids     []uint32
		complete bool
	}{
		{"fewer than the limit", []uint32{1, 2}, true},
		{"exactly the limit", []uint32{1, 2, 3}, true},
		{"more than the limit", []uint32{1, 2, 3, 4}, false},
		{"empty", nil, true},
	}
	for _, tt := range tests {
		db := newFakeStore()
		mustSync(t, newTestSyncer(newFakeSource(100, tt.uids...), db, Options{InitialLimit: 3}))
		if db.complete != tt.complete {
			t.Errorf("%s: complete = %t, want %t", tt.name, db.complete, tt.complete)
		}
	}
}

func TestBackfillFetchesOlderMailStepByStep(t *testing.T) {
	src := newFakeSource(100, 1, 2, 3, 4, 5, 6, 7, 8, 9, 10)
	db := newFakeStore()
	s := newTestSyncer(src, db, Options{InitialLimit: 3})
	mustSync(t, s) // stores 8, 9, 10
	statesAfterSync := len(db.states)

	steps := []struct {
		stored   int
		complete bool
		have     []uint32
	}{
		{3, false, []uint32{5, 6, 7, 8, 9, 10}},
		{3, false, []uint32{2, 3, 4, 5, 6, 7, 8, 9, 10}},
		{1, true, []uint32{1, 2, 3, 4, 5, 6, 7, 8, 9, 10}},
	}
	for i, want := range steps {
		stored, complete, err := s.Backfill(context.Background(), "INBOX", 3)
		if err != nil {
			t.Fatalf("step %d: %v", i+1, err)
		}
		if stored != want.stored || complete != want.complete {
			t.Errorf("step %d: stored %d, complete %t; want %d, %t", i+1, stored, complete, want.stored, want.complete)
		}
		wantUIDs(t, "stored uids", db.storedUIDs(), want.have...)
	}
	if !db.complete {
		t.Error("the mailbox was not marked complete")
	}
	// LastUID marks the newest message; fetching older ones must not move it,
	// or the next sync would download 8, 9 and 10 again.
	if db.mb.LastUID != 10 || len(db.states) != statesAfterSync {
		t.Errorf("last_uid = %d, mailbox state written %d times; want 10 and untouched",
			db.mb.LastUID, len(db.states)-statesAfterSync)
	}
}

func TestBackfillOfExactlyTheRestIsComplete(t *testing.T) {
	// 4, 5, 6 are stored and 1, 2, 3 are left: one call, no empty second one.
	src := newFakeSource(100, 1, 2, 3, 4, 5, 6)
	db := newFakeStore()
	s := newTestSyncer(src, db, Options{InitialLimit: 3})
	mustSync(t, s)

	stored, complete, err := s.Backfill(context.Background(), "INBOX", 3)
	if err != nil || stored != 3 || !complete {
		t.Errorf("Backfill = %d, %t, %v; want 3, true, nil", stored, complete, err)
	}
}

func TestBackfillFollowsGapsInUIDs(t *testing.T) {
	// Deleted and moved messages leave holes; UIDs are not counted, messages are.
	src := newFakeSource(100, 3, 17, 40, 41, 90, 200)
	db := newFakeStore()
	s := newTestSyncer(src, db, Options{InitialLimit: 2})
	mustSync(t, s) // 90, 200

	if _, _, err := s.Backfill(context.Background(), "INBOX", 2); err != nil {
		t.Fatal(err)
	}
	wantUIDs(t, "stored uids", db.storedUIDs(), 40, 41, 90, 200)
}

func TestInterruptedBackfillLeavesNoHole(t *testing.T) {
	src := newFakeSource(100, 1, 2, 3, 4, 5, 6, 7, 8, 9, 10)
	db := newFakeStore()
	s := newTestSyncer(src, db, Options{InitialLimit: 3, BatchSize: 2})
	mustSync(t, s) // 8, 9, 10 in two fetches

	// Asks for 4, 5, 6, 7 in two fetches; the second one fails.
	src.failFetchOnCall = 4
	if _, _, err := s.Backfill(context.Background(), "INBOX", 4); err == nil {
		t.Fatal("Backfill with a failing fetch: error = nil")
	}
	wantUIDs(t, "stored after the failure", db.storedUIDs(), 6, 7, 8, 9, 10)

	src.failFetchOnCall = 0
	if _, _, err := s.Backfill(context.Background(), "INBOX", 4); err != nil {
		t.Fatal(err)
	}
	wantUIDs(t, "stored after the retry", db.storedUIDs(), 2, 3, 4, 5, 6, 7, 8, 9, 10)
}

func TestBackfillBeforeTheFirstSync(t *testing.T) {
	s := newTestSyncer(newFakeSource(100, 1, 2), newFakeStore(), Options{})

	_, _, err := s.Backfill(context.Background(), "INBOX", 50)
	if !errors.Is(err, ErrNotSynced) {
		t.Errorf("error = %v, want ErrNotSynced", err)
	}
}

func TestBackfillAfterUIDValidityChange(t *testing.T) {
	src := newFakeSource(100, 1, 2, 3, 4)
	db := newFakeStore()
	s := newTestSyncer(src, db, Options{InitialLimit: 2})
	mustSync(t, s)

	src.validity = 200 // the server renumbered the mailbox
	_, _, err := s.Backfill(context.Background(), "INBOX", 50)
	if !errors.Is(err, imap.ErrUIDValidityChanged) {
		t.Errorf("error = %v, want ErrUIDValidityChanged", err)
	}
	wantUIDs(t, "stored uids", db.storedUIDs(), 3, 4) // nothing old mixed in
}

func TestSyncAsksForFlagsOfTheStoredRangeOnly(t *testing.T) {
	src := newFakeSource(100, 1, 2, 3, 4, 5, 6, 7, 8, 9, 10)
	db := newFakeStore()
	s := newTestSyncer(src, db, Options{InitialLimit: 3})
	// The first sync stores 8, 9 and 10, the backfill 5, 6 and 7.
	mustSync(t, s)
	if _, _, err := s.Backfill(context.Background(), "INBOX", 3); err != nil {
		t.Fatal(err)
	}
	mustSync(t, s)

	if !slices.Equal(src.flagsFrom, []uint32{8, 5}) {
		t.Errorf("flags asked from UIDs %v, want [8 5]", src.flagsFrom)
	}
}

func TestSyncOfAnEmptyMailboxAsksForNoFlags(t *testing.T) {
	src := newFakeSource(100)
	mustSync(t, newTestSyncer(src, newFakeStore(), Options{}))

	if len(src.flagsFrom) != 0 {
		t.Errorf("Flags called %d times for an empty mailbox, want 0", len(src.flagsFrom))
	}
}
