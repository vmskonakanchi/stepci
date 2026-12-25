package repl

import (
	"context"
	"fmt"
	"sort"
	"strings"

	"github.com/vmskonakanchi/stepci/internal/engine"
	"github.com/vmskonakanchi/stepci/internal/workflow"
)

// enterREPL runs the interactive debugger prompt until the user continues, quits, or finishes.
// Returns (nextStepIdx, allDone, err).
func (d *Debugger) enterREPL(
	ctx context.Context,
	stepIdx int,
	state pauseState,
	lastResult *engine.StepResult,
) (int, bool, error) {
	d.renderBanner(stepIdx, state, lastResult)

	for {
		if ctx.Err() != nil {
			return stepIdx, false, ctx.Err()
		}

		line, err := d.readCommand(d.promptString(stepIdx, state))
		if err != nil {
			return stepIdx, false, err
		}

		cmd := strings.ToLower(strings.TrimSpace(line))
		if cmd == "" {
			continue
		}
		fields := strings.Fields(cmd)
		verb := fields[0]

		switch verb {
		case "help", "?":
			d.printHelp()

		case "why", "error", "status":
			d.renderBanner(stepIdx, state, lastResult)

		case "clear", "cls":
			if d.hasTTY {
				fmt.Fprint(d.cfg.Out, "\033[H\033[2J")
			}
			d.renderBanner(stepIdx, state, lastResult)

		case "show":
			d.cmdShow(stepIdx, state, lastResult)

		case "shell":
			if err := d.cfg.Runner.OpenShell(ctx, stepIdx); err != nil {
				fmt.Fprintf(d.cfg.Out, "shell error: %v\n", err)
			}
			d.renderBanner(stepIdx, state, lastResult)

		case "edit":
			if state == pauseCompleted {
				fmt.Fprintln(d.cfg.Out, "Job already completed; nothing to edit.")
				continue
			}
			step := &d.cfg.Job.Steps[stepIdx]
			if step.Uses != "" {
				fmt.Fprintf(d.cfg.Out, "Step %d uses %q and has no `run:` script to edit.\n", step.Index, step.Uses)
				continue
			}
			current := d.cfg.Editor.GetStepRun(stepIdx)
			updated, err := d.openEditor(current)
			if err != nil {
				fmt.Fprintf(d.cfg.Out, "edit error: %v\n", err)
				continue
			}
			if updated != current {
				d.cfg.Editor.SetStepRun(stepIdx, updated)
				fmt.Fprintf(d.cfg.Out, "Updated Step %d in memory. Run `retry` to test or `diff` to inspect.\n", step.Index)
				d.renderBanner(stepIdx, state, lastResult)
			} else {
				fmt.Fprintln(d.cfg.Out, "No changes made.")
			}

		case "rollback":
			if state == pauseCompleted {
				fmt.Fprintln(d.cfg.Out, "Job already completed.")
				continue
			}
			step := &d.cfg.Job.Steps[stepIdx]
			fmt.Fprintf(d.cfg.Out, "↺ Restoring snapshot before Step %d...\n", step.Index)
			if err := d.cfg.Runner.RollbackToStep(ctx, stepIdx); err != nil {
				fmt.Fprintf(d.cfg.Out, "rollback error: %v\n", err)
				continue
			}
			state = pausePreStep
			lastResult = nil
			fmt.Fprintf(d.cfg.Out, "Restored clean state before Step %d.\n", step.Index)
			d.renderBanner(stepIdx, state, lastResult)

		case "retry":
			if state == pauseCompleted {
				fmt.Fprintln(d.cfg.Out, "Job already completed.")
				continue
			}
			step := &d.cfg.Job.Steps[stepIdx]
			if d.cfg.Runner.IsDirty() {
				fmt.Fprintf(d.cfg.Out, "↺ Restoring clean snapshot before Step %d...\n", step.Index)
				if err := d.cfg.Runner.RollbackToStep(ctx, stepIdx); err != nil {
					fmt.Fprintf(d.cfg.Out, "rollback error: %v\n", err)
					continue
				}
			}
			fmt.Fprintf(d.cfg.Out, "▶ Retrying Step %d: %s\n", step.Index, workflow.DisplayStepName(step))
			res, err := d.cfg.Runner.RunStep(ctx, stepIdx)
			if err != nil {
				fmt.Fprintf(d.cfg.Out, "retry error: %v\n", err)
				continue
			}
			lastResult = res
			if res.ExitCode == 0 && res.Err == nil {
				state = pausePassedStep
				d.renderBanner(stepIdx, state, lastResult)
			} else {
				state = pauseFailedStep
				d.renderBanner(stepIdx, state, lastResult)
			}

		case "next", "n", "continue", "c":
			isNext := verb == "next" || verb == "n"
			if state == pauseCompleted {
				return stepIdx + 1, true, nil
			}

			skipped := false
			if state == pausePreStep {
				step := &d.cfg.Job.Steps[stepIdx]
				shouldRun, reason, err := d.cfg.Runner.ShouldRun(stepIdx)
				if err != nil {
					return stepIdx, false, err
				}
				if !shouldRun {
					d.cfg.Runner.SkipStep(stepIdx, reason)
					skipped = true
				} else {
					fmt.Fprintf(d.cfg.Out, "▶ Step %d/%d: %s\n", step.Index, len(d.cfg.Job.Steps), workflow.DisplayStepName(step))
					res, err := d.cfg.Runner.RunStep(ctx, stepIdx)
					if err != nil {
						return stepIdx, false, err
					}
					lastResult = res
					failed := res.ExitCode != 0 || res.Err != nil
					if failed && !step.ContinueOnError {
						state = pauseFailedStep
						d.renderBanner(stepIdx, state, lastResult)
						continue
					}
					fmt.Fprintf(d.cfg.Out, "✅ Step %d passed.\n", step.Index)
				}
			} else if state == pauseFailedStep {
				step := &d.cfg.Job.Steps[stepIdx]
				ans, err := d.readCommand(fmt.Sprintf("Step %d failed (exit %d). Commit current state and proceed anyway? [y/N]: ",
					step.Index, lastResult.ExitCode))
				if err != nil {
					return stepIdx, false, err
				}
				norm := strings.ToLower(strings.TrimSpace(ans))
				if norm != "y" && norm != "yes" {
					continue
				}
			}

			if !skipped {
				if err := d.cfg.Runner.CommitStep(ctx, stepIdx); err != nil {
					return stepIdx, false, err
				}
			}
			nextIdx := stepIdx + 1
			if nextIdx >= len(d.cfg.Job.Steps) {
				if d.cfg.Editor.HasEdits() {
					fmt.Fprintf(d.cfg.Out, "\n🎉 Job %q completed! Unexported edits remain—run `diff`, `export`, or `quit`.\n", d.cfg.Job.ID)
					state = pauseCompleted
					lastResult = nil
					continue
				}
				fmt.Fprintf(d.cfg.Out, "\n🎉 Job %q completed successfully!\n", d.cfg.Job.ID)
				return nextIdx, true, nil
			}

			if isNext {
				stepIdx = nextIdx
				state = pausePreStep
				lastResult = nil
				nextStep := &d.cfg.Job.Steps[stepIdx]
				fmt.Fprintf(d.cfg.Out, "\nMoving to Step %d: %q\n", nextStep.Index, workflow.DisplayStepName(nextStep))
				d.renderBanner(stepIdx, state, lastResult)
				continue
			}
			return nextIdx, false, nil

		case "diff":
			diff, err := d.cfg.Editor.UnifiedDiff()
			if err != nil {
				fmt.Fprintf(d.cfg.Out, "diff error: %v\n", err)
				continue
			}
			if diff == "" {
				fmt.Fprintln(d.cfg.Out, "No edits made in this session.")
			} else {
				fmt.Fprint(d.cfg.Out, diff)
			}

		case "export":
			if !d.cfg.Editor.HasEdits() {
				fmt.Fprintln(d.cfg.Out, "No edits to export.")
				continue
			}
			if err := d.cfg.Editor.Export(); err != nil {
				fmt.Fprintf(d.cfg.Out, "export error: %v\n", err)
				continue
			}
			fmt.Fprintf(d.cfg.Out, "💾 Exported changes to %s\n", d.cfg.Workflow.FilePath)

		case "quit", "exit", "q":
			if d.cfg.Editor.HasEdits() {
				fmt.Fprintln(d.cfg.Out, "Note: exiting with unexported edits in memory.")
			}
			return stepIdx, false, ErrSessionAborted

		default:
			fmt.Fprintf(d.cfg.Out, "Unknown command %q. Type `help` for available commands.\n", verb)
		}
	}
}

