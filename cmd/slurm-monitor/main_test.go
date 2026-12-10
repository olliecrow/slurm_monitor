package main

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime/debug"
	"strings"
	"testing"

	"github.com/olliecrow/slurm_monitor/internal/config"
)

func TestCompletionHelpTextIncludesUsage(t *testing.T) {
	help := completionHelpText()
	for _, want := range []string{
		"slurm-monitor completion",
		"Usage:",
		"mkdir -p ~/.local/share/bash-completion/completions",
		"slurm-monitor completion [bash|zsh]",
	} {
		if !strings.Contains(help, want) {
			t.Fatalf("completion help missing %q", want)
		}
	}
}

func TestCompletionScriptSupportsBashAndZsh(t *testing.T) {
	bashScript, err := completionScript("bash")
	if err != nil {
		t.Fatalf("unexpected bash error: %v", err)
	}
	if !strings.Contains(bashScript, "complete -F _slurm_monitor_completion slurm-monitor") {
		t.Fatalf("expected bash completion directive, got:\n%s", bashScript)
	}
	if !strings.Contains(bashScript, "compgen -f") || !strings.Contains(bashScript, "_slurm_monitor_ssh_hosts") {
		t.Fatalf("expected file and SSH host completion in bash script, got:\n%s", bashScript)
	}

	zshScript, err := completionScript("zsh")
	if err != nil {
		t.Fatalf("unexpected zsh error: %v", err)
	}
	if !strings.Contains(zshScript, "#compdef slurm-monitor") {
		t.Fatalf("expected zsh completion header, got:\n%s", zshScript)
	}
	if !strings.Contains(zshScript, "_files") || !strings.Contains(zshScript, "_ssh_hosts") {
		t.Fatalf("expected _files and _ssh_hosts in zsh script, got:\n%s", zshScript)
	}
}

func TestCompletionScriptRejectsUnsupportedShell(t *testing.T) {
	_, err := completionScript("fish")
	if err == nil {
		t.Fatalf("expected unsupported shell error")
	}
	if !strings.Contains(err.Error(), "unsupported shell") {
		t.Fatalf("expected unsupported shell error, got %v", err)
	}
}

func TestCompletionScriptsDoNotAdvertiseUnsupportedHelpCommand(t *testing.T) {
	for _, shell := range []string{"bash", "zsh"} {
		script, err := completionScript(shell)
		if err != nil {
			t.Fatalf("completionScript(%q): %v", shell, err)
		}
		if strings.Contains(script, "help:") || strings.Contains(script, " monitor help") {
			t.Fatalf("%s completion advertises unsupported help command:\n%s", shell, script)
		}
	}
}

func TestFlagParityAcrossConfigHelpAndCompletions(t *testing.T) {
	help := config.HelpText()
	bashScript, err := completionScript("bash")
	if err != nil {
		t.Fatal(err)
	}
	zshScript, err := completionScript("zsh")
	if err != nil {
		t.Fatal(err)
	}

	for _, flag := range config.FlagNames() {
		shortFlag := "-" + strings.TrimPrefix(flag, "--")
		if !strings.Contains(help, shortFlag) {
			t.Errorf("HelpText() missing flag %q (%s)", flag, shortFlag)
		}
		if !strings.Contains(bashScript, flag) {
			t.Errorf("bash completion missing flag %q", flag)
		}
		if !strings.Contains(zshScript, flag) {
			t.Errorf("zsh completion missing flag %q", flag)
		}
	}
	for _, extra := range []string{"--help", "-h", "--version"} {
		if !strings.Contains(bashScript, extra) {
			t.Errorf("bash completion missing %q", extra)
		}
		if !strings.Contains(zshScript, extra) {
			t.Errorf("zsh completion missing %q", extra)
		}
	}
}

