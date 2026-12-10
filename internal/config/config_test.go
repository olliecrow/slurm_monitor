package config

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestParseArgsLocalDefault(t *testing.T) {
	cfg, err := ParseArgs(nil)
	if err != nil {
		t.Fatalf("expected nil error, got %v", err)
	}
	if cfg.Refresh != 5*time.Second {
		t.Fatalf("unexpected default refresh: %v", cfg.Refresh)
	}
	if cfg.Command != CommandMonitor {
		t.Fatalf("expected monitor command, got %s", cfg.Command)
	}
	if cfg.Mode != ModeLocal {
		t.Fatalf("expected local mode, got %s", cfg.Mode)
	}
}

func TestParseArgsRemoteTarget(t *testing.T) {
	cfg, err := ParseArgs([]string{"cluster_alias"})
	if err != nil {
		t.Fatalf("expected nil error, got %v", err)
	}
	if cfg.Mode != ModeRemote {
		t.Fatalf("expected remote mode, got %s", cfg.Mode)
	}
	if cfg.Target != "cluster_alias" {
		t.Fatalf("unexpected target: %q", cfg.Target)
	}
}

func TestParseArgsRemoteUserHostTarget(t *testing.T) {
	cfg, err := ParseArgs([]string{"user@cluster.example.org"})
	if err != nil {
		t.Fatalf("expected nil error, got %v", err)
	}
	if cfg.Mode != ModeRemote {
		t.Fatalf("expected remote mode, got %s", cfg.Mode)
	}
	if cfg.Target != "user@cluster.example.org" {
		t.Fatalf("unexpected target: %q", cfg.Target)
	}
}

func TestParseArgsDoctorCommand(t *testing.T) {
	cfg, err := ParseArgs([]string{"doctor", "cluster_alias"})
	if err != nil {
		t.Fatalf("expected nil error, got %v", err)
	}
	if cfg.Command != CommandDoctor {
		t.Fatalf("expected doctor command, got %s", cfg.Command)
	}
	if cfg.Mode != ModeRemote {
		t.Fatalf("expected remote mode, got %s", cfg.Mode)
	}
	if cfg.Target != "cluster_alias" {
		t.Fatalf("unexpected target: %q", cfg.Target)
	}
}

func TestParseArgsDryRunCommand(t *testing.T) {
	cfg, err := ParseArgs([]string{"dry-run", "--once", "cluster_alias"})
	if err != nil {
		t.Fatalf("expected nil error, got %v", err)
	}
	if cfg.Command != CommandDryRun {
		t.Fatalf("expected dry-run command, got %s", cfg.Command)
	}
	if !cfg.Once {
		t.Fatalf("expected once=true")
	}
}

func TestParseArgsSSHFlagsWithoutTarget(t *testing.T) {
	_, err := ParseArgs([]string{"--ssh-config", "/tmp/x"})
	if err == nil {
		t.Fatalf("expected error")
	}
}

func TestParseArgsRejectExtraPositional(t *testing.T) {
	_, err := ParseArgs([]string{"a", "b"})
	if err == nil {
		t.Fatalf("expected error")
	}
}

func TestParseArgsValidatesPortRange(t *testing.T) {
	if _, err := ParseArgs([]string{"--port", "65535", "cluster_alias"}); err != nil {
		t.Fatalf("expected maximum TCP port to be valid, got %v", err)
	}
	if _, err := ParseArgs([]string{"--port", "65536", "cluster_alias"}); err == nil {
		t.Fatal("expected out-of-range port error")
	}
}

func TestParseArgsHelpRequested(t *testing.T) {
	_, err := ParseArgs([]string{"--help"})
	if err == nil {
		t.Fatalf("expected help error")
	}
	if !errors.Is(err, ErrHelpRequested) {
		t.Fatalf("expected ErrHelpRequested, got %v", err)
	}
}

func TestHelpTextIncludesUsageAndExamples(t *testing.T) {
	text := HelpText()
	required := []string{
		"Usage:",
		"q or Ctrl+C",
		"flags work before or after the target",
		"slurm-monitor [flags] [ssh-target]",
		"slurm-monitor doctor [flags] [ssh-target]",
		"slurm-monitor dry-run [flags] [ssh-target]",
		"slurm-monitor completion [bash|zsh]",
		"Commands:",
		"doctor   Run non-mutating preflight checks and exit.",
		"completion Print shell completion script output and exit.",
		"Behavior:",
		"Authentication:",
		"Examples:",
		"--refresh",
		"--duration",
		"slurm-monitor doctor cluster_alias",
		"slurm-monitor completion bash",
	}
	for _, item := range required {
		if !strings.Contains(text, item) {
			t.Fatalf("help text missing %q", item)
		}
	}
}

