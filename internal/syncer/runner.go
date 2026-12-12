package syncer

import (
	"context"
	"sync"
	"time"
)

// RunFunc does one whole sync: connect, sync, disconnect.
type RunFunc func(ctx context.Context) (Result, error)

// Status says whether a sync is running and how the last one went.
type Status struct {
	Running    bool
	StartedAt  time.Time // of the running sync, or else of the last one; zero if none yet
	FinishedAt time.Time // of the last finished sync; zero if none has finished
	Last       Result    // of the last finished sync; may be partial if it failed
	Err        error     // why the last finished sync failed, or nil
}

// Runner runs syncs in the background, at most one at a time, and remembers
// how the last one went. It is safe for concurrent use: HTTP requests call
// it from many goroutines at once.
type Runner struct {
	base    context.Context // cancelled when the program stops
	run     RunFunc
	timeout time.Duration

	mu     sync.Mutex // guards status and again
	status Status
	again  bool           // asked for while running: run once more after this sync
	wg     sync.WaitGroup // counts running syncs, for Wait
}

// NewRunner returns a Runner that calls run for each sync. Every sync gets
// at most timeout, and stops early when ctx is cancelled.
func NewRunner(ctx context.Context, run RunFunc, timeout time.Duration) *Runner {
	return &Runner{base: ctx, run: run, timeout: timeout}
}

// Start begins a sync in the background and returns true. If one is already
// running it returns false, and makes sure one more runs right after it:
// whatever made the caller ask (new mail, say) may have come after the
// running sync looked. However many ask meanwhile, that is one more sync.
// After the Runner's context has ended it does nothing and returns false.
func (r *Runner) Start() bool {
	r.mu.Lock()
	defer r.mu.Unlock()

	if r.base.Err() != nil {
		return false // stopping: no new syncs
	}

	// Checking and setting Running under the same lock is what makes "at
	// most one" hold: two requests at the same moment cannot both see false.
	if r.status.Running {
		r.again = true
		return false
	}
	r.status.Running = true
	r.status.StartedAt = time.Now()
	r.wg.Go(r.loop)
	return true
}

// loop runs syncs, one after the other, until nobody asked for another one
// while the last ran.
func (r *Runner) loop() {
	for {
		res, err := r.runOnce()

		r.mu.Lock()
		r.status.FinishedAt = time.Now()
		r.status.Last = res
		r.status.Err = err
		if !r.again || r.base.Err() != nil {
			r.status.Running = false
			r.again = false
			r.mu.Unlock()
			return
		}
		r.again = false
		r.status.StartedAt = time.Now()
		r.mu.Unlock()
	}
}

func (r *Runner) runOnce() (Result, error) {
	// The request that started the sync is answered right away, and its
	// context ends with it, so the sync runs on the Runner's own.
	ctx, cancel := context.WithTimeout(r.base, r.timeout)
	defer cancel()
	return r.run(ctx)
}

// Every starts a sync now and then every interval, in the background, until
// the Runner's context ends. A sync that is still running when the next one
// is due is not doubled: one more runs after it, as with any Start that comes
// while one runs. Wait also waits for this loop to end.
func (r *Runner) Every(interval time.Duration) {
	r.wg.Go(func() {
		r.Start()
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			select {
			case <-r.base.Done():
				return
			case <-ticker.C:
				r.Start()
			}
		}
	})
}

// Status returns a copy of the current status.
func (r *Runner) Status() Status {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.status
}

// Wait blocks until no sync is running. Cancel the Runner's context first
// to make a running sync stop early.
func (r *Runner) Wait() {
	r.wg.Wait()
}
