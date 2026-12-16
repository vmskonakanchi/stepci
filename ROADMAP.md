# `stepci` Roadmap

`stepci` focuses on being **`gdb` / `pdb` for CI/CD pipelines**—supporting the core workflow keywords developers use every day, rather than trying to emulate 100% of cloud CI marketplaces.

---

## v0.1 — Shipped

* **Core GitHub Actions YAML Support:** `runs-on`, `container`, `env`, `defaults.run`, `working-directory`, `shell`, `continue-on-error`, `steps[].run`, `actions/checkout`, `$GITHUB_ENV`, `$GITHUB_PATH`, and basic `${{ env.* / secrets.* / github.workspace }}`.
* **Isolated Snapshots & Rollback:** `.gitignore`-aware workspace copy-in (including uncommitted edits) with Docker `ContainerCommit` snapshots before every step.
* **Interactive Debugger REPL:** `why`, `clear` (pinned failure banner), `show`, `shell` (with fallback on missing `working-directory`), `edit`, `retry`, `rollback`, `next`, `continue`, `diff`, `export`, and `quit`.
* **Surgical YAML `diff` & `export`:** Line-range splicing preserves untouched lines, blank lines, custom indentation, and comments.
* **Secrets & Env Safety:** Auto-loads `<workspace>/.env` and `<workspace>/.secrets` and masks secret values (`***`) in logs and `show`.

---

## v0.2 — Real-World Workflow Ergonomics

* **`skip` Command, `--skip-uses`, & `if:` Evaluation:** Cleanly skip unsupported publish, upload, or helper actions (`softprops/action-gh-release`, `actions/upload-artifact`, `gradle/actions/setup-gradle`) and evaluate conditions (`if: success()`, `if: always()`, `if: startsWith(github.ref, 'refs/tags/')`) during local debugging.
* **Common Runtime Setup Handlers:** Built-in support for `actions/setup-go`, `actions/setup-node`, `actions/setup-python`, and `actions/setup-java` so real repo workflows run without manual image overrides.
* **Live `image <new-image>` Switching in REPL:** Switch the job's `container:` image inside the debugger, auto-replay `Steps 1..N-1`, and include the `container:` change in `diff` and `export`.
* **GitHub CI & Release Dry-Run Integration:**
  * Add `.github/workflows/ci.yml` and `.github/workflows/release.yml` for `stepci` itself (cross-compiled Linux, macOS, and Windows binaries).
  * Dry-run / preflight checks connecting with GitHub (validating workflow readiness, tag/release steps, and secrets stubbing locally without actually publishing).
* **Richer Breakpoints & `edit inline`:** Multiple `--break` targets, YAML line-number breakpoints (`--break :42`), REPL `break` command, and inline script editing without `$EDITOR`.
* **Faster Snapshot Diffing:** BuildKit / OverlayFS optimization for large dependency directories (`node_modules/`, Rust `target/`, Gradle caches).

---

## v1.0 — Stable Readiness Checklist

* **Cross-Platform Hardening:** Verified end-to-end on Linux, macOS (Docker Desktop / OrbStack), and Windows (WSL2)—covering raw TTY `shell`, `$EDITOR`, `SIGWINCH`, and CRLF line endings.
* **Zero Leaked Resources:** Guaranteed container/snapshot cleanup across `Ctrl+C`, killed shells, and Docker errors.
* **Secret Safety:** Verified masking across stdout, stderr, `why`, `show`, and `diff`.
* **Distribution & Frozen Contract:** `stepci --version`, Homebrew/curl binary releases, and stabilized CLI flags and REPL commands.
* **Real-Repo Validation:** Tested and refined against 5–10 real open-source Go, Node, Python, and Java/Gradle repositories.

---

## v1.1+ — Multi-Provider & Team Debugging

* **Multi-Provider Parsers:** GitLab CI (`.gitlab-ci.yml`), CircleCI, and Bitbucket Pipelines.
* **Snapshot Bundle Sharing (`stepci pack`):** Export a failing step's exact container snapshot and redacted env stub for one-command teammate reproduction.
* **Matrix & Sidecar Services:** Step through `strategy.matrix` combinations and spin up `services:` sidecar containers (Postgres, Redis).
