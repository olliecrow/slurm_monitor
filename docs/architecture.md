# Architecture

## High-level design

`slurm_monitor` has five runtime layers:

1. CLI/bootstrap
2. transport
3. collectors
4. domain model and aggregation
5. TUI renderer and interaction loop

```text
CLI -> Mode Resolver -> Transport -> Slurm Collectors -> Snapshot Model -> TUI ViewModel -> Render
                             ^                |
                             |                v
                     Reconnect Controller <- Errors/Timeouts
```

## Components

### 1) CLI/bootstrap
The CLI layer:

- parse flags and target (including `--once`, `--json`, `--limit`, `--partition`, `--user`, and `--version`)
- provide contextual help/usage output (`-h`/`--help`) and dynamically derived shell completions (`completion [bash|zsh]`)
- choose local vs remote mode
- run capability checks (`squeue`, `scontrol`) — single-shot for `--once`, jittered backoff for live monitor mode
- initialize TUI and background pollers with immediate-refresh signaling (`RefreshCh`)

### 2) Transport abstraction
The transport interface is:

- `Run(ctx, cmd) -> stdout/stderr/error`

Two implementations satisfy it:

- `LocalTransport`: executes commands directly.
- `SSHTransport`: executes via system `ssh`.

`SSHTransport`:

- supports alias and `user@host` targets
- supports custom ssh config and identity file flags
- control sockets use a short per-user directory name, owned by the user with mode 0700; unsafe directories and paths over the 104-byte socket limit disable tool-managed multiplexing
- applies connect timeout and command timeout; a local timeout kills the command process group, and SSH inherited output pipes close within 2 seconds after cancellation
- bounds captured output memory (`64 MiB` stdout cap, `64 KiB` ring-buffered stderr tail) so runaway output cannot exhaust host memory
- classifies failures into retryable vs fatal
- uses OpenSSH connection multiplexing (`ControlMaster` and `ControlPersist`) to reduce poll latency and automatically resets stale control masters (`ssh -O exit`) on transport/control-socket errors
- uses `ServerAlive*` and `TCPKeepAlive` to detect broken connections and `ConnectionAttempts` to retry connection setup
- uses POSIX `sh -lc` on the target rather than assuming `bash`.

### 3) Collector pipeline
Collectors build these typed parts of a `Snapshot`:

- `QueueSummary`
- `AvailableResources`
- `[]PartitionSummary`
- `[]UserSummary`
- `[]PendingReasonSummary`
- `[]JobSummary`

Each poll:

- one combined read-only `scontrol show nodes --oneliner` and `squeue -r` command per poll tick, reading node state/capacity, `NumCPUs` for CPU totals, `tres-alloc` for GPU totals, and pending reasons (normalized for CRLF)
- ignores login-profile output before the collector begin marker
- applies optional `--partition` and `--user` `ScopeFilter` strictly client-side (never interpolating user flags into remote shell commands)
- at most four cached `scontrol show job -o` fallback probes per tick executed as one batched shell loop within a single command-timeout budget, only for matching pending rows that omit GPU TRES details, with per-root cooldowns to prevent starvation
- parsers accept missing optional metrics
- parse errors identify the row and failed field

### 4) Snapshot aggregation
Snapshot aggregation:

- compute queue totals, resource demand, and current cluster availability
- track freshness timestamps
- aggregate queue, partition, and user job splits and CPU/GPU resources in running and pending states
- aggregate pending reasons by affected task and CPU/GPU demand
- group matching array tasks by root job, user, partition, state, and pending reason so the `--once` job list has one row per group

### 5) TUI runtime
The TUI runtime (split across `model.go`, `layout.go`, `tables.go`, and `format.go`):

- stores the latest snapshot (pre-sorted once on receipt), connection state, consecutive failure count, error text, staleness age, and pause buffer (`pendingSnapshot`)
- selects a layout for the current terminal size and computes grid column widths once per frame
- allocates section rows from the terminal height in round-robin order and emits the viewport clip marker on extreme tiny terminals
- handles strictly read-only view controls (`r` immediate refresh via `RefreshCh`, `p`/`Space` pause/resume, `c` compact toggle, `?`/`Esc` help overlay, `q`/`Ctrl+C` quit)
- updates the clock and status once per second, independently of Slurm polling

