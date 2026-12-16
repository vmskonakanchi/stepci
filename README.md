# `stepci` — `gdb` / `pdb` for CI/CD Pipelines

`stepci` runs GitHub Actions workflows locally in Docker with **per-step snapshots, pause-on-fail, interactive breakpoints, live step editing, filesystem/env rollback, and surgical YAML diff export**.

![stepci demo](docs/demo.gif)

## Why `stepci`?

Debugging a broken CI pipeline usually means **edit YAML -> commit -> push -> wait 5 minutes -> fail at step 7 -> repeat**. Even local batch runners execute top-to-bottom and throw away intermediate container state when a step fails.

`stepci` snapshots container state **before every step**. When step 7 breaks, it pauses with the error pinned on screen so you can inspect the container (`shell`), tweak just that step (`edit`), rewind and re-run *only* step 7 (`retry`), and cleanly patch your workflow file (`diff` / `export`).

---

## Install (10 Seconds)

Requires a running Docker daemon.

### 1. One-line `go install` (Go 1.27+)

```bash
go install github.com/vmskonakanchi/stepci/cmd/stepci@latest
```

### 2. Pre-built Binaries (Linux, macOS, Windows)

Download the archive for your OS/architecture from [GitHub Releases](https://github.com/vmskonakanchi/stepci/releases/latest), extract `stepci`, and move it onto your `PATH`.

### 3. Build from Source or Run via Docker

```bash
go build -o stepci ./cmd/stepci
```

```bash
docker build -t stepci .
docker run -it --rm \
  -v /var/run/docker.sock:/var/run/docker.sock \
  -v "$PWD:/workspace" \
  stepci run examples/demo.yml
```

---

## Quickstart

Try the included broken demo workflow ([examples/demo.yml](examples/demo.yml)) right after installing:

```bash
# Auto-selects the job, pauses on the failing step, and pins the error message
stepci run examples/demo.yml
```

Other common flows:

```bash
# Pick a specific job (or omit --job for an interactive job picker)
stepci run .github/workflows/ci.yml --job build

# Set a breakpoint before a step (by name, substring, or 1-based step number)
stepci run .github/workflows/ci.yml --break "Run migrations"

# Override the Docker runner image
stepci run .github/workflows/ci.yml --image golang:1.27-alpine

# Run in CI / non-interactive mode (fail immediately without pausing)
stepci run .github/workflows/ci.yml --no-pause

# Preview resolved image, env, and steps without starting Docker
stepci run .github/workflows/ci.yml --dry-run
```

---

## How It Works & Scope

* **Isolated Workspace Copy-In:** Streams tracked and uncommitted non-ignored files (`.gitignore`-aware) into `/github/workspace` inside the container, so `rollback` reverts failed file mutations without touching your host repo.
* **Per-Step Snapshots:** Uses Docker `ContainerCommit` between steps to capture filesystem, `$GITHUB_ENV`, and `$GITHUB_PATH`.
* **Surgical YAML `diff` & `export`:** Splices only the modified `run:` lines back into your `.yml` file—preserving blank lines, comments, quotes, and custom indentation.
* **Secrets Masking:** Auto-loads `<workspace>/.env` and `<workspace>/.secrets` and masks secret values (`***`) across logs, `why`, and `show`.
* **Intentional v0.1 Scope:** Supports `runs-on`, `container`, `env`, `defaults.run`, `working-directory`, `shell`, `continue-on-error`, `steps[].run`, `actions/checkout`, `$GITHUB_ENV`, `$GITHUB_PATH`, and basic `${{ env.* / secrets.* / github.workspace }}` substitution. (Native `if:` / `$GITHUB_OUTPUT` / `services:` / `matrix` / `skip` are slated for `v0.2.0`—see [ROADMAP.md](ROADMAP.md).)

---

## Debugger Commands

When paused (`stepci [step N: "..."] >`):

| Command | Behavior |
| :--- | :--- |
| `why` | Reprint why the debugger paused (error summary + next actions) |
| `clear` | Clear the terminal and keep the failure/status banner pinned at top |
| `show` | Print current step script, error output, status/exit code, masked `env`, and working directory |
| `shell` | Open an interactive `bash`/`sh` TTY inside the container at the exact step state |
| `edit` | Edit the current step's `run:` script in `$EDITOR` or inline (kept in memory until `export`) |
| `retry` | Roll back to the clean pre-step snapshot and re-run the (edited) step |
| `rollback` | Revert container filesystem and env back to the clean pre-step snapshot |
| `next` (`n`) | Run/commit the current step and pause before the next step |
| `continue` (`c`) | Run/commit the current step and continue until the next breakpoint, failure, or completion |
| `diff` | Show a unified git-style diff of all in-memory step edits |
| `export` | Write working changes back to the workflow YAML file (preserving formatting) |
| `quit` (`q`) | Exit and clean up temporary containers/snapshot images |

### CLI Flags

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

---

## Roadmap & License

* See [ROADMAP.md](ROADMAP.md) for upcoming `v0.2.0` and `v1.0` milestones.
* Licensed under the [MIT License](LICENSE).
