package app

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/olliecrow/slurm_monitor/internal/config"
	"github.com/olliecrow/slurm_monitor/internal/slurm"
	"github.com/olliecrow/slurm_monitor/internal/transport"
)

const validDoctorSnapshotStdout = "__SLURM_MONITOR_BEGIN__\nNodeName=node-a CPUAlloc=4 CPUEfctv=16 CPUTot=16 State=MIXED CfgTRES=cpu=16,gres/gpu=2 AllocTRES=cpu=4,gres/gpu=1\n__SLURM_MONITOR_SPLIT__\n1001|RUNNING|alice|gpu|4|16G|cpu=4,gres/gpu=1|None\n1002|PENDING|bob|cpu|2|8G|cpu=2|Priority\n"

func TestRunDoctorWithDepsLocalPass(t *testing.T) {
	cfg := config.Config{
		Mode:           config.ModeLocal,
		CommandTimeout: 2 * time.Second,
	}

	deps := doctorDeps{
		lookPath: func(name string) (string, error) {
			return "/usr/bin/" + name, nil
		},
		open: os.Open,
		buildTransport: func(config.Config) (transport.Transport, error) {
			return fakeTransport{result: transport.RunResult{Stdout: validDoctorSnapshotStdout}}, nil
		},
		checkAvailability: func(context.Context, transport.Transport, time.Duration) error {
			return nil
		},
	}

	var out strings.Builder
	err := runDoctorWithDeps(cfg, &out, deps)
	if err != nil {
		t.Fatalf("expected nil error, got %v", err)
	}

	text := out.String()
	required := []string{
		"slurm-monitor doctor",
		"[ok] local tool sh",
		"[ok] local tool squeue",
		"[ok] local tool scontrol",
		"[ok] slurm snapshot: 2 jobs, 1 nodes in ",
		"doctor result: PASS",
	}
	for _, item := range required {
		if !strings.Contains(text, item) {
			t.Fatalf("doctor output missing %q", item)
		}
	}
}

func TestRunDoctorWithDepsRemoteFailure(t *testing.T) {
	cfg := config.Config{
		Mode:           config.ModeRemote,
		Target:         "cluster_alias",
		CommandTimeout: 2 * time.Second,
	}

	deps := doctorDeps{
		lookPath: func(name string) (string, error) {
			if name == "ssh" {
				return "", errors.New("not found")
			}
			return "/usr/bin/" + name, nil
		},
		open: os.Open,
		buildTransport: func(config.Config) (transport.Transport, error) {
			return fakeTransport{}, nil
		},
		checkAvailability: func(context.Context, transport.Transport, time.Duration) error {
			return errors.New("remote check failed")
		},
	}

	var out strings.Builder
	err := runDoctorWithDeps(cfg, &out, deps)
	if err == nil {
		t.Fatalf("expected failure")
	}

	text := out.String()
	required := []string{
		"[fail] local tool ssh",
		"[fail] slurm preflight",
		"doctor result: FAIL",
	}
	for _, item := range required {
		if !strings.Contains(text, item) {
			t.Fatalf("doctor output missing %q", item)
		}
	}
}

func TestRunDryRunLocal(t *testing.T) {
	cfg := config.Config{
		Mode:           config.ModeLocal,
		Refresh:        2 * time.Second,
		ConnectTimeout: 10 * time.Second,
		CommandTimeout: 15 * time.Second,
	}

	var out strings.Builder
	if err := RunDryRun(cfg, &out); err != nil {
		t.Fatalf("expected nil error, got %v", err)
	}

	text := out.String()
	required := []string{
		"slurm-monitor dry-run",
		"mode: local",
		"Run a local preflight check for sh, squeue, and scontrol.",
		"dry-run only: no local or remote commands were executed.",
	}
	for _, item := range required {
		if !strings.Contains(text, item) {
			t.Fatalf("dry-run output missing %q", item)
		}
	}
}