func TestHelpExamplesParse(t *testing.T) {
	const commandPrefix = "slurm-monitor "

	inExamples := false
	tested := 0
	for line := range strings.SplitSeq(HelpText(), "\n") {
		if line == "Examples:" {
			inExamples = true
			continue
		}
		if !inExamples {
			continue
		}

		command := strings.TrimSpace(line)
		if !strings.HasPrefix(command, commandPrefix) {
			continue
		}
		args := strings.Fields(strings.TrimPrefix(command, commandPrefix))
		if len(args) > 0 && args[0] == "completion" {
			continue
		}

		tested++
		if _, err := ParseArgs(args); err != nil {
			t.Errorf("help example %q does not parse: %v", command, err)
		}
	}
	if tested == 0 {
		t.Fatal("expected at least one parseable help example")
	}
}

func TestInterspersedFlagsAndTargetValidation(t *testing.T) {
	for _, args := range [][]string{{"host", "--once"}, {"--once", "host"}, {"doctor", "host", "--port", "22"}, {"--", "host"}} {
		if _, err := ParseArgs(args); err != nil {
			t.Errorf("%v: %v", args, err)
		}
	}
	for _, args := range [][]string{{"host", "extra"}, {"--", "-oProxyCommand=x"}, {"host name"}, {"host\x1b"}, {"--", "host", "--once"}} {
		if _, err := ParseArgs(args); err == nil {
			t.Errorf("accepted %v", args)
		}
	}
	home, err := os.UserHomeDir()
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := ParseArgs([]string{"host", "--ssh-config=~/config", "--identity-file", "~/key"})
	if err != nil {
		t.Fatal(err)
	}
	if cfg.SSHConfig != filepath.Join(home, "config") || cfg.IdentityFile != filepath.Join(home, "key") {
		t.Fatal("home paths not resolved")
	}
}

func TestParseArgsRejectsEmptyPositionalTarget(t *testing.T) {
	cases := [][]string{
		{""},
		{"--", ""},
		{"doctor", ""},
		{"dry-run", ""},
		{"--once", ""},
	}
	for _, args := range cases {
		cfg, err := ParseArgs(args)
		if err == nil {
			t.Fatalf("expected error for empty target %q, got mode=%s target=%q", args, cfg.Mode, cfg.Target)
		}
	}
}

func TestParseArgsRejectsControlCharsInSSHPaths(t *testing.T) {
	badPaths := []string{
		"/tmp/cfg\n",
		"/tmp/cfg\r",
		"/tmp/cfg\x1b[31m",
		"/tmp/cfg\x00",
		"/tmp/cfg\x7f",
		"/tmp/cfg\t",
		"~/cfg\n",
		"~/a\x1b/..",
	}
	for _, bad := range badPaths {
		if _, err := ParseArgs([]string{"host", "--ssh-config", bad}); err == nil {
			t.Errorf("expected --ssh-config %q to be rejected", bad)
		}
		if _, err := ParseArgs([]string{"host", "--identity-file", bad}); err == nil {
			t.Errorf("expected --identity-file %q to be rejected", bad)
		}
	}

	cfg, err := ParseArgs([]string{"host", "--ssh-config", "/tmp/my config", "--identity-file", "/tmp/my key"})
	if err != nil {
		t.Fatalf("expected ordinary spaces in SSH paths to be accepted, got %v", err)
	}
	if cfg.SSHConfig != "/tmp/my config" || cfg.IdentityFile != "/tmp/my key" {
		t.Fatalf("unexpected paths: config=%q identity=%q", cfg.SSHConfig, cfg.IdentityFile)
	}
}

