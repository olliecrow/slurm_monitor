# Security and secret-handling policy

## Core rules
- Never commit secrets, credentials, passwords, tokens, private keys, or confidential internal data.
- Never commit personal email addresses or labelled phone numbers. Use reserved example domains in documentation and GitHub-provided no-reply addresses for Git identities.
- Assume every committed file is public.
- Keep authentication material in SSH config, SSH agent, environment, or local secret stores only.

## SSH and authentication policy
- Supported auth inputs:
  - SSH config alias target
  - `user@host` target
  - optional identity file flag
- Preferred authentication:
  - SSH keys loaded in the local agent or referenced by OpenSSH configuration.
- Unsupported:
  - password passed via CLI flag.

## Logging policy
- Do not log sensitive credential material.
- Transport errors omit executed commands and captured stdout.
- Remote text is stripped of terminal control sequences before display.
- Errors show the last non-empty stderr line. Run `ssh <target>` for full SSH diagnostics.
- SSH targets and error summaries remain visible locally; review them before sharing terminal output.

## Development safeguards
- Do not hardcode hostnames, users, ports, keys, or tokens in committed code.
- Keep local test targets in ignored files or local shell environment.
- Review diffs for accidental secret leakage before commit.
- Repository checks:
  - `.pre-commit-config.yaml` runs `gitleaks` before commits using `.gitleaks.toml`, which extends the default gitleaks rules and default allowlist (such as lockfiles) with repository-specific user-home path rules. `scripts/security/check-sensitive-text.sh` runs across all tracked files, including `go.sum`.
  - Local hooks block personal contact details, user-home path prefixes, and credential-like values in staged files and commit messages.
  - The commit hook requires a GitHub no-reply or reserved example address for Git author and committer metadata.
  - The pre-push hook scans each outbound commit identity, message, and added line for the same patterns.
  - `.github/workflows/ci.yml` applies the same checks to the exact push or pull request range and checks pull request title/body text.
  - Policy self-tests verify allowed examples, personal-data detection, and redaction of detected content.
  - Sensitive-text checks use portable extended `grep` expressions on macOS and Linux.

## Runtime safety
- The monitor never changes Slurm state.
- The command allowlist contains read-only Slurm queries (`squeue` and `scontrol show`) and the shell wrappers needed to run them.
- Client-side scope filters (`--partition`, `--user`) are never interpolated into local or remote shell commands.
- Command output buffers are bounded (`64 MiB` stdout cap, `64 KiB` stderr tail) and stale SSH control masters are reset automatically on transport errors.
- `doctor` rejects overly permissive `--identity-file` modes (requiring `0600` or `0400`).
