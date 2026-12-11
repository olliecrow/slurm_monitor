package monitor

import (
	"context"
	"math/rand"
	"time"

	"github.com/olliecrow/slurm_monitor/internal/slurm"
	"github.com/olliecrow/slurm_monitor/internal/transport"
)

type State string

const (
	StateDisconnected           State = "disconnected"
	StateConnected              State = "connected"
	StateReconnecting           State = "reconnecting"
	StateDisconnectedRecovering State = "disconnected-recovering"

	defaultRefresh          = 1 * time.Second
	defaultBaseBackoff      = 1 * time.Second
	defaultMaxBackoff       = 30 * time.Second
	defaultFailureThreshold = 3
)

type Update struct {
	Snapshot            *slurm.Snapshot
	State               State
	LastError           string
	LastSuccess         time.Time
	NextRetry           time.Time
	ConsecutiveFailures int
	PollDuration        time.Duration
}

type Collector interface {
	Collect(ctx context.Context) (slurm.Snapshot, error)
}

type Loop struct {
	Collector        Collector
	Refresh          time.Duration
	BaseBackoff      time.Duration
	MaxBackoff       time.Duration
	FailureThreshold int
	Rand             *rand.Rand
	RefreshCh        <-chan struct{}
}

func NewLoop(collector Collector, refresh time.Duration) *Loop {
	if refresh <= 0 {
		refresh = defaultRefresh
	}
	return &Loop{
		Collector:        collector,
		Refresh:          refresh,
		BaseBackoff:      defaultBaseBackoff,
		MaxBackoff:       defaultMaxBackoff,
		FailureThreshold: defaultFailureThreshold,
	}
}

// BackoffDelay computes bounded exponential backoff with 0.8x-1.2x jitter
// clamped to [base, maxDelay]. Non-positive base or maxDelay values are clamped
// to safe positive defaults so callers never busy-spin.
func BackoffDelay(attempt int, base, maxDelay time.Duration, rng *rand.Rand) time.Duration {
	if attempt <= 0 {
		attempt = 1
	}
	if base <= 0 {
		base = defaultBaseBackoff
	}
	if maxDelay <= 0 {
		maxDelay = defaultMaxBackoff
	}
	if maxDelay < base {
		maxDelay = base
	}

	delay := base
	for i := 1; i < attempt; i++ {
		if delay >= maxDelay || delay > maxDelay/2 {
			delay = maxDelay
			break
		}
		delay *= 2
	}

	var r float64
	if rng != nil {
		r = rng.Float64()
	} else {
		r = rand.Float64()
	}
	jitterFactor := 0.8 + (r * 0.4)
	jittered := time.Duration(float64(delay) * jitterFactor)
	if jittered < base {
		jittered = base
	}
	if jittered > maxDelay {
		jittered = maxDelay
	}
	return jittered
}

func (l *Loop) Run(ctx context.Context, updates chan<- Update) {
	defer close(updates)

	refresh := l.Refresh
	if refresh <= 0 {
		refresh = defaultRefresh
	}
	failureThreshold := l.FailureThreshold
	if failureThreshold <= 0 {
		failureThreshold = defaultFailureThreshold
	}
	baseBackoff, maxBackoff := l.normalizedBackoff()
	rng := l.Rand
	if rng == nil {
		rng = rand.New(rand.NewSource(time.Now().UnixNano()))
	}

	failures := 0
	var lastSuccess time.Time

	for {
		pollStart := time.Now()
		snapshot, err := l.Collector.Collect(ctx)
		pollDuration := time.Since(pollStart)
		if err == nil {
			failures = 0
			lastSuccess = snapshot.CollectedAt
			if !sendUpdate(ctx, updates, Update{
				Snapshot:            &snapshot,
				State:               StateConnected,
				LastSuccess:         lastSuccess,
				ConsecutiveFailures: 0,
				PollDuration:        pollDuration,
			}) {
				return
			}
			if !waitOrRefresh(ctx, refresh, l.RefreshCh) {
				return
			}
			continue
		}
		if ctx.Err() != nil {
			return
		}

		failures++
		if !transport.IsRetryable(err) && (lastSuccess.IsZero() || !transport.IsNameResolutionFailure(err)) {
			sendUpdate(ctx, updates, Update{
				State:               StateDisconnected,
				LastError:           err.Error(),
				LastSuccess:         lastSuccess,
				ConsecutiveFailures: failures,
				PollDuration:        pollDuration,
			})
			<-ctx.Done()
			return
		}

		state := StateReconnecting
		if failures >= failureThreshold {
			state = StateDisconnectedRecovering
		}
		delay := BackoffDelay(failures, baseBackoff, maxBackoff, rng)

		if !sendUpdate(ctx, updates, Update{
			State:               state,
			LastError:           err.Error(),
			LastSuccess:         lastSuccess,
			NextRetry:           time.Now().Add(delay),
			ConsecutiveFailures: failures,
			PollDuration:        pollDuration,
		}) {
			return
		}

		if !waitOrRefresh(ctx, delay, l.RefreshCh) {
			return
		}
	}
}

func (l *Loop) normalizedBackoff() (time.Duration, time.Duration) {
	base := l.BaseBackoff
	if base <= 0 {
		base = defaultBaseBackoff
	}
	maxDelay := l.MaxBackoff
	if maxDelay <= 0 {
		maxDelay = defaultMaxBackoff
	}
	if maxDelay < base {
		maxDelay = base
	}
	return base, maxDelay
}

func (l *Loop) backoffDelay(attempt int) time.Duration {
	base, maxDelay := l.normalizedBackoff()
	return BackoffDelay(attempt, base, maxDelay, l.Rand)
}

func sendUpdate(ctx context.Context, updates chan<- Update, update Update) bool {
	select {
	case <-ctx.Done():
		return false
	case updates <- update:
		return true
	}
}

func waitOrRefresh(ctx context.Context, d time.Duration, refreshCh <-chan struct{}) bool {
	timer := time.NewTimer(d)
	defer timer.Stop()

	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return true
	case _, ok := <-refreshCh:
		if !ok {
			select {
			case <-ctx.Done():
				return false
			case <-timer.C:
				return true
			}
		}
		return true
	}
}
