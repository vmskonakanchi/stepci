package repl

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strconv"
	"strings"

	"github.com/chzyer/readline"
	"github.com/vmskonakanchi/stepci/internal/engine"
	"github.com/vmskonakanchi/stepci/internal/workflow"
	"golang.org/x/term"
)

// ErrSessionAborted indicates the user exited the debugger early via `quit` or Ctrl+C.
var ErrSessionAborted = errors.New("debug session aborted by user")

type pauseState int

const (
	pausePreStep pauseState = iota
	pauseFailedStep
	pausePassedStep
	pauseCompleted
)

// DebuggerConfig configures an interactive `stepci` debugging session.
type DebuggerConfig struct {
	Runner      *engine.SessionRunner
	Workflow    *workflow.Workflow
	Job         *workflow.Job
	Editor      *workflow.SessionEditor
	Masker      *workflow.MaskWriter
	Out         io.Writer
	PauseOnFail bool
	BreakStep   string

	// Optional overrides for testing without a TTY or external editor.
	ReadLineFunc func(prompt string) (string, error)
	EditFunc     func(initial string) (string, error)
}

// Debugger runs the step execution loop and interactive REPL.
type Debugger struct {
	cfg    DebuggerConfig
	rl     *readline.Instance
	stdin  *bufio.Reader
	hasTTY bool
}

// NewDebugger creates a Debugger ready to execute and debug a job.
func NewDebugger(cfg DebuggerConfig) (*Debugger, error) {
	if cfg.Out == nil {
		cfg.Out = os.Stdout
	}
	d := &Debugger{
		cfg:    cfg,
		hasTTY: term.IsTerminal(int(os.Stdin.Fd())),
	}

	if cfg.ReadLineFunc == nil && d.hasTTY {
		completer := readline.NewPrefixCompleter(
			readline.PcItem("show"),
			readline.PcItem("why"),
			readline.PcItem("error"),
			readline.PcItem("shell"),
			readline.PcItem("edit"),
			readline.PcItem("retry"),
			readline.PcItem("rollback"),
			readline.PcItem("next"),
			readline.PcItem("continue"),
			readline.PcItem("diff"),
			readline.PcItem("export"),
			readline.PcItem("clear"),
			readline.PcItem("help"),
			readline.PcItem("quit"),
		)
		rl, err := readline.NewEx(&readline.Config{
			Prompt:          "stepci > ",
			InterruptPrompt: "^C",
			EOFPrompt:       "quit",
			AutoComplete:    completer,
			Stdout:          cfg.Out,
			Stderr:          os.Stderr,
		})
		if err == nil {
			d.rl = rl
		}
	}
	if d.rl == nil {
		d.stdin = bufio.NewReader(os.Stdin)
	}
	return d, nil
}

// Close releases readline resources.
func (d *Debugger) Close() {
	if d.rl != nil {
		_ = d.rl.Close()
	}
}

// Run executes all steps in the job, pausing on breakpoints or failures.
func (d *Debugger) Run(ctx context.Context) error {
	if err := d.cfg.Runner.ValidateConditions(); err != nil {
		return err
	}
	if err := d.cfg.Runner.Init(ctx); err != nil {
		return err
	}
	var firstFailure error
	steps := d.cfg.Job.Steps
	stepIdx := 0

	for stepIdx < len(steps) {
		if ctx.Err() != nil {
			return ctx.Err()
		}

		step := &steps[stepIdx]
		if MatchesBreak(d.cfg.BreakStep, step) {
			nextIdx, done, err := d.enterREPL(ctx, stepIdx, pausePreStep, nil)
			if err != nil {
				return err
			}
			if done {
				return nil
			}
			stepIdx = nextIdx
			continue
		}

		shouldRun, reason, err := d.cfg.Runner.ShouldRun(stepIdx)
		if err != nil {
			return err
		}
		if !shouldRun {
			d.cfg.Runner.SkipStep(stepIdx, reason)
			stepIdx++
			continue
		}
		fmt.Fprintf(d.cfg.Out, "\n▶ Step %d/%d: %s\n", step.Index, len(steps), workflow.DisplayStepName(step))
		res, err := d.cfg.Runner.RunStep(ctx, stepIdx)
		if err != nil {
			return err
		}

		failed := res.ExitCode != 0 || res.Err != nil

		if failed && !step.ContinueOnError {
			if d.cfg.PauseOnFail {
				nextIdx, done, err := d.enterREPL(ctx, stepIdx, pauseFailedStep, res)
				if err != nil {
					return err
				}
				if done {
					return nil
				}
				stepIdx = nextIdx
				continue
			}
			if res.Err != nil {
				fmt.Fprintf(d.cfg.Out, "Error: %v\n", res.Err)
			}
			// Like GitHub Actions, keep going so failure() and always() steps still run.
			// Every other later step is skipped by its implicit success() condition.
			if firstFailure == nil {
				firstFailure = fmt.Errorf("step %d (%s) failed with exit code %d",
					step.Index, workflow.DisplayStepName(step), res.ExitCode)
			}
			if err := d.cfg.Runner.CommitStep(ctx, stepIdx); err != nil {
				return err
			}
			stepIdx++
			continue
		}

		if failed && step.ContinueOnError {
			fmt.Fprintf(d.cfg.Out, "⚠ Step %d failed (exit %d) but continue-on-error is enabled.\n", step.Index, res.ExitCode)
		} else {
			fmt.Fprintf(d.cfg.Out, "✅ Step %d passed.\n", step.Index)
		}

		if err := d.cfg.Runner.CommitStep(ctx, stepIdx); err != nil {
			return err
		}
		stepIdx++
	}

	if firstFailure != nil {
		return firstFailure
	}
	if d.cfg.Runner.JobFailed(len(steps)) {
		fmt.Fprintf(d.cfg.Out, "\nJob %q finished with a failed step you chose to proceed past.\n", d.cfg.Job.ID)
	} else {
		fmt.Fprintf(d.cfg.Out, "\n🎉 Job %q completed successfully!\n", d.cfg.Job.ID)
	}

	if d.cfg.Editor.HasEdits() {
		fmt.Fprintln(d.cfg.Out, "You have unexported YAML edits in memory. Use `diff` or `export` before exiting.")
		_, _, err := d.enterREPL(ctx, len(steps)-1, pauseCompleted, nil)
		if err != nil && !errors.Is(err, ErrSessionAborted) {
			return err
		}
	}
	return nil
}