func TestRunDryRunRemoteOnce(t *testing.T) {
	cfg := config.Config{
		Mode:           config.ModeRemote,
		Target:         "cluster_alias",
		Refresh:        1 * time.Second,
		ConnectTimeout: 9 * time.Second,
		CommandTimeout: 11 * time.Second,
		Once:           true,
		Duration:       30 * time.Minute,
	}

	var out strings.Builder
	if err := RunDryRun(cfg, &out); err != nil {
		t.Fatalf("expected nil error, got %v", err)
	}

	text := out.String()
	required := []string{
		"mode: remote",
		"target: cluster_alias",
		"limit: 10",
		"Collect one snapshot, print summary metrics, and exit.",
		"duration: 30m0s",
	}
	for _, item := range required {
		if !strings.Contains(text, item) {
			t.Fatalf("dry-run output missing %q", item)
		}
	}
}

type describedTransport struct {
	description string
}

func (t describedTransport) Run(context.Context, string) (transport.RunResult, error) {
	return transport.RunResult{Stdout: validDoctorSnapshotStdout}, nil
}

func (t describedTransport) Describe() string {
	return t.description
}

func TestRunDoctorChecksRealFileReadability(t *testing.T) {
	dir := t.TempDir()
	readableFile := filepath.Join(dir, "ssh_config")
	if err := os.WriteFile(readableFile, []byte("Host example\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	unreadableFile := filepath.Join(dir, "id_unreadable")
	if err := os.WriteFile(unreadableFile, []byte("secret"), 0o000); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(unreadableFile, 0o600) })

	baseDeps := func(openFn func(string) (*os.File, error)) doctorDeps {
		return doctorDeps{
			lookPath: func(name string) (string, error) { return "/usr/bin/" + name, nil },
			open:     openFn,
			buildTransport: func(config.Config) (transport.Transport, error) {
				return describedTransport{description: "ssh:cluster"}, nil
			},
			checkAvailability: func(context.Context, transport.Transport, time.Duration) error { return nil },
		}
	}

	// Readable file passes.
	var out strings.Builder
	err := runDoctorWithDeps(config.Config{
		Mode:           config.ModeRemote,
		Target:         "cluster",
		SSHConfig:      readableFile,
		CommandTimeout: time.Second,
	}, &out, baseDeps(os.Open))
	if err != nil {
		t.Fatalf("expected readable file to pass, got %v\n%s", err, out.String())
	}
	if !strings.Contains(out.String(), "[ok] ssh config file: "+readableFile) {
		t.Fatalf("expected readable file ok line, got:\n%s", out.String())
	}

	// Directory fails with explicit directory message.
	out.Reset()
	err = runDoctorWithDeps(config.Config{
		Mode:           config.ModeRemote,
		Target:         "cluster",
		SSHConfig:      dir,
		CommandTimeout: time.Second,
	}, &out, baseDeps(os.Open))
	if err == nil || !strings.Contains(out.String(), "expected a file but found a directory") {
		t.Fatalf("expected directory check failure, err=%v out=\n%s", err, out.String())
	}

	// Unreadable file fails (verified via real permissions when non-root, and always via injected open).
	if os.Geteuid() != 0 {
		out.Reset()
		err = runDoctorWithDeps(config.Config{
			Mode:           config.ModeRemote,
			Target:         "cluster",
			IdentityFile:   unreadableFile,
			CommandTimeout: time.Second,
		}, &out, baseDeps(os.Open))
		if err == nil || !strings.Contains(out.String(), "[fail] ssh identity file: path is not readable") {
			t.Fatalf("expected unreadable 000 file to fail, err=%v out=\n%s", err, out.String())
		}
	}
	out.Reset()
	err = runDoctorWithDeps(config.Config{
		Mode:           config.ModeRemote,
		Target:         "cluster",
		IdentityFile:   readableFile,
		CommandTimeout: time.Second,
	}, &out, baseDeps(func(string) (*os.File, error) {
		return nil, os.ErrPermission
	}))
	if err == nil || !strings.Contains(out.String(), "[fail] ssh identity file: path is not readable") {
		t.Fatalf("expected permission denied open to fail, err=%v out=\n%s", err, out.String())
	}
}

