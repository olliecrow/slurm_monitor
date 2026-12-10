package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"syscall"
	"time"

	"github.com/olliecrow/slurm_monitor/internal/config"
	"github.com/olliecrow/slurm_monitor/internal/slurm"
	"github.com/olliecrow/slurm_monitor/internal/transport"
)

const (
	doctorJSONSchemaVersion = 1

	doctorStatusOK   = "ok"
	doctorStatusWarn = "warn"
	doctorStatusFail = "fail"
)

type doctorCheck struct {
	name   string
	status string
	detail string
	err    error
}

type doctorJSON struct {
	SchemaVersion int               `json:"schema_version"`
	Mode          string            `json:"mode"`
	Target        string            `json:"target"`
	Result        string            `json:"result"`
	Checks        []doctorCheckJSON `json:"checks"`
}

type doctorCheckJSON struct {
	Name   string `json:"name"`
	Status string `json:"status"`
	Detail string `json:"detail"`
	Error  string `json:"error"`
}

type doctorDeps struct {
	lookPath          func(string) (string, error)
	open              func(string) (*os.File, error)
	buildTransport    func(config.Config) (transport.Transport, error)
	checkAvailability func(context.Context, transport.Transport, time.Duration) error
	collectSnapshot   func(context.Context, transport.Transport, config.Config) (slurm.Snapshot, error)
}

func defaultDoctorDeps() doctorDeps {
	return doctorDeps{
		lookPath:          exec.LookPath,
		open:              os.Open,
		buildTransport:    buildTransport,
		checkAvailability: checkSlurmAvailability,
		collectSnapshot:   defaultDoctorCollectSnapshot,
	}
}

func defaultDoctorCollectSnapshot(ctx context.Context, tr transport.Transport, cfg config.Config) (slurm.Snapshot, error) {
	collector := slurm.NewCollectorWithFilter(tr, cfg.CommandTimeout, scopeFilterFromConfig(cfg))
	return collector.Collect(ctx)
}

func RunDoctor(cfg config.Config, out io.Writer) error {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	return runDoctorWithDepsContext(ctx, cfg, out, defaultDoctorDeps())
}

func runDoctorWithDeps(cfg config.Config, out io.Writer, deps doctorDeps) error {
	return runDoctorWithDepsContext(context.Background(), cfg, out, deps)
}

func runDoctorWithDepsContext(ctx context.Context, cfg config.Config, out io.Writer, deps doctorDeps) error {
	target := "local"
	if cfg.Mode == config.ModeRemote {
		target = cfg.Target
	}
	cleanTarget := transport.CleanText(target)

	checks := buildDoctorChecks(ctx, cfg, deps)
	failed := false
	for _, check := range checks {
		if check.status == doctorStatusFail || check.err != nil {
			failed = true
		}
	}

	if cfg.JSON {
		if err := writeDoctorJSON(out, cfg.Mode, cleanTarget, checks, failed); err != nil {
			return err
		}
		if failed {
			return errors.New("doctor checks failed")
		}
		return nil
	}

	fmt.Fprintln(out, "slurm-monitor doctor")
	fmt.Fprintf(out, "mode: %s\n", cfg.Mode)
	fmt.Fprintf(out, "target: %s\n\n", cleanTarget)

	for _, check := range checks {
		switch check.resolvedStatus() {
		case doctorStatusFail:
			msg := check.detail
			if check.err != nil {
				msg = check.err.Error()
			}
			fmt.Fprintf(out, "[fail] %s: %s\n", check.name, transport.CleanText(msg))
		case doctorStatusWarn:
			fmt.Fprintf(out, "[warn] %s: %s\n", check.name, transport.CleanText(check.detail))
		default:
			fmt.Fprintf(out, "[ok] %s: %s\n", check.name, transport.CleanText(check.detail))
		}
	}

	if failed {
		fmt.Fprintln(out, "\ndoctor result: FAIL")
		return errors.New("doctor checks failed")
	}

	fmt.Fprintln(out, "\ndoctor result: PASS")
	return nil
}

func (c doctorCheck) resolvedStatus() string {
	if c.status != "" {
		return c.status
	}
	if c.err != nil {
		return doctorStatusFail
	}
	return doctorStatusOK
}

