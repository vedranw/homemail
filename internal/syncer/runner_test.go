package syncer

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"
)

// blockingRun returns a RunFunc that waits until release is closed (or its
// context ends), then returns res and err. calls counts how often it ran.
func blockingRun(release <-chan struct{}, res Result, err error, calls *atomic.Int32) RunFunc {
	return func(ctx context.Context) (Result, error) {
		calls.Add(1)
		select {
		case <-release:
			return res, err
		case <-ctx.Done():
			return Result{}, ctx.Err()
		}
	}
}

func TestRunnerRunsInTheBackground(t *testing.T) {
	release := make(chan struct{})
	var calls atomic.Int32
	r := NewRunner(context.Background(), blockingRun(release, Result{New: 3, Updated: 1}, nil, &calls), time.Minute)

	if !r.Start() {
		t.Fatal("Start() = false, want true")
	}
	// Start returned while the sync is still busy: it runs in the background.
	if st := r.Status(); !st.Running || st.StartedAt.IsZero() {
		t.Errorf("status while running = %+v, want Running and a start time", st)
	}

	close(release)
	r.Wait()

	st := r.Status()
	if st.Running || st.FinishedAt.IsZero() || st.Last != (Result{New: 3, Updated: 1}) || st.Err != nil {
		t.Errorf("status after = %+v, want finished with 3 new, 1 updated", st)
	}
	if calls.Load() != 1 {
		t.Errorf("run was called %d times, want 1", calls.Load())
	}
}

func TestRunnerRunsOneAtATime(t *testing.T) {
	release := make(chan struct{})
	var calls atomic.Int32
	r := NewRunner(context.Background(), blockingRun(release, Result{}, nil, &calls), time.Minute)

	// Many requests at the same moment: exactly one may start a sync.
	var started atomic.Int32
	var wg sync.WaitGroup
	for range 20 {
		wg.Go(func() {
			if r.Start() {
				started.Add(1)
			}
		})
	}
	wg.Wait()
	close(release)
	r.Wait()

	// One started; the 19 that came while it ran asked for one more, not 19.
	if started.Load() != 1 || calls.Load() != 2 {
		t.Errorf("%d starts succeeded and run was called %d times, want 1 and 2", started.Load(), calls.Load())
	}

	// Once it has finished, the next one may start.
	if !r.Start() {
		t.Error("Start() after the first sync finished = false, want true")
	}
	r.Wait()
}

func TestRunnerRemembersAFailure(t *testing.T) {
	release := make(chan struct{})
	close(release) // finish right away
	boom := errors.New("imap: connection reset")
	var calls atomic.Int32
	r := NewRunner(context.Background(), blockingRun(release, Result{New: 2}, boom, &calls), time.Minute)

	r.Start()
	r.Wait()

	st := r.Status()
	if !errors.Is(st.Err, boom) || st.Last.New != 2 {
		t.Errorf("status = %+v, want the error and the 2 messages saved before it", st)
	}
}

func TestRunnerStopsWhenTheProgramStops(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	never := make(chan struct{}) // the sync would run forever
	var calls atomic.Int32
	r := NewRunner(ctx, blockingRun(never, Result{}, nil, &calls), time.Minute)

	r.Start()
	cancel() // Ctrl+C
	r.Wait() // returns only because the sync saw its context end

	if st := r.Status(); !errors.Is(st.Err, context.Canceled) {
		t.Errorf("status = %+v, want it cancelled", st)
	}
}

func TestRunnerTimeout(t *testing.T) {
	never := make(chan struct{})
	var calls atomic.Int32
	r := NewRunner(context.Background(), blockingRun(never, Result{}, nil, &calls), 10*time.Millisecond)

	r.Start()
	r.Wait()

	if st := r.Status(); !errors.Is(st.Err, context.DeadlineExceeded) {
		t.Errorf("status = %+v, want a timeout", st)
	}
}

func TestRunnerEvery(t *testing.T) {
	// synctest runs the test in a bubble with a fake clock: time only moves
	// when every goroutine in it waits, and then jumps to the next timer. Ten
	// minutes pass in microseconds, and always the same way.
	synctest.Test(t, func(t *testing.T) {
		var calls atomic.Int32
		run := func(context.Context) (Result, error) {
			calls.Add(1)
			return Result{}, nil
		}
		ctx, cancel := context.WithCancel(context.Background())
		r := NewRunner(ctx, run, time.Minute)

		r.Every(5 * time.Minute)
		synctest.Wait() // until everything in the bubble waits
		if got := calls.Load(); got != 1 {
			t.Errorf("syncs right after Every = %d, want 1 (one at once)", got)
		}

		time.Sleep(5*time.Minute + time.Second)
		synctest.Wait()
		if got := calls.Load(); got != 2 {
			t.Errorf("syncs after 5 minutes = %d, want 2", got)
		}

		time.Sleep(10 * time.Minute)
		synctest.Wait()
		if got := calls.Load(); got != 4 {
			t.Errorf("syncs after 15 minutes = %d, want 4", got)
		}

		cancel() // the server stops
		r.Wait() // returns only when the timer loop has ended too
		if r.Start() {
			t.Error("Start after the context ended = true, want false")
		}
	})
}

func TestRunnerEveryDoesNotDoubleASlowSync(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var calls atomic.Int32
		run := func(ctx context.Context) (Result, error) {
			calls.Add(1)
			time.Sleep(12 * time.Minute) // longer than two intervals
			return Result{}, nil
		}
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		r := NewRunner(ctx, run, time.Hour)

		r.Every(5 * time.Minute)
		time.Sleep(11 * time.Minute) // two ticks while the first sync runs
		synctest.Wait()

		if got := calls.Load(); got != 1 {
			t.Errorf("syncs started = %d, want 1: the ticks during it must not start another", got)
		}
		cancel()
		r.Wait()
	})
}

func TestRunnerRunsOnceMoreWhenAskedWhileRunning(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var calls atomic.Int32
		run := func(context.Context) (Result, error) {
			calls.Add(1)
			time.Sleep(time.Minute) // a sync that takes a while
			return Result{}, nil
		}
		r := NewRunner(context.Background(), run, time.Hour)

		r.Start()
		time.Sleep(10 * time.Second)
		if r.Start() { // new mail reported while the first sync runs
			t.Error("Start while running = true, want false")
		}
		r.Wait()

		if got := calls.Load(); got != 2 {
			t.Errorf("syncs = %d, want 2: the one asked for meanwhile must still run", got)
		}
		if r.Status().Running {
			t.Error("still running after Wait")
		}
	})
}
