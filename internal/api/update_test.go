package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/vedranw/homemail/internal/update"
	"github.com/vedranw/homemail/internal/version"
)

// fakeGitHub answers as GitHub does with the newest release, tag.
func fakeGitHub(t *testing.T, tag string) *update.Checker {
	t.Helper()
	gh := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"tag_name": "` + tag + `", "html_url": "https://github.com/vedranw/homemail/releases/tag/` + tag + `", "published_at": "2026-12-20T10:00:00Z"}`))
	}))
	t.Cleanup(gh.Close)
	return update.NewChecker(gh.URL, "v0.5.0")
}

// asVersion makes the server report v for the test.
func asVersion(t *testing.T, v string) {
	old := version.Version
	version.Version = v
	t.Cleanup(func() { version.Version = old })
}

// installedUpdater is a shared folder as install-updater.sh leaves it.
func installedUpdater(t *testing.T, state string) update.Updater {
	t.Helper()
	dir := t.TempDir()
	b, _ := json.Marshal(update.Status{State: state, At: time.Now()})
	if err := os.WriteFile(filepath.Join(dir, "status.json"), b, 0o644); err != nil {
		t.Fatal(err)
	}
	return update.Updater{Dir: dir}
}

func TestGetUpdate(t *testing.T) {
	asVersion(t, "v0.5.0")
	env := testEnv{releases: fakeGitHub(t, "v0.5.1"), updater: installedUpdater(t, update.StateReady)}
	rec := env.do(t, newRequest(http.MethodGet, "/api/update", ""))
	if rec.Code != http.StatusOK {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	got := decodeJSON[updateDTO](t, rec.Body.String())
	if got.Current != "v0.5.0" || !got.Check || got.Latest == nil || got.Latest.Version != "v0.5.1" || !got.Newer || got.CheckedAt == nil {
		t.Errorf("got %+v", got)
	}
	if !got.Updater.Installed || got.Updater.State != "ready" {
		t.Errorf("updater = %+v", got.Updater)
	}

	// The newest already, no updater, and GitHub never asked.
	rec = testEnv{releases: fakeGitHub(t, "v0.5.0")}.do(t, newRequest(http.MethodGet, "/api/update", ""))
	if got := decodeJSON[updateDTO](t, rec.Body.String()); got.Newer || got.Updater.Installed {
		t.Errorf("newest: %+v", got)
	}
	rec = testEnv{}.do(t, newRequest(http.MethodGet, "/api/update", ""))
	if got := decodeJSON[updateDTO](t, rec.Body.String()); got.Check || got.Latest != nil || got.Newer {
		t.Errorf("UPDATE_CHECK=false: %+v", got)
	}
}

func TestStartUpdate(t *testing.T) {
	asVersion(t, "v0.5.0")
	u := installedUpdater(t, update.StateReady)
	env := testEnv{releases: fakeGitHub(t, "v0.5.1"), updater: u}
	rec := env.do(t, newRequest(http.MethodPost, "/api/update", ""))
	if rec.Code != http.StatusAccepted {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	if _, err := os.Stat(filepath.Join(u.Dir, "request")); err != nil {
		t.Errorf("no request left: %v", err)
	}

	for _, tc := range []struct {
		name string
		env  testEnv
		code string
	}{
		{"newest already", testEnv{releases: fakeGitHub(t, "v0.5.0"), updater: installedUpdater(t, update.StateReady)}, "up_to_date"},
		{"no updater", testEnv{releases: fakeGitHub(t, "v0.5.1")}, "updater_not_installed"},
		{"under way", testEnv{releases: fakeGitHub(t, "v0.5.1"), updater: installedUpdater(t, update.StateRunning)}, "update_running"},
	} {
		rec := tc.env.do(t, newRequest(http.MethodPost, "/api/update", ""))
		if rec.Code != http.StatusConflict || errorCode(t, rec.Body.String()) != tc.code {
			t.Errorf("%s: %d %s, want 409 %s", tc.name, rec.Code, rec.Body, tc.code)
		}
	}
}

func TestUpdateIsForAdmins(t *testing.T) {
	db := &fakeStore{}
	asJohn := loginAs(db, john, "john-token")
	env := testEnv{db: db, releases: fakeGitHub(t, "v0.5.1"), updater: installedUpdater(t, update.StateReady)}
	for _, method := range []string{http.MethodGet, http.MethodPost} {
		rec := env.do(t, asJohn(method, "/api/update", ""))
		if rec.Code != http.StatusForbidden || errorCode(t, rec.Body.String()) != "not_admin" {
			t.Errorf("%s as john: %d %s, want 403 not_admin", method, rec.Code, rec.Body)
		}
	}
}
