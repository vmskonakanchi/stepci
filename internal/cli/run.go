package cli

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/spf13/cobra"
	"github.com/vmskonakanchi/stepci/internal/engine"
	"github.com/vmskonakanchi/stepci/internal/repl"
	"github.com/vmskonakanchi/stepci/internal/workflow"
	"golang.org/x/term"
)

// Version is injected at build time via -ldflags; defaults to v0.1.0.
var Version = "0.1.0"

// RunOptions holds CLI flags for `stepci run`.
type RunOptions struct {
	WorkflowPath string
	JobID        string
	CI           bool
	BreakStep    string
	Keep         bool
	DryRun       bool
	Image        string
	WorkspaceDir string
	EnvFiles     []string
	SecretFiles  []string
}

// pauseOnFail reports whether a failing step opens the debugger REPL.
func (o RunOptions) pauseOnFail() bool {
	return !o.CI
}

// NewRootCmd builds the top-level `stepci` CLI command.
func NewRootCmd() *cobra.Command {
	root := &cobra.Command{
		Use:     "stepci",
		Version: Version,
		Short:   "Interactive local CI/CD step-debugger for GitHub Actions",
		Long:    "Run GitHub Actions workflows locally in Docker with per-step snapshots, breakpoints, pause-on-fail, live step editing, and YAML diff export.",
	}

	root.AddCommand(newRunCmd())
	return root
}

func newRunCmd() *cobra.Command {
	opts := &RunOptions{}

	cmd := &cobra.Command{
		Use:          "run <workflow.yml>",
		Short:        "Run a workflow job locally with interactive debugging",
		Args:         cobra.ExactArgs(1),
		SilenceUsage: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			opts.WorkflowPath = args[0]
			return executeRun(opts)
		},
	}

	cmd.Flags().StringVar(&opts.JobID, "job", "", "Job ID from the workflow to execute (auto-selected if 1 job; prompts if multiple)")
	cmd.Flags().BoolVar(&opts.CI, "ci", false, "Non-interactive mode: fail immediately on a step error and never prompt")
	cmd.Flags().StringVar(&opts.BreakStep, "break", "", "Pause before a specific step (by step name, substring, or 1-based step number)")
	cmd.Flags().BoolVar(&opts.Keep, "keep", false, "Keep temporary containers and snapshot images after exit")
	cmd.Flags().BoolVar(&opts.DryRun, "dry-run", false, "Parse the workflow, resolve image/env/steps, and print the execution plan without starting Docker")
	cmd.Flags().StringVar(&opts.Image, "image", "", "Override the Docker runner image (e.g. ubuntu:24.04 or golang:1.23)")
	cmd.Flags().StringVar(&opts.WorkspaceDir, "workspace", ".", "Local repository directory to copy into /github/workspace")
	cmd.Flags().StringSliceVar(&opts.EnvFiles, "env-file", nil, "Path to .env file(s) to load (defaults to <workspace>/.env if present)")
	cmd.Flags().StringSliceVar(&opts.SecretFiles, "secret-file", nil, "Path to .secrets file(s) to load and mask (defaults to <workspace>/.secrets if present)")

	return cmd
}

func executeRun(opts *RunOptions) error {
	wf, err := workflow.LoadWorkflow(opts.WorkflowPath)
	if err != nil {
		return err
	}

	interactive := !opts.CI && term.IsTerminal(int(os.Stdin.Fd()))
	jobID, job, err := resolveJob(wf, opts.JobID, interactive, os.Stdin, os.Stdout)
	if err != nil {
		return err
	}

	image, err := workflow.ResolveImage(job, opts.Image)
	if err != nil {
		return err
	}

	envVars, secretVars, err := workflow.LoadEnvAndSecrets(opts.WorkspaceDir, opts.EnvFiles, opts.SecretFiles)
	if err != nil {
		return err
	}

	masker := workflow.NewMaskWriter(os.Stdout, workflow.CollectSecretValues(secretVars))
	defer masker.Flush()

	for i := range job.Steps {
		if strings.TrimSpace(job.Steps[i].If) == "" {
			continue
		}
		if _, err := workflow.ParseCondition(job.Steps[i].If); err != nil {
			return fmt.Errorf("step %d (%s): %w", job.Steps[i].Index, workflow.DisplayStepName(&job.Steps[i]), err)
		}
	}
	pauseOnFail := opts.pauseOnFail()

	if opts.DryRun {
		printDryRun(masker, wf, jobID, job, image, envVars, secretVars, opts.BreakStep, pauseOnFail)
		return nil
	}

	docker, err := engine.NewDockerEngine()
	if err != nil {
		return err
	}
	defer docker.Close()

	ctx, stopSignals := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stopSignals()

	if err := docker.Ping(ctx); err != nil {
		return err
	}

	defer func() {
		cleanupCtx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		docker.Cleanup(cleanupCtx, opts.Keep, os.Stdout)
	}()

	editor := workflow.NewSessionEditor(wf, jobID)
	runner := engine.NewSessionRunner(
		docker,
		wf,
		job,
		editor,
		image,
		opts.WorkspaceDir,
		envVars,
		secretVars,
		masker,
		os.Stdout,
	)

	dbg, err := repl.NewDebugger(repl.DebuggerConfig{
		Runner:      runner,
		Workflow:    wf,
		Job:         job,
		Editor:      editor,
		Masker:      masker,
		Out:         os.Stdout,
		PauseOnFail: pauseOnFail,
		BreakStep:   opts.BreakStep,
	})
	if err != nil {
		return err
	}
	defer dbg.Close()

	fmt.Fprintf(os.Stdout, "Starting job %q on %s...\n", jobID, image)
	err = dbg.Run(ctx)
	if errors.Is(err, repl.ErrSessionAborted) || errors.Is(err, context.Canceled) {
		fmt.Fprintln(os.Stdout, "\nSession ended.")
		return nil
	}
	return err
}

