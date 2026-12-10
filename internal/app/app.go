package app

import (
	"context"
	"errors"
	"fmt"
	"io"
	"math/rand"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/olliecrow/slurm_monitor/internal/config"
	"github.com/olliecrow/slurm_monitor/internal/monitor"
	"github.com/olliecrow/slurm_monitor/internal/slurm"
	"github.com/olliecrow/slurm_monitor/internal/transport"
	"github.com/olliecrow/slurm_monitor/internal/tui"
)

// missingSlurmCommandsError lets retry classification avoid string matching.
type missingSlurmCommandsError struct {
	source  string
	missing string
}

func (e *missingSlurmCommandsError) Error() string {
	return fmt.Sprintf("missing required Slurm commands on %s: %s", transport.CleanText(e.source), transport.CleanText(e.missing))
}

type monitorDeps struct {
	buildTransport func(config.Config) (transport.Transport, error)
	runTUI         func(tui.Model) error
	stdout         io.Writer
	stderr         io.Writer
}

func defaultMonitorDeps() monitorDeps {
	return monitorDeps{
		buildTransport: buildTransport,
		runTUI: func(model tui.Model) error {
			prog := tea.NewProgram(model, tea.WithAltScreen())
			_, err := prog.Run()
			return err
		},
		stdout: os.Stdout,
		stderr: os.Stderr,
	}
}

func Run(cfg config.Config) error {
	switch cfg.Command {
	case config.CommandDoctor:
		return RunDoctor(cfg, os.Stdout)
	case config.CommandDryRun:
		return RunDryRun(cfg, os.Stdout)
	case config.CommandMonitor:
		return runMonitorWithDeps(cfg, defaultMonitorDeps())
	default:
		return fmt.Errorf("unsupported command: %s", cfg.Command)
	}
}

func runMonitorWithDeps(cfg config.Config, deps monitorDeps) error {
	if deps.buildTransport == nil {
		deps.buildTransport = buildTransport
	}
	if deps.runTUI == nil {
		deps.runTUI = defaultMonitorDeps().runTUI
	}
	if deps.stdout == nil {
		deps.stdout = os.Stdout
	}
	if deps.stderr == nil {
		deps.stderr = os.Stderr
	}

	tr, err := deps.buildTransport(cfg)
	if err != nil {
		return err
	}
	if ssh, ok := tr.(*transport.SSHTransport); ok {
		if notice := ssh.MultiplexingNotice(); notice != "" {
			fmt.Fprintln(deps.stderr, transport.CleanText(notice))
		}
	}

	var (
		runCtx context.Context
		cancel context.CancelFunc
	)
	if cfg.Duration > 0 {
		runCtx, cancel = context.WithTimeout(context.Background(), cfg.Duration)
	} else {
		runCtx, cancel = context.WithCancel(context.Background())
	}
	defer cancel()

	sigCtx, stopSignals := signal.NotifyContext(runCtx, os.Interrupt, syscall.SIGTERM)

	source := transport.CleanText(tr.Describe())
	filter := scopeFilterFromConfig(cfg)
	collector := slurm.NewCollectorWithFilter(tr, cfg.CommandTimeout, filter)
	if cfg.Once {
		defer stopSignals()
		if err := checkSlurmAvailability(sigCtx, tr, cfg.CommandTimeout); err != nil {
			return err
		}
		return runOnceWithConfig(sigCtx, collector, source, cfg, deps.stdout)
	}

	err = awaitSlurmAvailability(sigCtx, tr, cfg.CommandTimeout)
	stopSignals()
	if err != nil {
		if monitorDurationExpired(cfg, runCtx) {
			return nil
		}
		return err
	}

	refreshCh := make(chan struct{}, 1)
	updates := make(chan monitor.Update, 8)
	loop := monitor.NewLoop(collector, cfg.Refresh)
	loop.RefreshCh = refreshCh
	loopDone := make(chan struct{})
	go func() {
		defer close(loopDone)
		loop.Run(runCtx, updates)
	}()

	model := tui.NewModel(tui.Options{
		Source:        source,
		FilterSummary: filter.Summary(),
		Compact:       cfg.Compact,
		NoColor:       cfg.NoColor,
		Refresh:       cfg.Refresh,
		RefreshCh:     refreshCh,
		Updates:       updates,
	})

	runErr := deps.runTUI(model)
	cancel()
	<-loopDone
	return runErr
}

func scopeFilterFromConfig(cfg config.Config) slurm.ScopeFilter {
	return slurm.ScopeFilter{
		Partitions: cfg.Partitions,
		Users:      cfg.Users,
	}
}

