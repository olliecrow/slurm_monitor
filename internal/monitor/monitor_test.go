package monitor

import (
	"context"
	"errors"
	"fmt"
	"math/rand"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/olliecrow/slurm_monitor/internal/slurm"
	"github.com/olliecrow/slurm_monitor/internal/transport"
)

func TestBackoffDelayBounds(t *testing.T) {
	l := &Loop{
		BaseBackoff: 1 * time.Second,
		MaxBackoff:  10 * time.Second,
		Rand:        rand.New(rand.NewSource(1)),
	}

	for i := 1; i <= 10; i++ {
		d := l.backoffDelay(i)
		if d < l.BaseBackoff {
			t.Fatalf("delay below base: %v", d)
		}
		if d > l.MaxBackoff {
			t.Fatalf("delay above max: %v", d)
		}
	}
}

type fakeCollector struct {
	mu       sync.Mutex
	results  []slurm.Snapshot
	errors   []error
	position int
}

type scriptedCollector struct {
	mu       sync.Mutex
	position int
	steps    []collectStep
}

type collectStep struct {
	snapshot slurm.Snapshot
	err      error
}

type cancellationCollector struct {
	started chan<- struct{}
}

func (c cancellationCollector) Collect(ctx context.Context) (slurm.Snapshot, error) {
	c.started <- struct{}{}
	<-ctx.Done()
	return slurm.Snapshot{}, ctx.Err()
}

func (s *scriptedCollector) Collect(context.Context) (slurm.Snapshot, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if s.position >= len(s.steps) {
		return slurm.Snapshot{}, errors.New("exhausted")
	}
	step := s.steps[s.position]
	s.position++
	return step.snapshot, step.err
}

func (f *fakeCollector) Collect(context.Context) (slurm.Snapshot, error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	if f.position >= len(f.results)+len(f.errors) {
		return slurm.Snapshot{}, errors.New("exhausted")
	}

	idx := f.position
	f.position++

	// Return all configured results before the configured errors.
	if idx < len(f.results) {
		return f.results[idx], nil
	}
	return slurm.Snapshot{}, f.errors[idx-len(f.results)]
}

func TestLoopEmitsConnectedThenRecovering(t *testing.T) {
	fc := &fakeCollector{
		results: []slurm.Snapshot{
			{CollectedAt: time.Now()},
		},
		errors: []error{
			&transport.RunError{Stderr: "Connection timed out", ExitCode: 255, Err: errors.New("exit status 255")},
			&transport.RunError{Stderr: "Connection timed out", ExitCode: 255, Err: errors.New("exit status 255")},
			&transport.RunError{Stderr: "Connection timed out", ExitCode: 255, Err: errors.New("exit status 255")},
		},
	}

	loop := &Loop{
		Collector:        fc,
		Refresh:          5 * time.Millisecond,
		BaseBackoff:      5 * time.Millisecond,
		MaxBackoff:       10 * time.Millisecond,
		FailureThreshold: 2,
		Rand:             rand.New(rand.NewSource(1)),
	}

	ctx, cancel := context.WithTimeout(context.Background(), 80*time.Millisecond)
	defer cancel()

	updates := make(chan Update, 10)
	go loop.Run(ctx, updates)

	var got []State
	for update := range updates {
		got = append(got, update.State)
		if len(got) >= 4 {
			cancel()
		}
	}

	if len(got) == 0 {
		t.Fatalf("expected updates")
	}
	if got[0] != StateConnected {
		t.Fatalf("expected first state connected, got %s", got[0])
	}
	foundRecovering := slices.Contains(got, StateDisconnectedRecovering)
	if !foundRecovering {
		t.Fatalf("expected disconnected-recovering state in updates: %v", got)
	}
}

