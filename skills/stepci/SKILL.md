---
name: stepci
description: Debug and verify GitHub Actions workflows locally in Docker using the stepci CLI with per-step snapshots, breakpoints, rollback, shell inspection, and surgical YAML diff export. Use when debugging failing CI workflows, testing workflow edits locally before pushing, or running GitHub Actions jobs in Docker.
license: MIT
compatibility: Requires Docker daemon and stepci CLI (or Go 1.27+ to install)
metadata:
  author: Vamsi Konakanchi
  version: "0.1.0"
---

# Debugging GitHub Actions Locally with `stepci`

`stepci` runs a GitHub Actions job inside Docker and snapshots container state (`ContainerCommit`) before every step so you can inspect, edit, roll back, and export fixes back to your workflow YAML without re-running earlier setup steps.

## 1. Check or Install `stepci`

1. Verify `stepci` and Docker are available:
   ```bash
   stepci --version
   docker info --format '{{.ServerVersion}}'
   ```
2. If `stepci` is not installed:
   ```bash
   go install github.com/vmskonakanchi/stepci/cmd/stepci@latest
   ```
   Or download a prebuilt binary from `https://github.com/vmskonakanchi/stepci/releases/latest`.

## 2. Inspect Before Running (`--dry-run`)

Always preview the resolved image, job selection, working directory, env keys, and step list before booting a container:

```bash
stepci run .github/workflows/ci.yml --dry-run
```

If the workflow defines multiple jobs, pass `--job <job-id>` (single-job workflows auto-select). To preview a breakpoint match:

```bash
stepci run .github/workflows/ci.yml --job build --break "Run migrations" --dry-run
```

## 3. Running from an Agent vs. Interactive Debugging

* **Automated / Non-interactive verification (agent shell):**
  Pass `--ci` together with `--job <id>` when multiple jobs exist so `stepci` does not block waiting on an interactive prompt:
  ```bash
  stepci run .github/workflows/ci.yml --job build --ci
  ```
* **Interactive human debugging (TTY):**
  Pausing on a failed step is the default (disabled by `--ci`). Run:
  ```bash
  stepci run .github/workflows/ci.yml --job build
  # Or pause before a specific step (1-based index, step id, name, or substring):
  stepci run .github/workflows/ci.yml --job build --break 3
  ```
  When paused (`stepci [step N: "..."] >`), guide the user with:
  * `why` — reprint the pinned failure summary and next actions (`clear` clears screen and pins it at the top).
  * `shell` — open an interactive `bash`/`sh` shell inside the container (falls back to `/github/workspace` if the step's `working-directory` does not exist).
  * `edit` — edit the current step's `run:` script in `$EDITOR` or inline (stored in memory).
  * `retry` — roll back to the clean pre-step snapshot and re-run the step.
  * `rollback` — revert container filesystem and env back to the pre-step snapshot.
  * `diff` / `export` — inspect the surgical unified diff and write changes back to the YAML file without reformatting untouched lines.
  * `next` (`n`) / `continue` (`c`) / `quit` (`q`).

## 4. Handling Scope & Overrides

* **Supported:** `runs-on` (`ubuntu-latest`/`24.04`/`22.04`/`20.04`, `self-hosted` -> `ubuntu:24.04`), `container`, `env`, `defaults.run`, `working-directory`, `shell`, `continue-on-error`, `steps[].id`, `steps[].if` (`success()`, `failure()`, `always()`, `cancelled()`, `!`, `==`, `!=`, `&&`, `||`, and `env.*` / `steps.<id>.outputs|outcome|conclusion` lookups), `steps[].run`, `actions/checkout`, `$GITHUB_ENV`, `$GITHUB_PATH`, `$GITHUB_OUTPUT`, and `${{ env.* / secrets.* / github.workspace / steps.<id>.outputs.* }}`. Not supported: `needs`, `strategy.matrix`, `services`, and `if:` functions such as `contains()` or `startsWith()`.
* **Runtime image overrides:** When a workflow relies on `actions/setup-*` (not emulated), pass `--image` with the required toolchain (e.g., `--image golang:1.27-alpine` or `--image eclipse-temurin:21-jdk`).
* **Separate repo & workflow paths:** Pass `--workspace /path/to/repo` when the workflow file lives outside the target repository. `stepci` copies tracked and uncommitted non-ignored files (`.gitignore`-aware) into `/github/workspace` and defaults `.env` / `.secrets` lookup to `<workspace>/.env` and `<workspace>/.secrets` (secrets are masked as `***` in logs, `why`, and `show`).

See [references/cli-reference.md](references/cli-reference.md) for the complete flag and REPL command tables.