func TestRunDoctorChecksWhitespaceOnlySSHPaths(t *testing.T) {
	deps := doctorDeps{
		lookPath: func(name string) (string, error) { return "/usr/bin/" + name, nil },
		open:     os.Open,
		buildTransport: func(config.Config) (transport.Transport, error) {
			return describedTransport{description: "ssh:cluster"}, nil
		},
		checkAvailability: func(context.Context, transport.Transport, time.Duration) error { return nil },
	}

	var out strings.Builder
	err := runDoctorWithDeps(config.Config{
		Mode:           config.ModeRemote,
		Target:         "cluster",
		SSHConfig:      "   ",
		IdentityFile:   " \t ",
		CommandTimeout: time.Second,
	}, &out, deps)
	if err == nil {
		t.Fatalf("expected whitespace-only SSH paths to fail doctor, got:\n%s", out.String())
	}
	text := out.String()
	if !strings.Contains(text, "[fail] ssh config file:") || !strings.Contains(text, "[fail] ssh identity file:") {
		t.Fatalf("expected both whitespace-only paths to fail, got:\n%s", text)
	}
}

func TestRunDoctorAndDryRunSanitizeDisplayedPathsAndSource(t *testing.T) {
	dirtyTarget := "cluster\x1b[31m\a"
	dirtyPath := "/tmp/nonexistent-\x1b]0;pwn\a-cfg"
	deps := doctorDeps{
		lookPath: func(name string) (string, error) {
			return "/usr/bin/" + name + "\x1b[2J", nil
		},
		open: os.Open,
		buildTransport: func(config.Config) (transport.Transport, error) {
			return describedTransport{description: "ssh:" + dirtyTarget}, nil
		},
		checkAvailability: func(context.Context, transport.Transport, time.Duration) error { return nil },
	}

	cfg := config.Config{
		Mode:           config.ModeRemote,
		Target:         dirtyTarget,
		SSHConfig:      dirtyPath,
		CommandTimeout: time.Second,
	}

	var doctorOut strings.Builder
	_ = runDoctorWithDeps(cfg, &doctorOut, deps)
	if strings.ContainsAny(doctorOut.String(), "\x1b\a") {
		t.Fatalf("doctor output contains unsanitized control chars: %q", doctorOut.String())
	}
	if !strings.Contains(doctorOut.String(), "target: cluster\n") {
		t.Fatalf("expected sanitized target in doctor output:\n%s", doctorOut.String())
	}
	if !strings.Contains(doctorOut.String(), "required Slurm commands are reachable on ssh:cluster") {
		t.Fatalf("expected sanitized source in doctor output:\n%s", doctorOut.String())
	}

	var dryRunOut strings.Builder
	if err := RunDryRun(cfg, &dryRunOut); err != nil {
		t.Fatalf("unexpected dry-run error: %v", err)
	}
	if strings.ContainsAny(dryRunOut.String(), "\x1b\a") {
		t.Fatalf("dry-run output contains unsanitized control chars: %q", dryRunOut.String())
	}
	if !strings.Contains(dryRunOut.String(), "target: cluster\n") {
		t.Fatalf("expected sanitized target in dry-run output:\n%s", dryRunOut.String())
	}
}

func TestRunDryRunIncludesFilterSummary(t *testing.T) {
	cfg := config.Config{
		Mode:           config.ModeLocal,
		Refresh:        5 * time.Second,
		ConnectTimeout: 10 * time.Second,
		CommandTimeout: 15 * time.Second,
		Partitions:     []string{"gpu", "highmem"},
		Users:          []string{"alice"},
	}
	var out strings.Builder
	if err := RunDryRun(cfg, &out); err != nil {
		t.Fatalf("RunDryRun failed: %v", err)
	}
	if !strings.Contains(out.String(), "filters: partition=gpu,highmem user=alice\n") {
		t.Fatalf("expected filter summary in dry-run output:\n%s", out.String())
	}
}

