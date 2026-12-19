package update

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestNewer(t *testing.T) {
	for _, tc := range []struct {
		latest, current string
		want            bool
	}{
		{"v0.5.1", "v0.5.0", true},
		{"v0.6.0", "v0.5.9", true},
		{"v1.0.0", "v0.12.3", true},
		{"v0.10.0", "v0.9.0", true}, // by number, not as text
		{"v0.5.0", "v0.5.0", false},
		{"v0.4.2", "v0.5.0", false},
		{"v0.5.0", "v0.5.0+3 (9ab14ae)", false}, // a later commit of the same release
		{"v0.5.1", "v0.5.0+3 (9ab14ae, modified)", true},
		{"v0.5.0", "dev", false},
		{"", "v0.5.0", false},
	} {
		if got := Newer(tc.latest, tc.current); got != tc.want {
			t.Errorf("Newer(%q, %q) = %v, want %v", tc.latest, tc.current, got, tc.want)
		}
	}
}

func TestLatest(t *testing.T) {
	asked := 0
	answer := `{"tag_name": "v0.5.1", "html_url": "https://github.com/vedranw/homemail/releases/tag/v0.5.1", "published_at": "2026-12-20T10:00:00Z"}`
	gh := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asked++
		if got := r.Header.Get("User-Agent"); got != "HomeMail/v0.5.0" {
			t.Errorf("User-Agent = %q", got)
		}
		_, _ = w.Write([]byte(answer))
	}))
	defer gh.Close()

	c := NewChecker(gh.URL, "v0.5.0")
	r, checked, err := c.Latest(context.Background(), false)
	if err != nil {
		t.Fatal(err)
	}
	if r.Version != "v0.5.1" || r.URL == "" || r.Published.IsZero() || checked.IsZero() {
		t.Errorf("Latest = %+v, %v", r, checked)
	}
	// Kept: no second question, unless asked for one.
	if _, _, err := c.Latest(context.Background(), false); err != nil || asked != 1 {
		t.Errorf("asked %d times, err %v; want once", asked, err)
	}
	if _, _, err := c.Latest(context.Background(), true); err != nil || asked != 2 {
		t.Errorf("fresh: asked %d times, err %v; want twice", asked, err)
	}

	// A wrong answer keeps what was known.
	answer = `{"tag_name": "nightly"}`
	r, _, err = c.Latest(context.Background(), true)
	if err == nil || r.Version != "v0.5.1" {
		t.Errorf("after a wrong answer: %+v, %v; want an error and v0.5.1", r, err)
	}
}

func TestLatestFails(t *testing.T) {
	gh := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "rate limited", http.StatusForbidden)
	}))
	defer gh.Close()
	if _, checked, err := NewChecker(gh.URL, "v0.5.0").Latest(context.Background(), false); err == nil || !checked.IsZero() {
		t.Errorf("got %v, %v; want an error, never checked", checked, err)
	}
}

func writeStatus(t *testing.T, dir string, s Status) {
	t.Helper()
	b, _ := json.Marshal(s)
	if err := os.WriteFile(filepath.Join(dir, statusFile), b, 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestUpdater(t *testing.T) {
	if _, err := (Updater{}).Status(); !errors.Is(err, ErrNotInstalled) {
		t.Errorf("no folder: %v, want ErrNotInstalled", err)
	}
	dir := t.TempDir()
	u := Updater{Dir: dir}
	// A folder without a status: install-updater.sh was not run.
	if err := u.Request("ana"); !errors.Is(err, ErrNotInstalled) {
		t.Errorf("not installed: %v, want ErrNotInstalled", err)
	}

	writeStatus(t, dir, Status{State: StateReady, At: time.Now()})
	if err := u.Request("ana"); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(filepath.Join(dir, requestFile))
	if err != nil {
		t.Fatal(err)
	}
	var req struct{ By string }
	if err := json.Unmarshal(b, &req); err != nil || req.By != "ana" {
		t.Errorf("request = %s, %v", b, err)
	}
	if _, err := os.Stat(filepath.Join(dir, requestFile+".tmp")); !os.IsNotExist(err) {
		t.Errorf("the file written aside is left: %v", err)
	}

	writeStatus(t, dir, Status{State: StateRunning, Step: "backup", At: time.Now()})
	if err := u.Request("ana"); !errors.Is(err, ErrRunning) {
		t.Errorf("while running: %v, want ErrRunning", err)
	}
	// One that died halfway does not block the next.
	writeStatus(t, dir, Status{State: StateRunning, Step: "pull", At: time.Now().Add(-time.Hour)})
	if err := u.Request("ana"); err != nil {
		t.Errorf("stale: %v", err)
	}
	s, err := u.Status()
	if err != nil || s.Step != "pull" || s.Running() {
		t.Errorf("Status = %+v, %v", s, err)
	}
}
