package main

import (
	"errors"
	"fmt"
	"io"
	"os"
	"runtime/debug"
	"slices"
	"strings"

	"github.com/olliecrow/slurm_monitor/internal/app"
	"github.com/olliecrow/slurm_monitor/internal/config"
)

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr, app.Run))
}

func run(args []string, stdout, stderr io.Writer, runApp func(config.Config) error) int {
	if len(args) > 0 && strings.TrimSpace(args[0]) == "completion" {
		return runCompletion(args[1:], stdout, stderr)
	}

	cfg, err := config.ParseArgs(args)
	if err != nil {
		if errors.Is(err, config.ErrHelpRequested) {
			fmt.Fprint(stdout, config.HelpText())
			return 0
		}
		if errors.Is(err, config.ErrVersionRequested) {
			fmt.Fprintln(stdout, versionString(debug.ReadBuildInfo))
			return 0
		}
		fmt.Fprintf(stderr, "argument error: %v\n", err)
		fmt.Fprintln(stderr, "run 'slurm-monitor --help' for usage details")
		return 2
	}

	if err := runApp(cfg); err != nil {
		fmt.Fprintf(stderr, "slurm-monitor error: %v\n", err)
		return 1
	}
	return 0
}

func versionString(readBuildInfo func() (*debug.BuildInfo, bool)) string {
	if readBuildInfo == nil {
		return "slurm-monitor dev"
	}
	info, ok := readBuildInfo()
	if !ok || info == nil {
		return "slurm-monitor dev"
	}
	if v := strings.TrimSpace(info.Main.Version); v != "" && v != "(devel)" {
		return "slurm-monitor " + v
	}
	var rev string
	var dirty bool
	for _, setting := range info.Settings {
		switch setting.Key {
		case "vcs.revision":
			rev = strings.TrimSpace(setting.Value)
		case "vcs.modified":
			dirty = setting.Value == "true"
		}
	}
	if rev != "" {
		if len(rev) > 12 {
			rev = rev[:12]
		}
		if dirty {
			return "slurm-monitor dev (" + rev + "-dirty)"
		}
		return "slurm-monitor dev (" + rev + ")"
	}
	return "slurm-monitor dev"
}

func runCompletion(args []string, stdout, stderr io.Writer) int {
	if len(args) >= 1 && isHelpArg(args[0]) {
		fmt.Fprint(stdout, completionHelpText())
		return 0
	}
	if len(args) > 1 {
		fmt.Fprintln(stderr, "argument error: completion accepts zero or one shell argument (bash or zsh)")
		return 2
	}
	shell := "bash"
	if len(args) == 1 {
		shell = strings.ToLower(strings.TrimSpace(args[0]))
	}
	script, err := completionScript(shell)
	if err != nil {
		fmt.Fprintf(stderr, "argument error: %v\n", err)
		return 2
	}
	fmt.Fprint(stdout, script)
	return 0
}

func isHelpArg(arg string) bool {
	return arg == "-h" || arg == "--help" || arg == "help"
}

func completionHelpText() string {
	return `slurm-monitor completion

Print shell completion script output for slurm-monitor.

Usage:
  slurm-monitor completion [bash|zsh]

Examples:
  mkdir -p ~/.local/share/bash-completion/completions
  slurm-monitor completion bash > ~/.local/share/bash-completion/completions/slurm-monitor
  mkdir -p ~/.zsh/completions
  slurm-monitor completion zsh > ~/.zsh/completions/_slurm-monitor
`
}

func completionFlagList() []string {
	flags := config.FlagNames()
	for _, extra := range []string{"--help", "-h", "--version"} {
		if !slices.Contains(flags, extra) {
			flags = append(flags, extra)
		}
	}
	return flags
}

func completionScript(shell string) (string, error) {
	flags := strings.Join(completionFlagList(), " ")
	switch shell {
	case "bash":
		return strings.ReplaceAll(`# bash completion for slurm-monitor
_slurm_monitor_ssh_hosts() {
  local cfg="${HOME}/.ssh/config"
  [[ -r "${cfg}" ]] || return 0
  awk '
    tolower($1) == "host" {
      for (i = 2; i <= NF; i++) {
        if ($i ~ /^#/) break
        if ($i !~ /[*?!]/) print $i
      }
    }
  ' "${cfg}" 2>/dev/null
}

_slurm_monitor_completion() {
  local cur prev words cword
  if declare -F _init_completion >/dev/null 2>&1; then
    _init_completion || return
  else
    COMPREPLY=()
    cur="${COMP_WORDS[COMP_CWORD]}"
    prev=""
    if (( COMP_CWORD > 0 )); then
      prev="${COMP_WORDS[COMP_CWORD-1]}"
    fi
    words=("${COMP_WORDS[@]}")
    cword=${COMP_CWORD}
  fi
  local commands="doctor dry-run completion monitor"
  case "${prev}" in
    --ssh-config|--identity-file)
      COMPREPLY=( $(compgen -f -- "${cur}") )
      return
      ;;
  esac
  if [[ ${cur} == -* ]]; then
    COMPREPLY=( $(compgen -W "__FLAGS__" -- "${cur}") )
    return
  fi
  if [[ ${cword} -eq 1 ]]; then
    local hosts
    hosts="$(_slurm_monitor_ssh_hosts)"
    COMPREPLY=( $(compgen -W "${commands} ${hosts}" -- "${cur}") )
    return
  fi
  case "${words[1]}" in
    completion)
      COMPREPLY=( $(compgen -W "bash zsh" -- "${cur}") )
      ;;
    doctor|dry-run|monitor)
      local hosts
      hosts="$(_slurm_monitor_ssh_hosts)"
      COMPREPLY=( $(compgen -W "${hosts}" -- "${cur}") )
      ;;
    *)
      COMPREPLY=( $(compgen -W "${commands}" -- "${cur}") )
      ;;
  esac
}
complete -F _slurm_monitor_completion slurm-monitor
`, "__FLAGS__", flags), nil
	case "zsh":
		return strings.ReplaceAll(`#compdef slurm-monitor
_slurm_monitor() {
  local -a commands
  commands=(
    'monitor:start live monitoring (default)'
    'doctor:run non-mutating preflight checks'
    'dry-run:print planned execution order'
    'completion:print shell completion script'
  )
  if (( CURRENT > 2 )); then
    case "${words[CURRENT-1]}" in
      --ssh-config|--identity-file)
        _files
        return
        ;;
    esac
  fi
  if [[ ${words[CURRENT]} == -* ]]; then
    _values 'flag' __FLAGS__
    return
  fi
  if (( CURRENT == 2 )); then
    _describe 'command' commands
    _ssh_hosts
    return
  fi
  case "${words[2]}" in
    completion)
      _values 'shell' bash zsh
      ;;
    doctor|dry-run|monitor)
      _ssh_hosts
      ;;
    *)
      _message 'optional ssh target'
      ;;
  esac
}
_slurm_monitor "$@"
`, "__FLAGS__", flags), nil
	default:
		return "", fmt.Errorf("unsupported shell %q (expected bash or zsh)", shell)
	}
}