func writeDoctorJSON(out io.Writer, mode config.Mode, target string, checks []doctorCheck, failed bool) error {
	result := "PASS"
	if failed {
		result = "FAIL"
	}
	items := make([]doctorCheckJSON, 0, len(checks))
	for _, check := range checks {
		status := check.resolvedStatus()
		errText := ""
		detailText := transport.CleanText(check.detail)
		if check.err != nil {
			errText = transport.CleanText(check.err.Error())
		}
		items = append(items, doctorCheckJSON{
			Name:   check.name,
			Status: status,
			Detail: detailText,
			Error:  errText,
		})
	}
	payload := doctorJSON{
		SchemaVersion: doctorJSONSchemaVersion,
		Mode:          string(mode),
		Target:        target,
		Result:        result,
		Checks:        items,
	}
	enc := json.NewEncoder(out)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	return enc.Encode(payload)
}

func formatDoctorLatency(d time.Duration) string {
	if d < 0 {
		d = 0
	}
	if d < time.Millisecond {
		return d.Round(time.Microsecond).String()
	}
	return d.Round(time.Millisecond).String()
}

func buildDoctorChecks(parentCtx context.Context, cfg config.Config, deps doctorDeps) []doctorCheck {
	checks := make([]doctorCheck, 0, 10)

	appendToolCheck := func(scope string, tool string) {
		if path, err := deps.lookPath(tool); err != nil {
			checks = append(checks, doctorCheck{
				name:   scope + " tool " + tool,
				status: doctorStatusFail,
				err:    fmt.Errorf("not found in PATH"),
			})
		} else {
			checks = append(checks, doctorCheck{
				name:   scope + " tool " + tool,
				status: doctorStatusOK,
				detail: transport.CleanText(path),
			})
		}
	}

	openFile := deps.open
	if openFile == nil {
		openFile = os.Open
	}

	appendFileCheck := func(name string, path string, checkStrictPerms bool) {
		if path == "" {
			return
		}
		display := transport.CleanText(path)
		f, err := openFile(path)
		if err != nil {
			checks = append(checks, doctorCheck{
				name:   name,
				status: doctorStatusFail,
				err:    fmt.Errorf("path is not readable: %s", display),
			})
			return
		}
		defer f.Close()
		info, err := f.Stat()
		if err != nil {
			checks = append(checks, doctorCheck{
				name:   name,
				status: doctorStatusFail,
				err:    fmt.Errorf("path is not readable: %s", display),
			})
			return
		}
		if info.IsDir() {
			checks = append(checks, doctorCheck{
				name:   name,
				status: doctorStatusFail,
				err:    fmt.Errorf("expected a file but found a directory: %s", display),
			})
			return
		}
		if checkStrictPerms && info.Mode().Perm()&0o077 != 0 {
			checks = append(checks, doctorCheck{
				name:   name,
				status: doctorStatusFail,
				err:    fmt.Errorf("permissions %#o are too open for %s (expected 0600 or 0400)", info.Mode().Perm(), display),
			})
			return
		}
		checks = append(checks, doctorCheck{
			name:   name,
			status: doctorStatusOK,
			detail: display,
		})
	}

	if cfg.Mode == config.ModeLocal {
		for _, tool := range []string{"sh", "squeue", "scontrol"} {
			appendToolCheck("local", tool)
		}
	} else {
		appendToolCheck("local", "ssh")
		appendFileCheck("ssh config file", cfg.SSHConfig, false)
		appendFileCheck("ssh identity file", cfg.IdentityFile, true)
		if cfg.ConnectTimeout > 0 && cfg.CommandTimeout > 0 && 2*cfg.ConnectTimeout > cfg.CommandTimeout {
			checks = append(checks, doctorCheck{
				name:   "ssh timeout configuration",
				status: doctorStatusWarn,
				detail: fmt.Sprintf("2*connect-timeout (%s) exceeds command-timeout (%s); consider raising --command-timeout or lowering --connect-timeout", 2*cfg.ConnectTimeout, cfg.CommandTimeout),
			})
		}
	}

	tr, err := deps.buildTransport(cfg)
	if err != nil {
		checks = append(checks, doctorCheck{
			name:   "transport initialization",
			status: doctorStatusFail,
			err:    err,
		})
		return checks
	}

	if ssh, ok := tr.(*transport.SSHTransport); ok {
		checks = append(checks, doctorCheck{
			name:   "ssh multiplexing",
			status: doctorStatusOK,
			detail: transport.CleanText(ssh.MultiplexingStatus()),
		})
	}
	ctx, cancel := context.WithTimeout(parentCtx, cfg.CommandTimeout)
	defer cancel()

	if err := deps.checkAvailability(ctx, tr, cfg.CommandTimeout); err != nil {
		checks = append(checks, doctorCheck{
			name:   "slurm preflight",
			status: doctorStatusFail,
			err:    err,
		})
		return checks
	}
	checks = append(checks, doctorCheck{
		name:   "slurm preflight",
		status: doctorStatusOK,
		detail: "required Slurm commands are reachable on " + transport.CleanText(tr.Describe()),
	})

	collectSnapshot := deps.collectSnapshot
	if collectSnapshot == nil {
		collectSnapshot = defaultDoctorCollectSnapshot
	}
	snapCtx, cancelSnap := context.WithTimeout(parentCtx, cfg.CommandTimeout)
	start := time.Now()
	snap, err := collectSnapshot(snapCtx, tr, cfg)
	elapsed := time.Since(start)
	cancelSnap()
	if err != nil {
		checks = append(checks, doctorCheck{
			name:   "slurm snapshot",
			status: doctorStatusFail,
			err:    err,
		})
	} else {
		checks = append(checks, doctorCheck{
			name:   "slurm snapshot",
			status: doctorStatusOK,
			detail: fmt.Sprintf("%d jobs, %d nodes in %s", snap.Queue.TotalJobs(), snap.Available.TotalNodes, formatDoctorLatency(elapsed)),
		})
	}

	return checks
}