func (d *Debugger) readCommand(prompt string) (string, error) {
	if d.cfg.ReadLineFunc != nil {
		return d.cfg.ReadLineFunc(prompt)
	}
	if d.rl != nil {
		d.rl.SetPrompt(prompt)
		line, err := d.rl.Readline()
		if err == readline.ErrInterrupt {
			return "", ErrSessionAborted
		}
		if err == io.EOF {
			return "quit", nil
		}
		return line, err
	}
	if !d.hasTTY {
		// Still support piped stdin for automated testing, but fail clearly on immediate EOF
		// if nothing was piped to avoid hanging or spinning.
		fmt.Fprint(d.cfg.Out, prompt)
	} else {
		fmt.Fprint(d.cfg.Out, prompt)
	}
	line, err := d.stdin.ReadString('\n')
	if err == io.EOF && line == "" {
		return "", fmt.Errorf("interactive debugger requires a terminal (EOF on stdin)")
	}
	return strings.TrimRight(line, "\r\n"), nil
}

func (d *Debugger) promptString(stepIdx int, state pauseState) string {
	if state == pauseCompleted {
		return "stepci [completed] > "
	}
	step := &d.cfg.Job.Steps[stepIdx]
	return fmt.Sprintf("stepci [step %d: %q] > ", step.Index, workflow.DisplayStepName(step))
}

// MatchesBreak checks if --break target matches a step by 1-based index, ID, name, or substring.
func MatchesBreak(target string, step *workflow.Step) bool {
	t := strings.TrimSpace(target)
	if t == "" || step == nil {
		return false
	}
	if idx, err := strconv.Atoi(t); err == nil {
		return step.Index == idx
	}
	if strings.EqualFold(t, step.ID) || strings.EqualFold(t, step.Name) {
		return true
	}
	display := strings.ToLower(workflow.DisplayStepName(step))
	return strings.Contains(display, strings.ToLower(t))
}

func (d *Debugger) openEditor(initial string) (string, error) {
	if d.cfg.EditFunc != nil {
		return d.cfg.EditFunc(initial)
	}

	tmp, err := os.CreateTemp("", "stepci-edit-*.sh")
	if err != nil {
		return "", fmt.Errorf("create temp edit file: %w", err)
	}
	tmpPath := tmp.Name()
	defer os.Remove(tmpPath)

	if _, err := tmp.WriteString(initial); err != nil {
		_ = tmp.Close()
		return "", err
	}
	if err := tmp.Close(); err != nil {
		return "", err
	}

	editorBin := findEditor()
	if editorBin == "" {
		return d.inlineEdit(initial)
	}

	parts := strings.Fields(editorBin)
	cmd := exec.Command(parts[0], append(parts[1:], tmpPath)...)
	cmd.Stdin = os.Stdin
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	if err := cmd.Run(); err != nil {
		return "", fmt.Errorf("run editor %q: %w", editorBin, err)
	}

	updated, err := os.ReadFile(tmpPath)
	if err != nil {
		return "", fmt.Errorf("read edited script: %w", err)
	}
	return string(updated), nil
}

func (d *Debugger) inlineEdit(initial string) (string, error) {
	fmt.Fprintln(d.cfg.Out, "No $EDITOR found. Enter replacement script (end with a single '.' line):")
	if initial != "" {
		fmt.Fprintf(d.cfg.Out, "Current script:\n%s\n---\n", strings.TrimRight(initial, "\n"))
	}
	var lines []string
	for {
		line, err := d.readCommand("edit> ")
		if err != nil {
			return "", err
		}
		if strings.TrimSpace(line) == "." {
			break
		}
		lines = append(lines, line)
	}
	if len(lines) == 0 {
		return initial, nil
	}
	return strings.Join(lines, "\n") + "\n", nil
}

func findEditor() string {
	for _, envKey := range []string{"VISUAL", "EDITOR"} {
		if val := strings.TrimSpace(os.Getenv(envKey)); val != "" {
			return val
		}
	}
	for _, candidate := range []string{"nano", "vim", "vi"} {
		if _, err := exec.LookPath(candidate); err == nil {
			return candidate
		}
	}
	return ""
}
