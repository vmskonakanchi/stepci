# `stepci` — `gdb` / `pdb` for CI/CD Pipelines

Stop wasting 30–60 minutes per CI bug in an **`edit YAML -> commit -> push -> wait 5 minutes -> fail at step 7 -> repeat`** loop.

`stepci` runs GitHub Actions workflows locally in Docker with **per-step snapshots, pause-on-fail, interactive breakpoints, live step editing, filesystem/env rollback, and surgical YAML diff export**.

![stepci demo](docs/demo.gif)

---

## Install (requires Docker)
### 1. Pre-built Binary (Linux, macOS, Windows)
**One-line install, Linux, macOS, and WSL:** detects your OS and CPU, verifies the SHA256 checksum, and installs to `~/.local/bin` (no `sudo`).
```bash
curl -fsSL https://raw.githubusercontent.com/vmskonakanchi/stepci/main/install.sh | sh
```
Set `STEPCI_VERSION=v0.2.0` to pin a release or `STEPCI_INSTALL_DIR=/usr/local/bin` to change the location.

**One-line install, Windows (PowerShell):** verifies the checksum, installs to `%LOCALAPPDATA%\stepci\bin` (no admin rights), and adds it to your user `PATH`. Open a new terminal afterwards.
```powershell
irm https://raw.githubusercontent.com/vmskonakanchi/stepci/main/install.ps1 | iex
```
`STEPCI_VERSION`, `STEPCI_INSTALL_DIR`, and `STEPCI_NO_MODIFY_PATH=1` work here too. Read the scripts first if you prefer: [install.sh](install.sh), [install.ps1](install.ps1).

**Manual download:** get the build for your platform from [GitHub Releases](https://github.com/vmskonakanchi/stepci/releases/latest). Each release also publishes a `checksums.txt` (SHA256).
```bash
# Linux / macOS: pick linux or darwin, and amd64 or arm64
OS=linux ARCH=amd64
curl -fsSL "https://github.com/vmskonakanchi/stepci/releases/latest/download/stepci_${OS}_${ARCH}.tar.gz" | tar -xz stepci
sudo mv stepci /usr/local/bin/
stepci --version
```
On Windows, download `stepci_windows_amd64.zip` from the releases page, extract `stepci.exe`, and add its folder to your `PATH`.
### 2. `go install` (Go 1.27+)
```bash
go install github.com/vmskonakanchi/stepci/cmd/stepci@latest
```
### 3. Docker
```bash
docker build -t stepci .
docker run -it --rm \
  -v /var/run/docker.sock:/var/run/docker.sock \
  -v "$PWD:/workspace" \
  stepci run examples/demo.yml
```
### 4. Install the Coding Agent Skill

Teach AI coding agents (Claude Code, Codex, Cursor, Gemini, Antigravity, etc.) how to debug workflows with `stepci`:

```bash
npx skills add vmskonakanchi/stepci
```

---

## Supported Workflow Features
* **Job and step keys:** `runs-on`, `container`, `env`, `defaults.run`, `working-directory`, `shell`, `continue-on-error`, `id`, `if`, and `run`.
* **Actions:** `actions/checkout` is built in. Other `uses:` actions fail the step.
* **Command files:** `$GITHUB_ENV`, `$GITHUB_PATH`, and `$GITHUB_OUTPUT` (`key=value` and `key<<DELIM` multiline).
* **Expressions:** `${{ env.* }}`, `${{ secrets.* }}`, `${{ github.workspace }}`, and `${{ steps.<id>.outputs.<key> }}` in `run`, `env`, and `working-directory`.
* **Conditions (`if:`):** `success()`, `failure()`, `always()`, `cancelled()`, `!`, `==`, `!=`, `&&`, `||`, parentheses, string/boolean/number/`null` literals, and `env.*`, `steps.<id>.outputs.*`, `steps.<id>.outcome`, `steps.<id>.conclusion`. A step with no status function in its `if:` runs only while the job is passing, as on GitHub. A skipped step prints `[skip] <name> — if: <expr> evaluated to false` and is not snapshotted.
### Not supported yet
See [ROADMAP.md](ROADMAP.md) for what is planned.
* **Multi-job orchestration:** `needs:`, `strategy.matrix`, and `services:` sidecar containers.
* **Other `if:` features:** functions such as `contains()` and `startsWith()`, and the `github`, `secrets`, and `matrix` contexts. A function that is not supported is rejected before any container starts. An unsupported context evaluates to `null`.
* **Marketplace `uses:` actions:** third-party actions (such as `actions/setup-go` or `actions/setup-java`) fail instead of being emulated. Pass `--image` with your toolchain when debugging those workflows.
* **Non-Linux runners:** `macos-*` and `windows-*` runners are rejected (`runs-on: self-hosted` falls back to `ubuntu:24.04`).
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

# Run in CI / non-interactive mode (fail immediately without pausing or prompting)
stepci run .github/workflows/ci.yml --ci

# Preview resolved image, env, and steps without starting Docker
stepci run .github/workflows/ci.yml --dry-run
```

---

## How It Works

* **Isolated Workspace Copy-In:** Streams tracked and uncommitted non-ignored files (`.gitignore`-aware) into `/github/workspace` inside the container, so `rollback` reverts failed file mutations without touching your host repo.
* **Per-Step Snapshots:** Uses Docker `ContainerCommit` between steps to capture filesystem, `$GITHUB_ENV`, and `$GITHUB_PATH`.
* **Surgical YAML `diff` & `export`:** Splices only the modified `run:` lines back into your `.yml` file—preserving blank lines, comments, quotes, and custom indentation.
* **Secrets Masking:** Auto-loads `<workspace>/.env` and `<workspace>/.secrets` and masks secret values (`***`) across logs, `why`, and `show`.

---

## Debugger Commands

When paused (`stepci [step N: "..."] >`):

| Command | Behavior |
| :--- | :--- |
| `why` | Reprint why the debugger paused (error summary + next actions) |
| `clear` | Clear the terminal and keep the failure/status banner pinned at top |
| `show` | Print current step script, `if:` condition, error output, status/exit code, masked `env`, recorded `$GITHUB_OUTPUT` values, and working directory |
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
| `--ci` | Non-interactive mode: fail immediately on a step error and never prompt. Without it, a failing step opens the debugger. |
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
