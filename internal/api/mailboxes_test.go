package api

import (
	"errors"
	"net/http"
	"testing"
	"time"

	"github.com/vedranw/homemail/internal/store"
)

func TestListMailboxes(t *testing.T) {
	synced := time.Date(2026, 11, 5, 20, 30, 0, 0, time.UTC)
	db := &fakeStore{mailboxes: []store.MailboxStats{
		{
			Mailbox: store.Mailbox{ID: 1, AccountID: testAccountID, Name: "INBOX", UIDValidity: 99, LastUID: 42, LastSyncedAt: synced, Role: "inbox"},
			Total:   42,
			Unread:  3,
		},
		{
			Mailbox: store.Mailbox{ID: 2, AccountID: testAccountID, Name: "[Gmail]/Trash", Role: "trash", HistoryComplete: true},
		},
	}}

	rec := serve(t, db, http.MethodGet, "/api/mailboxes")

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d; body %s", rec.Code, http.StatusOK, rec.Body)
	}
	// Exact JSON: field names, null for a mailbox never synced, and no
	// internal fields such as uidvalidity or last_uid.
	want := `{"mailboxes":[` +
		`{"id":1,"name":"INBOX","role":"inbox","total":42,"unread":3,"last_synced_at":"2026-11-05T20:30:00Z","history_complete":false,"color":""},` +
		`{"id":2,"name":"[Gmail]/Trash","role":"trash","total":0,"unread":0,"last_synced_at":null,"history_complete":true,"color":""}]}`
	if got := rec.Body.String(); got != want {
		t.Errorf("body =\n%s\nwant\n%s", got, want)
	}
	if db.gotMailboxesFrom != testAccountID {
		t.Errorf("ListMailboxes asked for account %d, want %d", db.gotMailboxesFrom, testAccountID)
	}
}

func TestListMailboxesEmpty(t *testing.T) {
	rec := serve(t, &fakeStore{}, http.MethodGet, "/api/mailboxes")

	// An empty list is [], not null, so clients can loop over it directly.
	if got, want := rec.Body.String(), `{"mailboxes":[]}`; got != want {
		t.Errorf("body = %s, want %s", got, want)
	}
}

func TestListMailboxesDatabaseError(t *testing.T) {
	db := &fakeStore{mailboxesErr: errors.New(`relation "mailboxes" does not exist`)}

	rec := serve(t, db, http.MethodGet, "/api/mailboxes")

	if rec.Code != http.StatusInternalServerError {
		t.Errorf("status = %d, want %d", rec.Code, http.StatusInternalServerError)
	}
	if got, want := rec.Body.String(), `{"error":"internal error","code":"internal_error"}`; got != want {
		t.Errorf("body = %s, want %s", got, want)
	}
}