func TestLoopRecoversAfterTransientFailures(t *testing.T) {
	now := time.Now()
	sc := &scriptedCollector{
		steps: []collectStep{
			{snapshot: slurm.Snapshot{CollectedAt: now}},
			{err: &transport.RunError{Stderr: "Connection timed out", ExitCode: 255, Err: errors.New("exit status 255")}},
			{err: &transport.RunError{Stderr: "Connection timed out", ExitCode: 255, Err: errors.New("exit status 255")}},
			{snapshot: slurm.Snapshot{CollectedAt: now.Add(2 * time.Second)}},
		},
	}

	loop := &Loop{
		Collector:        sc,
		Refresh:          5 * time.Millisecond,
		BaseBackoff:      5 * time.Millisecond,
		MaxBackoff:       10 * time.Millisecond,
		FailureThreshold: 2,
		Rand:             rand.New(rand.NewSource(1)),
	}

	ctx, cancel := context.WithTimeout(context.Background(), 120*time.Millisecond)
	defer cancel()

	updates := make(chan Update, 16)
	go loop.Run(ctx, updates)

	var states []State
	for update := range updates {
		states = append(states, update.State)
		if len(states) >= 4 {
			cancel()
		}
	}

	if len(states) < 4 {
		t.Fatalf("expected at least 4 states, got %v", states)
	}
	if states[0] != StateConnected {
		t.Fatalf("expected initial connected state, got %s", states[0])
	}
	if states[1] != StateReconnecting {
		t.Fatalf("expected first error to emit reconnecting, got %s", states[1])
	}
	if states[2] != StateDisconnectedRecovering {
		t.Fatalf("expected repeated errors to emit disconnected-recovering, got %s", states[2])
	}
	if states[3] != StateConnected {
		t.Fatalf("expected recovery to return connected, got %s", states[3])
	}
}

