package api

import (
	"errors"
	"net/http"
	"testing"
	"time"

	"github.com/vedranw/homemail/internal/syncer"
)

func TestStartSync(t *testing.T) {
	r := &fakeRunner{}

	rec := testEnv{sync: r}.do(t, newRequest(http.MethodPost, "/api/sync", ""))

	if rec.Code != http.StatusAccepted {
		t.Fatalf("status = %d, want %d; body %s", rec.Code, http.StatusAccepted, rec.Body)
	}
	if r.starts != 1 {
		t.Errorf("syncs started = %d, want 1", r.starts)
	}
	want := `{"running":true,"started_at":"2026-11-15T10:00:00Z","finished_at":null,"last":null,"error":null}`
	if got := rec.Body.String(); got != want {
		t.Errorf("body =\n%s\nwant\n%s", got, want)
	}
}

func TestStartSyncWhileOneRuns(t *testing.T) {
	r := &fakeRunner{status: syncer.Status{Running: true}}

	rec := testEnv{sync: r}.do(t, newRequest(http.MethodPost, "/api/sync", ""))

	if rec.Code != http.StatusConflict || r.starts != 0 {
		t.Errorf("status = %d, starts = %d, want 409 and no second sync", rec.Code, r.starts)
	}
	if got := decodeJSON[errorResponse](t, rec.Body.String()).Error; got != "a sync is already running" {
		t.Errorf("error = %q", got)
	}
}

func TestStartSyncFromAnotherSite(t *testing.T) {
	r := &fakeRunner{}
	req := newRequest(http.MethodPost, "/api/sync", "")
	req.Header.Set("Sec-Fetch-Site", "cross-site")

	rec := testEnv{sync: r}.do(t, req)

	if rec.Code != http.StatusForbidden || r.starts != 0 {
		t.Errorf("status = %d, starts = %d, want 403 and no sync", rec.Code, r.starts)
	}
}

func TestSyncStatus(t *testing.T) {
	started := time.Date(2026, 11, 15, 10, 0, 0, 0, time.UTC)
	tests := []struct {
		name   string
		status syncer.Status
		want   string
	}{
		{"never synced", syncer.Status{},
			`{"running":false,"started_at":null,"finished_at":null,"last":null,"error":null}`},
		{"finished", syncer.Status{StartedAt: started, FinishedAt: started.Add(3 * time.Second),
			Last: syncer.Result{New: 2, Updated: 1}},
			`{"running":false,"started_at":"2026-11-15T10:00:00Z","finished_at":"2026-11-15T10:00:03Z",` +
				`"last":{"new":2,"updated":1,"removed":0},"error":null}`},
		{"failed, details only in the log", syncer.Status{StartedAt: started, FinishedAt: started.Add(time.Second),
			Last: syncer.Result{New: 1}, Err: errors.New("imap login: invalid credentials for jane@example.com")},
			`{"running":false,"started_at":"2026-11-15T10:00:00Z","finished_at":"2026-11-15T10:00:01Z",` +
				`"last":{"new":1,"updated":0,"removed":0},"error":"the last sync failed; see the server log"}`},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rec := testEnv{sync: &fakeRunner{status: tt.status}}.do(t, newRequest(http.MethodGet, "/api/sync", ""))

			if rec.Code != http.StatusOK {
				t.Fatalf("status = %d", rec.Code)
			}
			if got := rec.Body.String(); got != tt.want {
				t.Errorf("body =\n%s\nwant\n%s", got, tt.want)
			}
		})
	}
}
