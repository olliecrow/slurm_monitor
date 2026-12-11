# slurm_monitor

`slurm_monitor` shows Slurm scheduler activity and queue pressure in a terminal. It runs locally or over SSH and never changes Slurm state.

## What it shows

1. Run locally on a cluster node or remotely over SSH.
2. View queue totals and partition, user, and pending-reason breakdowns.
3. Compare CPU and GPU use, queued demand, and available capacity.
4. Keep CPU-only and GPU job counts separate from CPU-core and GPU totals.
5. Continue monitoring while the tool retries transient SSH or network failures.
6. On large clusters, each clipped table states how many rows it shows and hides.

## Requirements

- Go `1.27.5+`
- POSIX `sh` available on the operator host and remote target environment
- Slurm CLI tools available on target environment (`squeue`, `scontrol`)
- OpenSSH `ssh` available for remote mode
- macOS or Linux on the operator host

## Quick start

Install the latest public version.

```bash
go install github.com/olliecrow/slurm_monitor/cmd/slurm-monitor@latest
```

Or build from a cloned repository.

```bash
go build ./cmd/slurm-monitor
```

Show help or version.

```bash
go run ./cmd/slurm-monitor --help
go run ./cmd/slurm-monitor --version
```

Install shell tab completion.

```bash
# bash
mkdir -p ~/.local/share/bash-completion/completions
go run ./cmd/slurm-monitor completion bash > ~/.local/share/bash-completion/completions/slurm-monitor

# zsh
mkdir -p ~/.zsh/completions
go run ./cmd/slurm-monitor completion zsh > ~/.zsh/completions/_slurm-monitor
```

Run doctor preflight checks (supports `--json` for structured diagnostics).

```bash
go run ./cmd/slurm-monitor doctor
go run ./cmd/slurm-monitor doctor cluster_alias
go run ./cmd/slurm-monitor doctor --json cluster_alias
```

Preview the execution plan without running commands.

```bash
go run ./cmd/slurm-monitor dry-run
go run ./cmd/slurm-monitor dry-run --once cluster_alias
```

Run local mode.

```bash
go run ./cmd/slurm-monitor
```

Run remote mode.

```bash
go run ./cmd/slurm-monitor cluster_alias
go run ./cmd/slurm-monitor user@cluster.example.org
```

Run one-shot collection (text or structured JSON, with optional row limit and client-side scope filters).

```bash
go run ./cmd/slurm-monitor --once cluster_alias
go run ./cmd/slurm-monitor --once --json cluster_alias
go run ./cmd/slurm-monitor --once --limit 25 --partition gpu --user alice cluster_alias
```

`--once` runs a single non-retrying pass honoring `--command-timeout` directly (with no 2-minute cap). In text mode it prints queue job and resource totals, available CPU and GPU capacity, and up to 10 rows (customizable with `--limit N`, `0` = unlimited) from each sorted partition, user, pending-reason, and grouped-job list. With `--json` it emits schema v1 JSON containing all rows by default (or capped with `shown`/`total` when `--limit N` is set). Queue counts include each array task. The job list groups tasks only when root job, user, partition, state, and pending reason match.

## Keys

All TUI keys are strictly read-only:

- `q` or `Ctrl+C`: quit and restore the terminal
- `r`: trigger an immediate refresh poll
- `p` or `Space`: pause or resume display updates (buffering newer snapshots until unpaused)
- `c`: toggle compact / expanded layout
- `?` / `Esc`: toggle or close the help and status legend overlay

## Common options

Flags work before or after the target. SSH path flags expand `~/`.

- `--refresh <duration>`, default `5s`
- `--connect-timeout <duration>`, default `10s`
- `--command-timeout <duration>`, default `15s`
- `--ssh-config <path>`
- `--identity-file <path>`
- `--port <int>`
- `--partition <list>` comma-separated client-side partition filter (never interpolated into remote commands)
- `--user <list>` comma-separated client-side user filter (never interpolated into remote commands)
- `--compact`
- `--no-color`
- `--once` single-shot snapshot collection (fails fast without startup retries)
- `--json` emit structured JSON output (supported with `--once` and `doctor`)
- `--limit <int>` maximum rows per section in `--once` output (`0` = unlimited; default `10` for text, unlimited for JSON)
- `--duration <duration>` cleanly stops the monitor at its deadline, including during transient startup retries
- `--version` print build version information and exit

## Limitations

- The monitor cannot cancel, requeue, hold, release, or submit jobs.
- Remote mode requires working OpenSSH access and remote Slurm command availability.
- Large clusters use capped tables that state how many rows are hidden.
- Totals reflect what your Slurm account can see. `PrivateData` or hidden partitions reduce them.

## Repository security checks

- `gitleaks` runs in local pre-commit hooks and in GitHub Actions.
- Staged files and commit messages are blocked if they contain personal contact details, user-home path prefixes, or credential-like values.
- Commits must use a GitHub no-reply or reserved example address for author and committer metadata.
- Outbound pushes are blocked locally when new identities, messages, or added lines violate the same policy.
- Pull request titles and descriptions are checked in CI.

Install [pre-commit](https://pre-commit.com/#install), then set up the repository hooks.

```bash
pre-commit install
```

Run all configured hooks manually.

```bash
pre-commit run --all-files
```

Run the Go development checks.

```bash
gofmt -l .
go mod verify
go test ./...
go test -race ./...
go vet ./...
```

## Runtime stack

- [Bubble Tea](https://github.com/charmbracelet/bubbletea) for the TUI runtime
- [Lip Gloss](https://github.com/charmbracelet/lipgloss) for styling and layout
- OpenSSH `ssh` for remote transport and SSH config support

## Canonical docs

- [docs/README.md](docs/README.md): entrypoint index for repository-maintainer docs
- [docs/spec.md](docs/spec.md): product and runtime behavior
- [docs/architecture.md](docs/architecture.md): system design and resilience model
- [docs/decisions.md](docs/decisions.md): durable rationale and decision records
- [docs/security.md](docs/security.md): secrets, auth, and logging policy