func monitorDurationExpired(cfg config.Config, ctx context.Context) bool {
	return cfg.Duration > 0 && !cfg.Once && errors.Is(ctx.Err(), context.DeadlineExceeded)
}

func buildTransport(cfg config.Config) (transport.Transport, error) {
	switch cfg.Mode {
	case config.ModeLocal:
		return transport.NewLocalTransport(), nil
	case config.ModeRemote:
		return transport.NewSSHTransport(transport.SSHOptions{
			Target:         cfg.Target,
			ConfigPath:     cfg.SSHConfig,
			IdentityFile:   cfg.IdentityFile,
			Port:           cfg.Port,
			ConnectTimeout: cfg.ConnectTimeout,
		}), nil
	default:
		return nil, fmt.Errorf("unsupported mode: %s", cfg.Mode)
	}
}

func checkSlurmAvailability(ctx context.Context, tr transport.Transport, timeout time.Duration) error {
	const missingMarker = "__SLURM_MONITOR_MISSING__"
	const checkCmd = `missing=""; for c in squeue scontrol; do if ! command -v "$c" >/dev/null 2>&1; then missing="$missing $c"; fi; done; if [ -n "$missing" ]; then printf '__SLURM_MONITOR_MISSING__%s\n' "$missing"; exit 7; fi`

	checkCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	res, err := tr.Run(checkCtx, checkCmd)
	if err != nil {
		source := transport.CleanText(tr.Describe())
		var runErr *transport.RunError
		if errors.As(err, &runErr) && runErr.ExitCode == 7 {
			missing := ""
			for line := range strings.SplitSeq(res.Stdout, "\n") {
				if value, ok := strings.CutPrefix(strings.TrimSpace(line), missingMarker); ok {
					missing = transport.CleanText(strings.TrimSpace(value))
					break
				}
			}
			if missing == "" {
				return fmt.Errorf("Slurm capability check failed without a missing-command list on %s: %w", source, err)
			}
			return &missingSlurmCommandsError{
				source:  source,
				missing: missing,
			}
		}
		if errors.As(err, &runErr) && runErr.Timeout {
			return fmt.Errorf("Slurm capability check timed out on %s; consider increasing --command-timeout: %w", source, err)
		}
		return fmt.Errorf("failed Slurm capability check on %s: %w", source, err)
	}
	return nil
}

func awaitSlurmAvailability(ctx context.Context, tr transport.Transport, timeout time.Duration) error {
	return awaitSlurmAvailabilityWithBackoff(ctx, tr, timeout, 1*time.Second, 30*time.Second)
}

func awaitSlurmAvailabilityWithBackoff(
	ctx context.Context,
	tr transport.Transport,
	timeout time.Duration,
	baseDelay time.Duration,
	maxDelay time.Duration,
) error {
	if baseDelay <= 0 {
		baseDelay = 1 * time.Second
	}
	if maxDelay < baseDelay {
		maxDelay = baseDelay
	}

	rng := rand.New(rand.NewSource(time.Now().UnixNano()))
	attempt := 0
	for {
		err := checkSlurmAvailability(ctx, tr, timeout)
		if err == nil {
			return nil
		}
		if isMissingSlurmCommandError(err) {
			return err
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if !transport.IsRetryable(err) {
			return err
		}

		attempt++
		delay := monitor.BackoffDelay(attempt, baseDelay, maxDelay, rng)

		fmt.Fprintf(
			os.Stderr,
			"slurm-monitor: transient preflight failure on %s: %s; retrying in %s (Ctrl+C to stop)\n",
			transport.CleanText(tr.Describe()),
			transport.CleanText(err.Error()),
			delay,
		)

		timer := time.NewTimer(delay)
		select {
		case <-ctx.Done():
			timer.Stop()
			return ctx.Err()
		case <-timer.C:
		}
	}
}

func isMissingSlurmCommandError(err error) bool {
	if err == nil {
		return false
	}
	var missingErr *missingSlurmCommandsError
	return errors.As(err, &missingErr)
}

func runOnce(ctx context.Context, collector *slurm.Collector, source string, out io.Writer) error {
	return runOnceWithConfig(ctx, collector, source, config.Config{Once: true}, out)
}

func runOnceWithConfig(ctx context.Context, collector *slurm.Collector, source string, cfg config.Config, out io.Writer) error {
	snapshot, err := collector.Collect(ctx)
	if err != nil {
		return err
	}

	limit := resolveOnceLimit(cfg)
	if cfg.JSON {
		return writeSnapshotJSON(out, source, snapshot, limit)
	}
	writeSnapshotText(out, source, snapshot, limit)
	return nil
}
