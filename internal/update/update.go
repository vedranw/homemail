// Package update tells whether a newer release of HomeMail is out, and
// asks the machine HomeMail runs on to install it.
//
// The check asks GitHub for the newest release, at most once a day and
// only when an admin looks. Installing is not done here: the program runs in
// a container, and the right to replace it would be the right to everything
// on the machine. Instead it leaves a request in a folder it shares with the
// machine, where update.sh, started by a systemd unit (scripts/), backs up
// the database, pulls the new image and restarts HomeMail. The script writes
// how far it got into the same folder, and HomeMail reads it back. The worst
// a request can do is install the newest release.
package update

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"sync"
	"time"
)

// ReleasesURL is where GitHub answers with the newest release.
const ReleasesURL = "https://api.github.com/repos/vedranw/homemail/releases/latest"

// checkEvery is how long an answer from GitHub is kept: releases are rare,
// and a day late does not matter. Check now in the dialog asks at once.
const checkEvery = 24 * time.Hour

// Release is a release on GitHub.
type Release struct {
	Version   string    // its tag, such as v0.5.0
	URL       string    // its page, with what changed
	Published time.Time // when it came out
}

// Checker asks GitHub for the newest release and keeps the answer.
type Checker struct {
	url     string
	agent   string
	client  *http.Client
	mu      sync.Mutex
	latest  Release
	checked time.Time // when GitHub last answered; zero before
}

// NewChecker returns a Checker asking url (ReleasesURL but in tests) as
// version, which goes in the User-Agent GitHub asks for.
func NewChecker(url, version string) *Checker {
	return &Checker{url: url, agent: "HomeMail/" + version, client: &http.Client{Timeout: 10 * time.Second}}
}

// Latest returns the newest release and when GitHub said so. It asks again
// once the answer is older than checkEvery, or now with fresh.
func (c *Checker) Latest(ctx context.Context, fresh bool) (Release, time.Time, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !fresh && !c.checked.IsZero() && time.Since(c.checked) < checkEvery {
		return c.latest, c.checked, nil
	}
	r, err := c.ask(ctx)
	if err != nil {
		return c.latest, c.checked, err // what was known before, if anything
	}
	c.latest, c.checked = r, time.Now()
	return c.latest, c.checked, nil
}

func (c *Checker) ask(ctx context.Context) (Release, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.url, nil)
	if err != nil {
		return Release{}, err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("User-Agent", c.agent)
	res, err := c.client.Do(req)
	if err != nil {
		return Release{}, fmt.Errorf("ask GitHub for the newest release: %w", err)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return Release{}, fmt.Errorf("ask GitHub for the newest release: %s", res.Status)
	}
	var body struct {
		TagName     string    `json:"tag_name"`
		HTMLURL     string    `json:"html_url"`
		PublishedAt time.Time `json:"published_at"`
	}
	if err := json.NewDecoder(io.LimitReader(res.Body, 1<<20)).Decode(&body); err != nil {
		return Release{}, fmt.Errorf("read the newest release: %w", err)
	}
	if parse(body.TagName) == nil {
		return Release{}, fmt.Errorf("the newest release has no version number: %q", body.TagName)
	}
	return Release{Version: body.TagName, URL: body.HTMLURL, Published: body.PublishedAt}, nil
}

// release is a version number at the start of a version: v0.5.0, also in
// "v0.5.0+3 (9ab14ae)", which a build from a later commit reports.
var release = regexp.MustCompile(`^v(\d+)\.(\d+)\.(\d+)`)

func parse(v string) []int {
	m := release.FindStringSubmatch(v)
	if m == nil {
		return nil
	}
	n := make([]int, 3)
	for i := range n {
		n[i], _ = strconv.Atoi(m[i+1])
	}
	return n
}

// Newer reports whether release latest is newer than version current. A
// version without a number, such as "dev", is never older: who builds
// their own knows what they run.
func Newer(latest, current string) bool {
	l, c := parse(latest), parse(current)
	if l == nil || c == nil {
		return false
	}
	for i := range l {
		if l[i] != c[i] {
			return l[i] > c[i]
		}
	}
	return false
}

// The files in the shared folder.
const (
	requestFile = "request"     // left by HomeMail; update.sh starts when it appears
	statusFile  = "status.json" // written by update.sh, and first by install-updater.sh
)

// States in the status file.
const (
	StateReady   = "ready"   // installed, nothing asked yet
	StateRunning = "running" // an update is under way
	StateDone    = "done"    // the last update worked
	StateFailed  = "failed"  // the last update did not
	StateCurrent = "current" // there was nothing newer
)

// staleAfter is when an update still "running" is taken for one that died
// halfway (the machine went off): another may be asked for then.
const staleAfter = 15 * time.Minute

// Status is what update.sh last wrote.
type Status struct {
	State   string    `json:"state"`
	Step    string    `json:"step,omitempty"`    // what it is doing: backup, pull, restart
	Version string    `json:"version,omitempty"` // what it installed, once done
	Error   string    `json:"error,omitempty"`   // why it failed
	At      time.Time `json:"at"`
}

// Running reports whether an update is under way, and not stuck.
func (s Status) Running() bool {
	return s.State == StateRunning && time.Since(s.At) < staleAfter
}

// ErrNotInstalled means there is no updater on the machine: no shared
// folder, or install-updater.sh was not run.
var ErrNotInstalled = errors.New("the updater is not installed")

// ErrRunning means an update is under way already.
var ErrRunning = errors.New("an update is under way already")

// Updater is the shared folder; Dir "" means there is none.
type Updater struct {
	Dir string
}

// Status returns what update.sh last wrote, or ErrNotInstalled.
func (u Updater) Status() (Status, error) {
	if u.Dir == "" {
		return Status{}, ErrNotInstalled
	}
	b, err := os.ReadFile(filepath.Join(u.Dir, statusFile))
	if errors.Is(err, os.ErrNotExist) {
		return Status{}, ErrNotInstalled
	}
	if err != nil {
		return Status{}, err
	}
	var s Status
	if err := json.Unmarshal(b, &s); err != nil {
		return Status{}, fmt.Errorf("read %s: %w", statusFile, err)
	}
	return s, nil
}

// Request asks the machine to install the newest release, for the user by.
// The file appears at once, whole (written aside, then renamed), since its
// appearing is what starts update.sh.
func (u Updater) Request(by string) error {
	s, err := u.Status()
	if err != nil {
		return err
	}
	if s.Running() {
		return ErrRunning
	}
	body, err := json.Marshal(struct {
		By string    `json:"by"`
		At time.Time `json:"at"`
	}{by, time.Now().UTC()})
	if err != nil {
		return err
	}
	tmp := filepath.Join(u.Dir, requestFile+".tmp")
	if err := os.WriteFile(tmp, body, 0o644); err != nil {
		return fmt.Errorf("ask for the update: %w", err)
	}
	if err := os.Rename(tmp, filepath.Join(u.Dir, requestFile)); err != nil {
		_ = os.Remove(tmp)
		return fmt.Errorf("ask for the update: %w", err)
	}
	return nil
}
