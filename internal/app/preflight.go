package app

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"syscall"
	"time"

	"github.com/olliecrow/slurm_monitor/internal/config"
	"github.com/olliecrow/slurm_monitor/internal/transport"
)

type doctorCheck struct {
	name   string
	detail string
	err    error
}

type doctorDeps struct {
	lookPath          func(string) (string, error)
	open              func(string) (*os.File, error)
	buildTransport    func(config.Config) (transport.Transport, error)
	checkAvailability func(context.Context, transport.Transport, time.Duration) error
}

func defaultDoctorDeps() doctorDeps {
	return doctorDeps{
		lookPath:          exec.LookPath,
		open:              os.Open,
		buildTransport:    buildTransport,
		checkAvailability: checkSlurmAvailability,
	}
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

	fmt.Fprintln(out, "slurm-monitor doctor")
	fmt.Fprintf(out, "mode: %s\n", cfg.Mode)
	fmt.Fprintf(out, "target: %s\n\n", transport.CleanText(target))

	checks := buildDoctorChecks(ctx, cfg, deps)
	failed := false
	for _, check := range checks {
		if check.err != nil {
			failed = true
			fmt.Fprintf(out, "[fail] %s: %s\n", check.name, transport.CleanText(check.err.Error()))
			continue
		}
		fmt.Fprintf(out, "[ok] %s: %s\n", check.name, transport.CleanText(check.detail))
	}

	if failed {
		fmt.Fprintln(out, "\ndoctor result: FAIL")
		return errors.New("doctor checks failed")
	}

	fmt.Fprintln(out, "\ndoctor result: PASS")
	return nil
}

func buildDoctorChecks(parentCtx context.Context, cfg config.Config, deps doctorDeps) []doctorCheck {
	checks := make([]doctorCheck, 0, 8)

	appendToolCheck := func(scope string, tool string) {
		if path, err := deps.lookPath(tool); err != nil {
			checks = append(checks, doctorCheck{
				name: scope + " tool " + tool,
				err:  fmt.Errorf("not found in PATH"),
			})
		} else {
			checks = append(checks, doctorCheck{
				name:   scope + " tool " + tool,
				detail: transport.CleanText(path),
			})
		}
	}

	openFile := deps.open
	if openFile == nil {
		openFile = os.Open
	}

	appendFileCheck := func(name string, path string) {
		if path == "" {
			return
		}
		display := transport.CleanText(path)
		f, err := openFile(path)
		if err != nil {
			checks = append(checks, doctorCheck{
				name: name,
				err:  fmt.Errorf("path is not readable: %s", display),
			})
			return
		}
		defer f.Close()
		info, err := f.Stat()
		if err != nil {
			checks = append(checks, doctorCheck{
				name: name,
				err:  fmt.Errorf("path is not readable: %s", display),
			})
			return
		}
		if info.IsDir() {
			checks = append(checks, doctorCheck{
				name: name,
				err:  fmt.Errorf("expected a file but found a directory: %s", display),
			})
			return
		}
		checks = append(checks, doctorCheck{
			name:   name,
			detail: display,
		})
	}

	if cfg.Mode == config.ModeLocal {
		for _, tool := range []string{"sh", "squeue", "scontrol"} {
			appendToolCheck("local", tool)
		}
	} else {
		appendToolCheck("local", "ssh")
		appendFileCheck("ssh config file", cfg.SSHConfig)
		appendFileCheck("ssh identity file", cfg.IdentityFile)
	}

	tr, err := deps.buildTransport(cfg)
	if err != nil {
		checks = append(checks, doctorCheck{
			name: "transport initialization",
			err:  err,
		})
		return checks
	}

	if ssh, ok := tr.(*transport.SSHTransport); ok {
		checks = append(checks, doctorCheck{name: "ssh multiplexing", detail: transport.CleanText(ssh.MultiplexingStatus())})
	}
	ctx, cancel := context.WithTimeout(parentCtx, cfg.CommandTimeout)
	defer cancel()

	if err := deps.checkAvailability(ctx, tr, cfg.CommandTimeout); err != nil {
		checks = append(checks, doctorCheck{
			name: "slurm preflight",
			err:  err,
		})
	} else {
		checks = append(checks, doctorCheck{
			name:   "slurm preflight",
			detail: "required Slurm commands are reachable on " + transport.CleanText(tr.Describe()),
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