The runtime uses:

- `bubbletea` for event loop and rendering
- `lipgloss` for table and status styling

## Remote resilience model

### Connection state machine
States:

- `Connected`
- `Disconnected`
- `Reconnecting`
- `DisconnectedRecovering`

Transitions:

- poll success -> `Connected`
- non-retryable failure -> `Disconnected`
- retryable transport failure -> `Reconnecting`
- repeated failure above threshold -> `DisconnectedRecovering`
- next success from recovery states -> `Connected`

Behavior:

- keep last known snapshot visible during non-connected states
- show the error and age since the last successful update
- continue retry loop only for retryable failures
- stop retrying after permanent configuration/auth/parser-contract failures and leave the UI disconnected until quit

### Retry policy

Slurm controller, communication, and standby failures, and temporary DNS failures, are transient. Permanent authentication, host-key, configuration, and socket-path failures are not. After a successful poll, all hostname-resolution failures retry with backoff.
- bounded exponential backoff with jitter
- immediate short retry on first failure
- cap the retry delay
- reset backoff after a successful poll

### Capability detection
- startup probe checks required commands in selected context
- startup probe uses `sh -lc` in both local and remote modes.
- startup probe retries transient transport failures with jittered exponential backoff in live monitor mode (single-shot fail-fast for `--once`); missing-command and permanent SSH/config/shell failures remain fatal.
- `doctor` runs a single non-mutating probe pass (including identity-file permission checks, timeout ratio warnings, and one bounded snapshot smoke check) and reports text or `--json` pass/fail without entering the monitor loop.
- `dry-run` prints planned stages and executes no transport commands.

## Data collection strategy

### Command plan
The collector runs these read-only Slurm queries:

- available CPU/GPU capacity from deduplicated `scontrol show nodes --oneliner` rows; count unallocated capacity only on schedulable `IDLE` or `MIXED` nodes without blocking flags
- queue job counts, resource totals, and pending reasons from `squeue -h -r -O ... NumCPUs ... tres-alloc ... Reason ...` so job arrays are counted at task granularity, CPU totals come from `NumCPUs`, and GPU totals come from `tres-alloc`
- batched `scontrol show job -o` fallback probes (at most 4 roots per tick) only when pending rows omit GPU TRES details

Optional metrics:
- pending GPU demand can require the bounded job-detail fallback when a cluster omits TRES data from pending `squeue` rows.
- node GPU capacity uses `CfgTRES` and `AllocTRES`, with `Gres` and `GresUsed` as compatibility fallbacks.

## Rendering layout

All terminals:

- top: connection header + last update/staleness
- middle: a content-height frame with equal left and right padding
- dashboard order: queue activity and available capacity, partitions, users, then pending reasons
- use the stabilized terminal width without an extra right margin
- allocate detail rows to active sections in round-robin order
- replace available separator rows with horizontal rules connected to the outer frame

Compact terminals:

- keep the same section order and use self-describing rows without table headers
- spend saved header space on additional visible data rows

Short wide terminals:

- retain queue-wide CPU-core and GPU in-use, requested, and available totals in the summary when the available height cannot fit the full partition grid

## Error model
- fatal startup errors:
  - missing Slurm commands in target context
  - invalid CLI argument combinations
  - permanent SSH/auth/configuration/shell-contract failures
- non-fatal startup errors:
  - transient SSH, network, and timeout failures during capability probing; the retry loop continues
- non-fatal runtime errors:
  - SSH timeout/drop
  - transient command failures
- parser errors:
  - shown on the header's error line and treated as non-retryable so the operator sees a disconnected terminal instead of an infinite retry loop

## Security model
- no credential persistence
- no password flags
- rely on SSH agents, keys, and configuration
- omit executed commands and captured stdout from transport errors
- treat locally displayed SSH targets and stderr as potentially sensitive when sharing diagnostics
