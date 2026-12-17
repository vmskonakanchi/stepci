# `stepci` CLI & Debugger Reference (`v0.1.0`)

## CLI Commands

```bash
stepci run <workflow.yml> [flags]
stepci --version
```

### `stepci run` Flags

| Flag | Default | Description |
| :--- | :--- | :--- |
| `--job` | `""` | Job ID to execute (auto-selected if 1 job; interactive picker if multiple in a TTY) |
| `--pause-on-fail` | `true` | Pause and open the debugger REPL when any step fails |
| `--no-pause` | `false` | Disable pause-on-fail and exit immediately on step failure |
| `--ci` | `false` | Non-interactive CI mode (disables pause-on-fail and interactive prompts) |
| `--break` | `""` | Pause before a specific step (by 1-based index, `id`, `name`, or substring) |
| `--image` | `""` | Override the Docker runner image (defaults to `container:` or `ubuntu:24.04`) |
| `--workspace` | `.` | Local repository directory copied into `/github/workspace` |
| `--env-file` | `<workspace>/.env` | `.env` file(s) to load (defaults to `<workspace>/.env` if present) |
| `--secret-file` | `<workspace>/.secrets` | `.secrets` file(s) to load and mask (`***`) (defaults to `<workspace>/.secrets` if present) |
| `--keep` | `false` | Keep temporary containers and snapshot images after exit |
| `--dry-run` | `false` | Parse workflow and print resolved image, env keys, cwd, and steps without Docker |

## Debugger REPL Commands

| Command | Alias | Behavior |
| :--- | :--- | :--- |
| `why` | `error`, `status` | Reprint why the debugger paused (error summary + next actions) |
| `clear` | `cls` | Clear the terminal and pin the failure/status banner at top |
| `show` | — | Print step script, status/error output, masked `env`, and working directory |
| `shell` | — | Open interactive `bash`/`sh` TTY inside the paused container |
| `edit` | — | Edit the current step's `run:` script in `$EDITOR` or inline (in memory) |
| `retry` | — | Roll back to clean pre-step snapshot and re-run the current step |
| `rollback` | — | Revert container filesystem and env to the clean pre-step snapshot |
| `next` | `n` | Run/commit current step and pause before the next step |
| `continue` | `c` | Run/commit current step and continue until breakpoint, failure, or completion |
| `diff` | — | Show unified diff between original YAML and in-memory edits |
| `export` | — | Splice working edits back into the workflow YAML file |
| `help` | `?` | Show command summary |
| `quit` | `q`, `exit` | Exit debugger and clean up containers/snapshot images |