func resolveJob(wf *workflow.Workflow, jobID string, interactive bool, in io.Reader, out io.Writer) (string, *workflow.Job, error) {
	if jobID != "" || len(wf.Jobs) <= 1 {
		return wf.SelectJob(jobID)
	}

	ids := wf.SortedJobIDs()
	if !interactive {
		return "", nil, fmt.Errorf("multiple jobs found in %s (%s); specify --job <id>", wf.FilePath, strings.Join(ids, ", "))
	}

	fmt.Fprintf(out, "Multiple jobs found in %s:\n", wf.FilePath)
	for i, id := range ids {
		name := wf.Jobs[id].Name
		if name != "" && name != id {
			fmt.Fprintf(out, "  [%d] %s (%s)\n", i+1, id, name)
		} else {
			fmt.Fprintf(out, "  [%d] %s\n", i+1, id)
		}
	}

	reader := bufio.NewReader(in)
	for {
		fmt.Fprintf(out, "Select job [1-%d] (or job ID): ", len(ids))
		line, err := reader.ReadString('\n')
		if err != nil && line == "" {
			return "", nil, fmt.Errorf("aborted job selection (multiple jobs exist: %s; pass --job <id>)", strings.Join(ids, ", "))
		}
		choice := strings.TrimSpace(line)
		if choice == "" {
			continue
		}
		if idx, convErr := strconv.Atoi(choice); convErr == nil {
			if idx >= 1 && idx <= len(ids) {
				selected := ids[idx-1]
				return selected, wf.Jobs[selected], nil
			}
		} else if job, ok := wf.Jobs[choice]; ok && job != nil {
			return choice, job, nil
		}
		fmt.Fprintf(out, "Invalid selection %q. Enter a number 1-%d or a valid job ID.\n", choice, len(ids))
	}
}

func printDryRun(
	masker *workflow.MaskWriter,
	wf *workflow.Workflow,
	jobID string,
	job *workflow.Job,
	image string,
	envVars map[string]string,
	secretVars map[string]string,
	breakStep string,
	pauseOnFail bool,
) {
	w := masker
	fmt.Fprintf(w, "Workflow:      %s (%s)\n", wf.DisplayName(), wf.FilePath)
	fmt.Fprintf(w, "Job:           %s\n", jobID)
	fmt.Fprintf(w, "Image:         %s\n", image)
	fmt.Fprintf(w, "Pause on fail: %v\n", pauseOnFail)
	fmt.Fprintf(w, "Steps:         %d\n", len(job.Steps))
	if breakStep != "" {
		fmt.Fprintf(w, "Break:    %s\n", breakStep)
	}
	fmt.Fprintln(w, strings.Repeat("-", 50))

	baseEnv := make(map[string]string, len(envVars)+len(secretVars))
	for k, v := range envVars {
		baseEnv[k] = v
	}
	for k, v := range secretVars {
		baseEnv[k] = v
	}

	for i := range job.Steps {
		step := &job.Steps[i]
		cwd := workflow.EffectiveWorkingDir(wf, job, step, workflow.DefaultWorkspaceDir)
		effEnv := workflow.EffectiveEnv(wf, job, step, baseEnv)
		kind := "run"
		if step.Uses != "" {
			kind = "uses: " + step.Uses
		}
		breakMarker := ""
		if repl.MatchesBreak(breakStep, step) {
			breakMarker = " [BREAK]"
		}
		fmt.Fprintf(w, "[%d] %s (%s) cwd=%s env_keys=%d%s\n", step.Index, workflow.DisplayStepName(step), kind, cwd, len(effEnv), breakMarker)
		if strings.TrimSpace(step.If) != "" {
			fmt.Fprintf(w, "    if: %s\n", step.If)
		}
		if step.Run != "" {
			rendered := workflow.SubstituteVars(step.Run, effEnv, secretVars, workflow.DefaultWorkspaceDir)
			for _, line := range strings.Split(strings.TrimRight(rendered, "\n"), "\n") {
				fmt.Fprintf(w, "    | %s\n", line)
			}
		}
	}
}
