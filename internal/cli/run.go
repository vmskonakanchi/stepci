package cli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/spf13/cobra"
	"github.com/vmskonakanchi/stepci/internal/engine"
	"github.com/vmskonakanchi/stepci/internal/repl"
	"github.com/vmskonakanchi/stepci/internal/workflow"
)

// RunOptions holds CLI flags for `stepci run`.
type RunOptions struct {
	WorkflowPath string
	JobID        string
	PauseOnFail  bool
	BreakStep    string
	Keep         bool
	DryRun       bool
	Image        string
	WorkspaceDir string
	EnvFiles     []string
	SecretFiles  []string
}

// NewRootCmd builds the top-level `stepci` CLI command.
func NewRootCmd() *cobra.Command {
	root := &cobra.Command{
		Use:   "stepci",
		Short: "Interactive local CI/CD step-debugger for GitHub Actions",
		Long:  "Run GitHub Actions workflows locally in Docker with per-step snapshots, breakpoints, pause-on-fail, live step editing, and YAML diff export.",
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

	cmd.Flags().StringVar(&opts.JobID, "job", "", "Job ID from the workflow to execute (required if multiple jobs exist)")
	cmd.Flags().BoolVar(&opts.PauseOnFail, "pause-on-fail", false, "Pause and open the debugger REPL when any step fails")
	cmd.Flags().StringVar(&opts.BreakStep, "break", "", "Pause before a specific step (by step name, substring, or 1-based step number)")
	cmd.Flags().BoolVar(&opts.Keep, "keep", false, "Keep temporary containers and snapshot images after exit")
	cmd.Flags().BoolVar(&opts.DryRun, "dry-run", false, "Parse the workflow, resolve image/env/steps, and print the execution plan without starting Docker")
	cmd.Flags().StringVar(&opts.Image, "image", "", "Override the Docker runner image (e.g. ubuntu:24.04 or golang:1.23)")
	cmd.Flags().StringVar(&opts.WorkspaceDir, "workspace", ".", "Local repository directory to copy into /github/workspace")
	cmd.Flags().StringSliceVar(&opts.EnvFiles, "env-file", nil, "Path to .env file(s) to load (defaults to .env if present)")
	cmd.Flags().StringSliceVar(&opts.SecretFiles, "secret-file", nil, "Path to .secrets file(s) to load and mask (defaults to .secrets if present)")

	return cmd
}

func executeRun(opts *RunOptions) error {
	wf, err := workflow.LoadWorkflow(opts.WorkflowPath)
	if err != nil {
		return err
	}

	jobID, job, err := wf.SelectJob(opts.JobID)
	if err != nil {
		return err
	}

	image, err := workflow.ResolveImage(job, opts.Image)
	if err != nil {
		return err
	}

	envVars, secretVars, err := workflow.LoadEnvAndSecrets(opts.EnvFiles, opts.SecretFiles)
	if err != nil {
		return err
	}

	masker := workflow.NewMaskWriter(os.Stdout, workflow.CollectSecretValues(secretVars))
	defer masker.Flush()

	if opts.DryRun {
		printDryRun(masker, wf, jobID, job, image, envVars, secretVars, opts.BreakStep)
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
		PauseOnFail: opts.PauseOnFail,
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

func printDryRun(
	masker *workflow.MaskWriter,
	wf *workflow.Workflow,
	jobID string,
	job *workflow.Job,
	image string,
	envVars map[string]string,
	secretVars map[string]string,
	breakStep string,
) {
	w := masker
	fmt.Fprintf(w, "Workflow: %s (%s)\n", wf.DisplayName(), wf.FilePath)
	fmt.Fprintf(w, "Job:      %s\n", jobID)
	fmt.Fprintf(w, "Image:    %s\n", image)
	fmt.Fprintf(w, "Steps:    %d\n", len(job.Steps))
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
		if step.Run != "" {
			rendered := workflow.SubstituteVars(step.Run, effEnv, secretVars, workflow.DefaultWorkspaceDir)
			for _, line := range strings.Split(strings.TrimRight(rendered, "\n"), "\n") {
				fmt.Fprintf(w, "    | %s\n", line)
			}
		}
	}
}
