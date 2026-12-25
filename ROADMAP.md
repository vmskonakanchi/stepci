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

## v0.2 — Step Outputs, Conditions, and Easy Install
* **`$GITHUB_OUTPUT` & step outputs:** `key=value` and `key<<DELIM` multiline formats, stored per step `id` and available as `${{ steps.<id>.outputs.<key> }}` in `run`, `env`, `working-directory`, and `if:`. Outputs are cleared on `retry` / `rollback` and masked in `show`.
* **`if:` conditions:** `success()`, `failure()`, `always()`, `cancelled()`, `!`, `==`, `!=`, `&&`, `||`, parentheses, and `env.*` / `steps.*` lookups, with GitHub's implicit `success()` rule. Skipped steps are logged and not snapshotted. `retry` re-evaluates downstream conditions.
* **Single `--ci` flag:** replaces `--pause-on-fail` and `--no-pause`. Failed steps no longer abort the job; later steps run only if their `if:` allows it, and the run exits non-zero.
* **Frictionless install:** pre-built Linux, macOS, and Windows binaries with SHA256 `checksums.txt` published to GitHub Releases on every `v*` tag.
---
## v0.3 — Candidates
Deferred from the original v0.2 plan. Not scheduled.
* **More `if:` support:** `contains()`, `startsWith()`, `endsWith()`, and a `github` context. Run `cancelled()` / `always()` cleanup steps after Ctrl+C.
* **`skip` command and `--skip-uses`:** skip unsupported publish, upload, or helper actions (`softprops/action-gh-release`, `actions/upload-artifact`) during local debugging.
* **Common runtime setup handlers:** built-in support for `actions/setup-go`, `actions/setup-node`, `actions/setup-python`, and `actions/setup-java`.
* **Live `image <new-image>` switching in the REPL:** switch the job's `container:` image, replay earlier steps, and include the change in `diff` and `export`.
* **Richer breakpoints & `edit inline`:** multiple `--break` targets, YAML line-number breakpoints (`--break :42`), and a REPL `break` command.
* **Faster snapshot diffing:** BuildKit / OverlayFS optimization for large dependency directories (`node_modules/`, Rust `target/`, Gradle caches).
* **Unsupported-feature preflight:** one upfront warning listing `strategy.matrix`, `services:`, and third-party `uses:` that will be skipped or fail.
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
