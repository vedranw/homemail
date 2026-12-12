package api

import (
	"math"
	"sync"
	"time"
)

// Guessing a password means trying many. Every check takes a tenth of a
// second on purpose (argon2id), and on top of that failed logins are
// counted: from one address, and for one username from anywhere, so that
// many addresses together cannot guess either. Past the limit the login
// answers 429 until the window is over, whether the password is right or
// not; trying on only makes the wait no shorter.
const (
	loginWindow     = 15 * time.Minute
	maxFailsPerIP   = 5  // failed logins from one address in a window
	maxFailsPerUser = 20 // failed logins for one username in a window, from anywhere
	// maxPasswordChecks is how many passwords are checked at once. Each
	// check takes much CPU and 64 MiB of memory by design; more requests
	// wait their turn instead of overloading a small server.
	maxPasswordChecks = 4
	// sweepAbove: past this many counters, those whose window is over are
	// thrown away, so made-up usernames cannot fill the memory.
	sweepAbove = 1000
)

// loginLimit counts failed logins. It is safe for concurrent use; it lives
// in memory, so a restart forgets it, which costs an attacker a restart.
type loginLimit struct {
	mu     sync.Mutex
	fails  map[string]*failures // by key: "ip:..." or "user:..."
	now    func() time.Time     // the clock; tests replace it
	checks chan struct{}        // a slot per password check running
}

// failures are the failed logins of one key since the first of them.
type failures struct {
	count int
	since time.Time
}

func newLoginLimit() *loginLimit {
	return &loginLimit{
		fails:  map[string]*failures{},
		now:    time.Now,
		checks: make(chan struct{}, maxPasswordChecks),
	}
}

// wait returns how long the login has to wait: until the window of the key
// that is over its limit ends; 0 if it may go ahead.
func (l *loginLimit) wait(ip, user string) time.Duration {
	return l.waitKeys(ip, "user:"+user)
}

// setupKey counts wrong setup codes, from all addresses together, as if it
// were a username. Username keys all start with "user:", so no login can
// count against it.
const setupKey = "setup"

// waitSetup is wait for a try of the setup code.
func (l *loginLimit) waitSetup(ip string) time.Duration {
	return l.waitKeys(ip, setupKey)
}

func (l *loginLimit) waitKeys(ip, other string) time.Duration {
	l.mu.Lock()
	defer l.mu.Unlock()
	return max(l.waitFor("ip:"+ip, maxFailsPerIP), l.waitFor(other, maxFailsPerUser))
}

func (l *loginLimit) waitFor(key string, limit int) time.Duration {
	f := l.fails[key]
	if f == nil {
		return 0
	}
	left := f.since.Add(loginWindow).Sub(l.now())
	if left <= 0 {
		delete(l.fails, key) // the window is over
		return 0
	}
	if f.count < limit {
		return 0
	}
	return left
}

// failed counts a failed login.
func (l *loginLimit) failed(ip, user string) {
	l.failedKeys(ip, "user:"+user)
}

// failedSetup counts a wrong setup code.
func (l *loginLimit) failedSetup(ip string) {
	l.failedKeys(ip, setupKey)
}

func (l *loginLimit) failedKeys(ip, other string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := l.now()
	if len(l.fails) > sweepAbove {
		for key, f := range l.fails {
			if now.Sub(f.since) >= loginWindow {
				delete(l.fails, key)
			}
		}
	}
	for _, key := range []string{"ip:" + ip, other} {
		f := l.fails[key]
		if f == nil || now.Sub(f.since) >= loginWindow {
			f = &failures{since: now}
			l.fails[key] = f
		}
		f.count++
	}
}

// succeeded forgets the failed logins of the address and the username: the
// person who knows the password was mistyping.
func (l *loginLimit) succeeded(ip, user string) {
	l.succeededKeys(ip, "user:"+user)
}

// succeededSetup forgets the wrong setup codes of the address.
func (l *loginLimit) succeededSetup(ip string) {
	l.succeededKeys(ip, setupKey)
}

func (l *loginLimit) succeededKeys(ip, other string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	delete(l.fails, "ip:"+ip)
	delete(l.fails, other)
}

// minutes rounds a wait up to whole minutes, for saying it.
func minutes(d time.Duration) int {
	return int(math.Ceil(d.Minutes()))
}