func RunDryRun(cfg config.Config, out io.Writer) error {
	target := "local"
	if cfg.Mode == config.ModeRemote {
		target = cfg.Target
	}

	duration := "unbounded"
	if cfg.Duration > 0 {
		duration = cfg.Duration.String()
	}

	fmt.Fprintln(out, "slurm-monitor dry-run")
	fmt.Fprintf(out, "mode: %s\n", cfg.Mode)
	fmt.Fprintf(out, "target: %s\n", transport.CleanText(target))
	fmt.Fprintf(out, "refresh: %s\n", cfg.Refresh)
	fmt.Fprintf(out, "connect-timeout: %s\n", cfg.ConnectTimeout)
	fmt.Fprintf(out, "command-timeout: %s\n", cfg.CommandTimeout)
	fmt.Fprintf(out, "duration: %s\n", duration)
	fmt.Fprintf(out, "once: %t\n", cfg.Once)
	if cfg.Once {
		limitText := fmt.Sprintf("%d", defaultOnceTextLimit)
		if cfg.LimitSet {
			if cfg.Limit == 0 {
				limitText = "unlimited"
			} else {
				limitText = fmt.Sprintf("%d", cfg.Limit)
			}
		}
		fmt.Fprintf(out, "limit: %s\n", limitText)
	}
	fmt.Fprintf(out, "compact: %t\n", cfg.Compact)
	fmt.Fprintf(out, "no-color: %t\n", cfg.NoColor)
	if filterSummary := scopeFilterFromConfig(cfg).Summary(); filterSummary != "" {
		fmt.Fprintf(out, "filters: %s\n", filterSummary)
	}
	fmt.Fprintln(out)

	fmt.Fprintln(out, "planned sequence:")
	fmt.Fprintln(out, "1. Parse flags and build the configured transport.")
	if cfg.Mode == config.ModeLocal {
		fmt.Fprintln(out, "2. Run a local preflight check for sh, squeue, and scontrol.")
	} else {
		fmt.Fprintln(out, "2. Connect over OpenSSH to the target and validate squeue and scontrol remotely.")
	}
	if cfg.Once {
		fmt.Fprintln(out, "3. Collect one snapshot, print summary metrics, and exit.")
	} else {
		fmt.Fprintln(out, "3. Start the polling loop and render the live TUI until interrupted or duration is reached.")
	}
	fmt.Fprintln(out, "4. Exit without mutating any Slurm queue or cluster state.")
	fmt.Fprintln(out, "\ndry-run only: no local or remote commands were executed.")

	return nil
}