func TestParseArgsJSONAndLimitValidation(t *testing.T) {
	valid := []struct {
		args     []string
		wantJSON bool
		wantLim  int
		wantSet  bool
	}{
		{args: []string{"--once", "--json"}, wantJSON: true, wantLim: 0, wantSet: false},
		{args: []string{"--once", "--json", "--limit", "5"}, wantJSON: true, wantLim: 5, wantSet: true},
		{args: []string{"--once", "--json", "--limit=0"}, wantJSON: true, wantLim: 0, wantSet: true},
		{args: []string{"--once", "--limit", "25", "cluster_alias"}, wantJSON: false, wantLim: 25, wantSet: true},
		{args: []string{"doctor", "--json", "cluster_alias"}, wantJSON: true, wantLim: 0, wantSet: false},
		{args: []string{"dry-run", "--once", "--limit", "5"}, wantJSON: false, wantLim: 5, wantSet: true},
	}
	for _, tc := range valid {
		cfg, err := ParseArgs(tc.args)
		if err != nil {
			t.Fatalf("ParseArgs(%v) unexpected error: %v", tc.args, err)
		}
		if cfg.JSON != tc.wantJSON || cfg.Limit != tc.wantLim || cfg.LimitSet != tc.wantSet {
			t.Fatalf("ParseArgs(%v) got json=%t limit=%d limitSet=%t, want %t %d %t",
				tc.args, cfg.JSON, cfg.Limit, cfg.LimitSet, tc.wantJSON, tc.wantLim, tc.wantSet)
		}
	}

	invalid := [][]string{
		{"--json"},
		{"--json", "cluster_alias"},
		{"dry-run", "--json"},
		{"dry-run", "--once", "--json"},
		{"--limit", "5"},
		{"--limit", "0"},
		{"--once", "--limit", "-1"},
		{"doctor", "--limit", "5"},
		{"doctor", "--once", "--limit", "5"},
	}
	for _, args := range invalid {
		if _, err := ParseArgs(args); err == nil {
			t.Errorf("ParseArgs(%v) expected error, got nil", args)
		}
	}
}

func TestParseArgsPartitionAndUserFilters(t *testing.T) {
	cfg, err := ParseArgs([]string{"--partition", " gpu , cpu , gpu ", "--partition", "highmem", "--user", "alice, bob, alice"})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if strings.Join(cfg.Partitions, ",") != "gpu,cpu,highmem" {
		t.Fatalf("unexpected partitions: %v", cfg.Partitions)
	}
	if strings.Join(cfg.Users, ",") != "alice,bob" {
		t.Fatalf("unexpected users: %v", cfg.Users)
	}

	invalid := [][]string{
		{"--partition", ""},
		{"--partition", "gpu,"},
		{"--partition", ",gpu"},
		{"--partition", "gpu, ,cpu"},
		{"--partition", "gpu\n"},
		{"--partition", "gpu\x1b[31m"},
		{"--user", ""},
		{"--user", "alice, "},
		{"--user", "alice\t"},
		{"--user", "alice\x00"},
	}
	for _, args := range invalid {
		if _, err := ParseArgs(args); err == nil {
			t.Errorf("ParseArgs(%v) expected error, got nil", args)
		}
	}
}

func TestParseArgsVersionRequestedAndFlagNames(t *testing.T) {
	if _, err := ParseArgs([]string{"--version"}); !errors.Is(err, ErrVersionRequested) {
		t.Fatalf("expected ErrVersionRequested, got %v", err)
	}
	if _, err := ParseArgs([]string{"doctor", "--version"}); !errors.Is(err, ErrVersionRequested) {
		t.Fatalf("expected ErrVersionRequested for doctor --version, got %v", err)
	}
	names := FlagNames()
	if len(names) == 0 {
		t.Fatal("expected non-empty FlagNames")
	}
	want := []string{"--refresh", "--json", "--limit", "--partition", "--user", "--version"}
	for _, w := range want {
		found := false
		for _, got := range names {
			if got == w {
				found = true
				break
			}
		}
		if !found {
			t.Fatalf("FlagNames() missing %q: %v", w, names)
		}
	}
}

func TestParseArgsMonitorSubcommandAndDurationBounds(t *testing.T) {
	cfg, err := ParseArgs([]string{"monitor", "cluster_alias"})
	if err != nil || cfg.Command != CommandMonitor || cfg.Target != "cluster_alias" {
		t.Fatalf("unexpected monitor subcommand parse: cfg=%+v err=%v", cfg, err)
	}
	badArgs := [][]string{
		{"--refresh", "0s"},
		{"--connect-timeout", "0s"},
		{"--command-timeout", "-1s"},
		{"--duration", "-5s"},
	}
	for _, args := range badArgs {
		if _, err := ParseArgs(args); err == nil {
			t.Errorf("ParseArgs(%v) expected error", args)
		}
	}
}