func (d *Debugger) cmdShow(stepIdx int, state pauseState, lastResult *engine.StepResult) {
	step := &d.cfg.Job.Steps[stepIdx]
	effEnv, cwd := d.cfg.Runner.StepEnvAndCwd(stepIdx)

	status := "ready (pre-step)"
	switch state {
	case pauseFailedStep:
		status = fmt.Sprintf("failed (exit code %d)", lastResult.ExitCode)
	case pausePassedStep:
		status = "passed (exit code 0)"
	case pauseCompleted:
		status = "job completed"
	}

	fmt.Fprintf(d.cfg.Out, "Step %d: %s\n", step.Index, workflow.DisplayStepName(step))
	fmt.Fprintf(d.cfg.Out, "Status: %s\n", status)
	if state == pauseFailedStep && lastResult != nil {
		reason := lastResult.FailureReason()
		if d.cfg.Masker != nil {
			reason = d.cfg.Masker.MaskString(reason)
		}
		fmt.Fprintln(d.cfg.Out, "Error:")
		for _, line := range strings.Split(reason, "\n") {
			fmt.Fprintf(d.cfg.Out, "  %s\n", line)
		}
	}
	fmt.Fprintf(d.cfg.Out, "Working directory: %s\n", cwd)
	if strings.TrimSpace(step.If) != "" {
		fmt.Fprintf(d.cfg.Out, "If: %s\n", step.If)
	}
	if step.Uses != "" {
		fmt.Fprintf(d.cfg.Out, "Uses: %s\n", step.Uses)
	} else {
		script := d.cfg.Editor.GetStepRun(stepIdx)
		if d.cfg.Masker != nil {
			script = d.cfg.Masker.MaskString(script)
		}
		fmt.Fprintln(d.cfg.Out, "Run:")
		for _, line := range strings.Split(strings.TrimRight(script, "\n"), "\n") {
			fmt.Fprintf(d.cfg.Out, "  %s\n", line)
		}
	}

	keys := make([]string, 0, len(effEnv))
	for k := range effEnv {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	fmt.Fprintln(d.cfg.Out, "Env:")
	for _, k := range keys {
		val := effEnv[k]
		if d.cfg.Masker != nil {
			val = d.cfg.Masker.MaskString(val)
		}
		fmt.Fprintf(d.cfg.Out, "  %s=%s\n", k, val)
	}
	if outputs := d.cfg.Runner.StepOutputs(stepIdx); len(outputs) > 0 {
		fmt.Fprintln(d.cfg.Out, "Outputs:")
		for _, k := range workflow.SortedKeys(outputs) {
			val := outputs[k]
			if d.cfg.Masker != nil {
				val = d.cfg.Masker.MaskString(val)
			}
			lines := strings.Split(val, "\n")
			fmt.Fprintf(d.cfg.Out, "  %s=%s\n", k, lines[0])
			for _, extra := range lines[1:] {
				fmt.Fprintf(d.cfg.Out, "    %s\n", extra)
			}
		}
	}
}

func (d *Debugger) renderBanner(stepIdx int, state pauseState, lastResult *engine.StepResult) {
	border := "┌──────────────────────────────────────────────────────────────────"
	footer := "└──────────────────────────────────────────────────────────────────"
	step := &d.cfg.Job.Steps[stepIdx]
	name := workflow.DisplayStepName(step)

	fmt.Fprintln(d.cfg.Out, "")
	fmt.Fprintln(d.cfg.Out, border)
	switch state {
	case pauseFailedStep:
		exitCode := 1
		if lastResult != nil {
			exitCode = lastResult.ExitCode
		}
		fmt.Fprintf(d.cfg.Out, "│ ❌ PAUSED ON FAILURE — Step %d: %q (exit code %d)\n", step.Index, name, exitCode)
		if lastResult != nil {
			reason := lastResult.FailureReason()
			if d.cfg.Masker != nil {
				reason = d.cfg.Masker.MaskString(reason)
			}
			fmt.Fprintln(d.cfg.Out, "│ Error:")
			for _, line := range strings.Split(reason, "\n") {
				fmt.Fprintf(d.cfg.Out, "│   %s\n", line)
			}
		}
		fmt.Fprintln(d.cfg.Out, "│")
		fmt.Fprintln(d.cfg.Out, "│ Next: shell (inspect) | edit (fix script) | retry (re-run) | clear (pin top)")
	case pausePreStep:
		fmt.Fprintf(d.cfg.Out, "│ ⏸ PAUSED BEFORE STEP %d: %q\n", step.Index, name)
		fmt.Fprintln(d.cfg.Out, "│ Next: show / edit (inspect/tweak) | shell | next / continue (run)")
	case pausePassedStep:
		editedNote := ""
		if d.cfg.Editor.HasEdits() {
			editedNote = " | diff / export (save YAML)"
		}
		fmt.Fprintf(d.cfg.Out, "│ ✅ STEP %d PASSED: %q\n", step.Index, name)
		fmt.Fprintf(d.cfg.Out, "│ Next: continue / next (advance)%s\n", editedNote)
	case pauseCompleted:
		fmt.Fprintf(d.cfg.Out, "│ 🎉 JOB %q COMPLETED WITH UNEXPORTED EDITS\n", d.cfg.Job.ID)
		fmt.Fprintln(d.cfg.Out, "│ Next: diff (review) | export (save to YAML) | quit (discard)")
	}
	fmt.Fprintln(d.cfg.Out, footer)
}

func (d *Debugger) printHelp() {
	fmt.Fprintln(d.cfg.Out, "Commands:")
	fmt.Fprintln(d.cfg.Out, "  why          Reprint why the debugger paused (error summary + next actions)")
	fmt.Fprintln(d.cfg.Out, "  clear        Clear screen and keep the failure/status banner pinned at top")
	fmt.Fprintln(d.cfg.Out, "  show         Show current step script, error output, env (secrets masked), and cwd")
	fmt.Fprintln(d.cfg.Out, "  shell        Open an interactive shell inside the container at the current state")
	fmt.Fprintln(d.cfg.Out, "  edit         Edit the current step's run script in $EDITOR (stored in memory)")
	fmt.Fprintln(d.cfg.Out, "  retry        Restore pre-step snapshot and re-run the current step")
	fmt.Fprintln(d.cfg.Out, "  rollback     Revert container filesystem and env to the pre-step snapshot")
	fmt.Fprintln(d.cfg.Out, "  next (n)     Commit/run this step and pause before the next step")
	fmt.Fprintln(d.cfg.Out, "  continue (c) Commit/run this step and continue to next breakpoint, failure, or end")
	fmt.Fprintln(d.cfg.Out, "  diff         Show unified diff between original YAML and live edits")
	fmt.Fprintln(d.cfg.Out, "  export       Write working changes back to the workflow YAML file")
	fmt.Fprintln(d.cfg.Out, "  quit (q)     Exit debugger and clean up temporary containers/snapshots")
}