func TestRunDoctorChecksIdentityFilePermissions(t *testing.T) {
	dir := t.TempDir()
	openKey := filepath.Join(dir, "id_open")
	if err := os.WriteFile(openKey, []byte("dummy"), 0o644); err != nil {
		t.Fatal(err)
	}
	strictKey := filepath.Join(dir, "id_strict")
	if err := os.WriteFile(strictKey, []byte("dummy"), 0o400); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(strictKey, 0o600) })

	openConfig := filepath.Join(dir, "ssh_config")
	if err := os.WriteFile(openConfig, []byte("Host cluster\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	deps := doctorDeps{
		lookPath: func(name string) (string, error) { return "/usr/bin/" + name, nil },
		open:     os.Open,
		buildTransport: func(config.Config) (transport.Transport, error) {
			return describedTransport{description: "ssh:cluster"}, nil
		},
		checkAvailability: func(context.Context, transport.Transport, time.Duration) error { return nil },
	}

	var out strings.Builder
	err := runDoctorWithDeps(config.Config{
		Mode:           config.ModeRemote,
		Target:         "cluster",
		IdentityFile:   openKey,
		ConnectTimeout: 5 * time.Second,
		CommandTimeout: 15 * time.Second,
	}, &out, deps)
	if err == nil {
		t.Fatalf("expected open identity file permissions to fail, got:\n%s", out.String())
	}
	if !strings.Contains(out.String(), "expected 0600 or 0400") {
		t.Fatalf("expected actionable permission message, got:\n%s", out.String())
	}

	// 0400 identity file and 0644 ssh_config should both pass.
	out.Reset()
	err = runDoctorWithDeps(config.Config{
		Mode:           config.ModeRemote,
		Target:         "cluster",
		SSHConfig:      openConfig,
		IdentityFile:   strictKey,
		ConnectTimeout: 5 * time.Second,
		CommandTimeout: 15 * time.Second,
	}, &out, deps)
	if err != nil {
		t.Fatalf("expected 0400 identity key and 0644 ssh config to pass, got %v\n%s", err, out.String())
	}
}

func TestRunDoctorWarnsOnTightTimeoutRatioAndStillPasses(t *testing.T) {
	deps := doctorDeps{
		lookPath: func(name string) (string, error) { return "/usr/bin/" + name, nil },
		open:     os.Open,
		buildTransport: func(config.Config) (transport.Transport, error) {
			return describedTransport{description: "ssh:cluster"}, nil
		},
		checkAvailability: func(context.Context, transport.Transport, time.Duration) error { return nil },
	}

	var out strings.Builder
	err := runDoctorWithDeps(config.Config{
		Mode:           config.ModeRemote,
		Target:         "cluster",
		ConnectTimeout: 10 * time.Second,
		CommandTimeout: 15 * time.Second,
	}, &out, deps)
	if err != nil {
		t.Fatalf("expected PASS despite warning, got %v\n%s", err, out.String())
	}
	if !strings.Contains(out.String(), "[warn] ssh timeout configuration:") || !strings.Contains(out.String(), "doctor result: PASS") {
		t.Fatalf("expected [warn] and PASS, got:\n%s", out.String())
	}

	// No warning when 2*ConnectTimeout <= CommandTimeout.
	out.Reset()
	err = runDoctorWithDeps(config.Config{
		Mode:           config.ModeRemote,
		Target:         "cluster",
		ConnectTimeout: 5 * time.Second,
		CommandTimeout: 10 * time.Second,
	}, &out, deps)
	if err != nil {
		t.Fatalf("expected PASS, got %v", err)
	}
	if strings.Contains(out.String(), "[warn]") {
		t.Fatalf("did not expect warning when 2*connect <= command timeout, got:\n%s", out.String())
	}
}