func TestBashCompletesFlagsAtAnyPosition(t *testing.T) {
	script, err := completionScript("bash")
	if err != nil {
		t.Fatal(err)
	}
	for _, position := range []int{1, 2, 3} {
		setup := fmt.Sprintf("\n_init_completion() { cur=--re; prev=; cword=%d; words=(slurm-monitor host --re); }\n_slurm_monitor_completion\nprintf '%%s\\n' \"${COMPREPLY[@]}\"\n", position)
		cmd := exec.Command("bash")
		cmd.Stdin = strings.NewReader(script + setup)
		out, err := cmd.CombinedOutput()
		if err != nil || strings.TrimSpace(string(out)) != "--refresh" {
			t.Fatalf("position %d: %q, %v", position, out, err)
		}
	}
}

func TestBashCompletionPortableFallbackFilesAndSSHHosts(t *testing.T) {
	script, err := completionScript("bash")
	if err != nil {
		t.Fatal(err)
	}

	// 1. Portable fallback when _init_completion is not defined.
	fallbackTest := `
unset -f _init_completion 2>/dev/null || true
COMP_WORDS=(slurm-monitor --par)
COMP_CWORD=1
_slurm_monitor_completion
printf '%s\n' "${COMPREPLY[@]}"
`
	cmd := exec.Command("bash")
	cmd.Stdin = strings.NewReader(script + fallbackTest)
	out, err := cmd.CombinedOutput()
	if err != nil || strings.TrimSpace(string(out)) != "--partition" {
		t.Fatalf("portable fallback failed: out=%q err=%v", out, err)
	}

	// 2. File completion for --ssh-config and --identity-file.
	dir := t.TempDir()
	keyPath := filepath.Join(dir, "cluster_key")
	if err := os.WriteFile(keyPath, []byte("dummy"), 0o600); err != nil {
		t.Fatal(err)
	}
	fileTest := fmt.Sprintf(`
unset -f _init_completion 2>/dev/null || true
COMP_WORDS=(slurm-monitor --identity-file %q)
COMP_CWORD=2
_slurm_monitor_completion
printf '%%s\n' "${COMPREPLY[@]}"
`, filepath.Join(dir, "cluster_"))
	cmd = exec.Command("bash")
	cmd.Stdin = strings.NewReader(script + fileTest)
	out, err = cmd.CombinedOutput()
	if err != nil || strings.TrimSpace(string(out)) != keyPath {
		t.Fatalf("file completion failed: out=%q want=%q err=%v", strings.TrimSpace(string(out)), keyPath, err)
	}

	// 3. SSH host completion from ~/.ssh/config (ignoring wildcards).
	fakeHome := t.TempDir()
	sshDir := filepath.Join(fakeHome, ".ssh")
	if err := os.MkdirAll(sshDir, 0o700); err != nil {
		t.Fatal(err)
	}
	sshCfg := "Host alpha-cluster beta-cluster *\n  User test\nHost !excluded ?wild\n"
	if err := os.WriteFile(filepath.Join(sshDir, "config"), []byte(sshCfg), 0o600); err != nil {
		t.Fatal(err)
	}
	hostTest := `
unset -f _init_completion 2>/dev/null || true
COMP_WORDS=(slurm-monitor doctor alpha)
COMP_CWORD=2
_slurm_monitor_completion
printf '%s\n' "${COMPREPLY[@]}"
`
	cmd = exec.Command("bash")
	cmd.Env = append(os.Environ(), "HOME="+fakeHome)
	cmd.Stdin = strings.NewReader(script + hostTest)
	out, err = cmd.CombinedOutput()
	if err != nil || strings.TrimSpace(string(out)) != "alpha-cluster" {
		t.Fatalf("SSH host completion failed: out=%q err=%v", strings.TrimSpace(string(out)), err)
	}
}

