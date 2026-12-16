# `stepci` — Local CI/CD Step-Debugger

`stepci` runs GitHub Actions workflows locally in Docker with **per-step snapshots, interactive breakpoints, pause-on-fail, live step editing, filesystem/env rollback, and lossless YAML diff export**.

## Install / Build

Requires Go 1.22+ and a running Docker daemon.

```bash
go build -o stepci ./cmd/stepci
```

### Run via Docker

```bash
docker build -t stepci .
docker run -it --rm \
  -v /var/run/docker.sock:/var/run/docker.sock \
  -v "$PWD:/workspace" \
  stepci run .github/workflows/ci.yml --job build --pause-on-fail
```

## Quickstart

```bash
# Run a single-job workflow (auto-selects the job and pauses on failure by default)
stepci run .github/workflows/ci.yml

# Run a specific job in a multi-job workflow (or omit --job for an interactive picker)
stepci run .github/workflows/ci.yml --job build

# Disable pause-on-fail (fail immediately like CI)
stepci run .github/workflows/ci.yml --no-pause

# Set an explicit breakpoint before a specific step (name, substring, or 1-based step number)
stepci run .github/workflows/ci.yml --job build --break "Run migrations"

# Preview resolved image, env, and steps without starting Docker
stepci run .github/workflows/ci.yml --job build --dry-run
```

### Flags

| Flag | Description |
| :--- | :--- |
| `--job` | Job ID to execute (auto-selected if 1 job; interactive picker if multiple) |
| `--pause-on-fail` | Pause and open the debugger REPL when any step fails (default `true`) |
| `--no-pause` | Disable pause-on-fail and fail immediately on step error |
| `--ci` | Non-interactive mode (disables pause-on-fail and interactive prompts) |
| `--break` | Pause before a specific step (name, substring, or 1-based index) |
| `--image` | Override the Docker runner image (defaults to `container:` or `ubuntu:24.04` for `ubuntu-latest`) |
| `--workspace` | Local repo path to copy into `/github/workspace` (defaults to `.`) |
| `--env-file` | `.env` file(s) to load (defaults to `<workspace>/.env` if present) |
| `--secret-file` | `.secrets` file(s) to load and mask (`***`) in logs & `show` (defaults to `<workspace>/.secrets` if present) |
| `--keep` | Preserve temporary containers and snapshot images after exit |
| `--dry-run` | Print execution plan without running Docker |

## Debugger Commands

When paused (`stepci [step N: "..."] >`):

| Command | Behavior |
| :--- | :--- |
| `why` | Reprint why the debugger paused (error summary + next actions) |
| `clear` | Clear the terminal and keep the failure/status banner pinned at top |
| `show` | Print current step script, error output, status/exit code, masked `env`, and working directory |
| `shell` | Open an interactive `bash`/`sh` TTY inside the container at the exact step state |
| `edit` | Edit the current step's `run:` script in `$EDITOR` (kept in memory until `export`) |
| `retry` | Roll back to the clean pre-step snapshot and re-run the (edited) step |
| `rollback` | Revert container filesystem and env back to the clean pre-step snapshot |
| `next` (`n`) | Run/commit the current step and pause before the next step |
| `continue` (`c`) | Run/commit the current step and continue until the next breakpoint, failure, or completion |
| `diff` | Show a unified git-style diff of all in-memory step edits |
| `export` | Write working changes back to the workflow YAML file (preserving comments & untouched jobs) |
| `quit` (`q`) | Exit and clean up temporary containers/snapshot images |

## Roadmap

See [ROADMAP.md](ROADMAP.md) for the full feature plan (including `skip`/`if:` support for release stages, common `setup-*` handlers, live `image` switching, GitHub CI/release dry-run checks, and multi-provider support).