func TestRunDoctorSnapshotSmokeCheckFailureAndJSONOutput(t *testing.T) {
	// Snapshot failure fails doctor and emits structured FAIL JSON.
	failDeps := doctorDeps{
		lookPath: func(name string) (string, error) { return "/usr/bin/" + name, nil },
		open:     os.Open,
		buildTransport: func(config.Config) (transport.Transport, error) {
			return describedTransport{description: "ssh:cluster"}, nil
		},
		checkAvailability: func(context.Context, transport.Transport, time.Duration) error { return nil },
		collectSnapshot: func(context.Context, transport.Transport, config.Config) (slurm.Snapshot, error) {
			return slurm.Snapshot{}, errors.New("squeue timed out")
		},
	}

	var failJSON strings.Builder
	err := runDoctorWithDeps(config.Config{
		Mode:           config.ModeRemote,
		Target:         "cluster",
		JSON:           true,
		ConnectTimeout: 10 * time.Second,
		CommandTimeout: 15 * time.Second,
	}, &failJSON, failDeps)
	if err == nil {
		t.Fatal("expected non-nil error when doctor --json fails")
	}

	var decodedFail doctorJSON
	if jerr := json.Unmarshal([]byte(failJSON.String()), &decodedFail); jerr != nil {
		t.Fatalf("doctor --json output invalid JSON: %v\n%s", jerr, failJSON.String())
	}
	if decodedFail.SchemaVersion != 1 || decodedFail.Mode != "remote" || decodedFail.Target != "cluster" || decodedFail.Result != "FAIL" {
		t.Fatalf("unexpected FAIL doctor JSON header: %+v", decodedFail)
	}
	foundWarn := false
	foundSnapFail := false
	for _, c := range decodedFail.Checks {
		if c.Name == "ssh timeout configuration" && c.Status == "warn" {
			foundWarn = true
		}
		if c.Name == "slurm snapshot" && c.Status == "fail" && strings.Contains(c.Error, "squeue timed out") {
			foundSnapFail = true
		}
	}
	if !foundWarn || !foundSnapFail {
		t.Fatalf("expected warn and snapshot fail checks in JSON, got %+v", decodedFail.Checks)
	}

	// PASS JSON with warning still returns nil error and result PASS.
	passDeps := doctorDeps{
		lookPath: func(name string) (string, error) { return "/usr/bin/" + name, nil },
		open:     os.Open,
		buildTransport: func(config.Config) (transport.Transport, error) {
			return describedTransport{description: "ssh:cluster"}, nil
		},
		checkAvailability: func(context.Context, transport.Transport, time.Duration) error { return nil },
	}
	var passJSON strings.Builder
	err = runDoctorWithDeps(config.Config{
		Mode:           config.ModeRemote,
		Target:         "cluster",
		JSON:           true,
		ConnectTimeout: 10 * time.Second,
		CommandTimeout: 15 * time.Second,
	}, &passJSON, passDeps)
	if err != nil {
		t.Fatalf("expected nil error for PASS doctor --json, got %v", err)
	}
	var decodedPass doctorJSON
	if jerr := json.Unmarshal([]byte(passJSON.String()), &decodedPass); jerr != nil {
		t.Fatalf("invalid PASS JSON: %v\n%s", jerr, passJSON.String())
	}
	if decodedPass.SchemaVersion != 1 || decodedPass.Result != "PASS" {
		t.Fatalf("unexpected PASS doctor JSON: %+v", decodedPass)
	}
	foundSnapOK := false
	for _, c := range decodedPass.Checks {
		if c.Name == "slurm snapshot" && c.Status == "ok" && strings.Contains(c.Detail, "2 jobs, 1 nodes in ") {
			foundSnapOK = true
		}
	}
	if !foundSnapOK {
		t.Fatalf("expected ok slurm snapshot check in JSON, got %+v", decodedPass.Checks)
	}
}