func TestLoopStopsRetryingAfterPermanentFailure(t *testing.T) {
	now := time.Now()
	sc := &scriptedCollector{
		steps: []collectStep{
			{snapshot: slurm.Snapshot{CollectedAt: now}},
			{err: errors.New("parse queue: queue row 1: expected 8 fields, got 3")},
			{snapshot: slurm.Snapshot{CollectedAt: now.Add(2 * time.Second)}},
		},
	}

	loop := &Loop{
		Collector:        sc,
		Refresh:          5 * time.Millisecond,
		BaseBackoff:      5 * time.Millisecond,
		MaxBackoff:       10 * time.Millisecond,
		FailureThreshold: 2,
		Rand:             rand.New(rand.NewSource(1)),
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	updates := make(chan Update, 16)
	go loop.Run(ctx, updates)

	var states []State
	for update := range updates {
		states = append(states, update.State)
		if len(states) == 2 {
			cancel()
		}
	}

	if len(states) != 2 {
		t.Fatalf("expected two updates, got %v", states)
	}
	if states[0] != StateConnected {
		t.Fatalf("expected initial connected state, got %s", states[0])
	}
	if states[1] != StateDisconnected {
		t.Fatalf("expected permanent failure to emit disconnected, got %s", states[1])
	}
	if sc.position != 2 {
		t.Fatalf("expected collector to stop after permanent failure, got %d calls", sc.position)
	}
}

func TestLoopDoesNotReportContextCancellationAsFailure(t *testing.T) {
	for range 32 {
		ctx, cancel := context.WithCancel(context.Background())
		started := make(chan struct{}, 1)
		updates := make(chan Update, 1)
		loop := NewLoop(cancellationCollector{started: started}, time.Second)

		go loop.Run(ctx, updates)
		<-started
		cancel()

		for update := range updates {
			t.Fatalf("expected clean cancellation without an update, got %+v", update)
		}
	}
}

func TestDNSRecoveryDependsOnPreviousSuccess(t *testing.T) {
	for _, previousSuccess := range []bool{false, true} {
		t.Run(fmt.Sprint(previousSuccess), func(t *testing.T) {
			steps := []collectStep{}
			if previousSuccess {
				steps = append(steps, collectStep{snapshot: slurm.Snapshot{CollectedAt: time.Now()}})
			}
			steps = append(steps, collectStep{err: &transport.RunError{Stderr: "ssh: Could not resolve hostname host: Name or service not known", ExitCode: 255}}, collectStep{snapshot: slurm.Snapshot{CollectedAt: time.Now()}})
			loop := NewLoop(&scriptedCollector{steps: steps}, time.Millisecond)
			loop.BaseBackoff = time.Millisecond
			loop.MaxBackoff = time.Millisecond
			ctx, cancel := context.WithTimeout(context.Background(), time.Second)
			defer cancel()
			updates := make(chan Update)
			go loop.Run(ctx, updates)
			want := []State{StateDisconnected}
			if previousSuccess {
				want = []State{StateConnected, StateReconnecting, StateConnected}
			}
			for _, state := range want {
				select {
				case update := <-updates:
					if update.State != state {
						t.Fatalf("want %s, got %s", state, update.State)
					}
				case <-ctx.Done():
					t.Fatal("missing update")
				}
			}
			cancel()
			for range updates {
			}
		})
	}
}

func TestLoopIgnoresEarlierDNSNoise(t *testing.T) {
	sc := &scriptedCollector{steps: []collectStep{
		{snapshot: slurm.Snapshot{CollectedAt: time.Now()}},
		{err: &transport.RunError{ExitCode: 255, Stderr: "profile helper: Could not resolve hostname example.invalid\nPermission denied (publickey).\n \n\x1b[0m"}},
	}}
	loop := NewLoop(sc, time.Millisecond)
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	updates := make(chan Update, 8)
	go loop.Run(ctx, updates)
	var states []State
	for update := range updates {
		states = append(states, update.State)
		if len(states) == 2 {
			cancel()
		}
	}
	if !slices.Equal(states, []State{StateConnected, StateDisconnected}) {
		t.Fatalf("permanent last line must stop retries, got %v", states)
	}
}

func TestBackoffDelayClampsNonPositiveInputs(t *testing.T) {
	rng := rand.New(rand.NewSource(42))
	if d := BackoffDelay(1, 0, 0, rng); d < defaultBaseBackoff || d > defaultMaxBackoff {
		t.Fatalf("expected non-positive base/max to clamp into [%v, %v], got %v", defaultBaseBackoff, defaultMaxBackoff, d)
	}
	if d := BackoffDelay(0, -5*time.Second, -1*time.Second, nil); d < defaultBaseBackoff || d > defaultMaxBackoff {
		t.Fatalf("expected negative base/max to clamp into [%v, %v], got %v", defaultBaseBackoff, defaultMaxBackoff, d)
	}
	if d := BackoffDelay(2, 5*time.Millisecond, 2*time.Millisecond, rng); d != 5*time.Millisecond {
		t.Fatalf("expected maxDelay < base to clamp to base (5ms), got %v", d)
	}
}

func TestLoopClampsNonPositiveSettingsWithoutBusySpin(t *testing.T) {
	sc := &scriptedCollector{
		steps: []collectStep{
			{snapshot: slurm.Snapshot{CollectedAt: time.Now()}},
			{err: &transport.RunError{Stderr: "Connection timed out", ExitCode: 255, Err: errors.New("exit status 255")}},
		},
	}
	loop := &Loop{
		Collector:        sc,
		Refresh:          0,
		BaseBackoff:      -1 * time.Second,
		MaxBackoff:       0,
		FailureThreshold: 0,
		Rand:             rand.New(rand.NewSource(1)),
	}

	ctx, cancel := context.WithTimeout(context.Background(), 40*time.Millisecond)
	defer cancel()
	updates := make(chan Update, 16)
	go loop.Run(ctx, updates)

	count := 0
	for range updates {
		count++
	}
	if count != 1 {
		t.Fatalf("expected clamped default refresh to avoid busy-spin (1 update in 40ms), got %d", count)
	}
}

func TestLoopRefreshChWakesRefreshAndBackoffAndPreservesConsecutiveFailures(t *testing.T) {
	now := time.Now()
	retryableErr := &transport.RunError{Stderr: "Connection timed out", ExitCode: 255, Err: errors.New("exit status 255")}
	sc := &scriptedCollector{
		steps: []collectStep{
			{snapshot: slurm.Snapshot{CollectedAt: now}},
			{err: retryableErr},
			{err: retryableErr},
			{snapshot: slurm.Snapshot{CollectedAt: now.Add(time.Second)}},
		},
	}

	refreshCh := make(chan struct{}, 4)
	loop := &Loop{
		Collector:        sc,
		Refresh:          10 * time.Second,
		BaseBackoff:      10 * time.Second,
		MaxBackoff:       30 * time.Second,
		FailureThreshold: 2,
		Rand:             rand.New(rand.NewSource(1)),
		RefreshCh:        refreshCh,
	}

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	updates := make(chan Update, 8)
	go loop.Run(ctx, updates)

	readUpdate := func() Update {
		t.Helper()
		select {
		case u, ok := <-updates:
			if !ok {
				t.Fatal("updates channel closed unexpectedly")
			}
			return u
		case <-ctx.Done():
			t.Fatal("timed out waiting for update")
			return Update{}
		}
	}

	// Step 1: initial connected snapshot.
	u1 := readUpdate()
	if u1.State != StateConnected || u1.ConsecutiveFailures != 0 || u1.PollDuration < 0 {
		t.Fatalf("unexpected u1: %+v", u1)
	}

	// Wake normal 10s refresh wait immediately.
	refreshCh <- struct{}{}
	u2 := readUpdate()
	if u2.State != StateReconnecting || u2.ConsecutiveFailures != 1 {
		t.Fatalf("expected reconnecting with 1 failure, got %+v", u2)
	}

	// Wake 10s backoff wait immediately; ConsecutiveFailures must increment (not reset).
	refreshCh <- struct{}{}
	u3 := readUpdate()
	if u3.State != StateDisconnectedRecovering || u3.ConsecutiveFailures != 2 {
		t.Fatalf("expected disconnected-recovering with 2 consecutive failures, got %+v", u3)
	}

	// Wake backoff wait again; recovery resets ConsecutiveFailures to 0.
	refreshCh <- struct{}{}
	u4 := readUpdate()
	if u4.State != StateConnected || u4.ConsecutiveFailures != 0 {
		t.Fatalf("expected connected recovery resetting failures to 0, got %+v", u4)
	}

	cancel()
	for range updates {
	}
}

func TestLoopDefaultsAndClosedRefreshChannel(t *testing.T) {
	loop := NewLoop(&fakeCollector{}, 0)
	if loop.Refresh != defaultRefresh {
		t.Fatalf("expected default refresh %v, got %v", defaultRefresh, loop.Refresh)
	}
	base, maxDelay := (&Loop{BaseBackoff: 0, MaxBackoff: 0}).normalizedBackoff()
	if base != defaultBaseBackoff || maxDelay != defaultMaxBackoff {
		t.Fatalf("unexpected default backoff bounds: %v, %v", base, maxDelay)
	}
	base, maxDelay = (&Loop{BaseBackoff: 5 * time.Second, MaxBackoff: 1 * time.Second}).normalizedBackoff()
	if base != 5*time.Second || maxDelay != 5*time.Second {
		t.Fatalf("expected maxDelay clamped to base, got %v, %v", base, maxDelay)
	}

	closedRefresh := make(chan struct{})
	close(closedRefresh)
	if !waitOrRefresh(context.Background(), 5*time.Millisecond, closedRefresh) {
		t.Fatal("expected waitOrRefresh with closed refresh channel to wait for timer and return true")
	}

	canceledCtx, cancel := context.WithCancel(context.Background())
	cancel()
	if waitOrRefresh(canceledCtx, time.Second, closedRefresh) {
		t.Fatal("expected canceled waitOrRefresh to return false")
	}
	if sendUpdate(canceledCtx, make(chan Update), Update{}) {
		t.Fatal("expected canceled sendUpdate to return false")
	}
}