func TestRunCompletionExitCodes(t *testing.T) {
	var stdout, stderr bytes.Buffer
	if code := runCompletion(nil, &stdout, &stderr); code != 0 || !strings.Contains(stdout.String(), "complete -F") {
		t.Fatalf("default completion failed: code=%d stdout=%q stderr=%q", code, stdout.String(), stderr.String())
	}

	stdout.Reset()
	stderr.Reset()
	if code := runCompletion([]string{"zsh"}, &stdout, &stderr); code != 0 || !strings.Contains(stdout.String(), "#compdef slurm-monitor") {
		t.Fatalf("zsh completion failed: code=%d stdout=%q stderr=%q", code, stdout.String(), stderr.String())
	}

	stdout.Reset()
	stderr.Reset()
	if code := runCompletion([]string{"--help"}, &stdout, &stderr); code != 0 || !strings.Contains(stdout.String(), "Usage:") {
		t.Fatalf("completion --help failed: code=%d stdout=%q", code, stdout.String())
	}

	stdout.Reset()
	stderr.Reset()
	if code := runCompletion([]string{"bash", "extra"}, &stdout, &stderr); code != 2 || !strings.Contains(stderr.String(), "argument error") {
		t.Fatalf("expected exit 2 on extra arg: code=%d stderr=%q", code, stderr.String())
	}

	stdout.Reset()
	stderr.Reset()
	if code := runCompletion([]string{"fish"}, &stdout, &stderr); code != 2 || !strings.Contains(stderr.String(), "unsupported shell") {
		t.Fatalf("expected exit 2 on unsupported shell: code=%d stderr=%q", code, stderr.String())
	}
}

func TestVersionStringFormatting(t *testing.T) {
	if got := versionString(func() (*debug.BuildInfo, bool) { return nil, false }); got != "slurm-monitor dev" {
		t.Fatalf("expected dev fallback, got %q", got)
	}
	if got := versionString(func() (*debug.BuildInfo, bool) {
		return &debug.BuildInfo{Main: debug.Module{Version: "v1.2.3"}}, true
	}); got != "slurm-monitor v1.2.3" {
		t.Fatalf("expected tagged version, got %q", got)
	}
	if got := versionString(func() (*debug.BuildInfo, bool) {
		return &debug.BuildInfo{
			Main: debug.Module{Version: "(devel)"},
			Settings: []debug.BuildSetting{
				{Key: "vcs.revision", Value: "abcdef1234567890"},
				{Key: "vcs.modified", Value: "true"},
			},
		}, true
	}); got != "slurm-monitor dev (abcdef123456-dirty)" {
		t.Fatalf("expected vcs dev version, got %q", got)
	}
}

func TestRunCLIExitCodes(t *testing.T) {
	noopApp := func(config.Config) error { return nil }

	var stdout, stderr bytes.Buffer
	if code := run([]string{"--version"}, &stdout, &stderr, noopApp); code != 0 || !strings.HasPrefix(stdout.String(), "slurm-monitor ") {
		t.Fatalf("--version failed: code=%d out=%q err=%q", code, stdout.String(), stderr.String())
	}

	stdout.Reset()
	stderr.Reset()
	if code := run([]string{"--help"}, &stdout, &stderr, noopApp); code != 0 || !strings.Contains(stdout.String(), "Usage:") {
		t.Fatalf("--help failed: code=%d out=%q", code, stdout.String())
	}

	stdout.Reset()
	stderr.Reset()
	if code := run([]string{"--unknown-flag"}, &stdout, &stderr, noopApp); code != 2 || !strings.Contains(stderr.String(), "argument error") {
		t.Fatalf("invalid flag expected exit 2: code=%d err=%q", code, stderr.String())
	}

	stdout.Reset()
	stderr.Reset()
	if code := run([]string{"dry-run"}, &stdout, &stderr, func(config.Config) error { return errors.New("boom") }); code != 1 || !strings.Contains(stderr.String(), "boom") {
		t.Fatalf("app error expected exit 1: code=%d err=%q", code, stderr.String())
	}

	stdout.Reset()
	stderr.Reset()
	if code := run([]string{"completion", "bash"}, &stdout, &stderr, noopApp); code != 0 || !strings.Contains(stdout.String(), "_slurm_monitor_completion") {
		t.Fatalf("completion dispatch failed: code=%d out=%q", code, stdout.String())
	}
}
