package engine

import (
	"context"
	"fmt"
	"io"
	"sort"
	"strings"
	"sync"

	"github.com/vmskonakanchi/stepci/internal/workflow"
)

// Backend abstracts Docker operations so SessionRunner can be tested with mocks or real Docker.
type Backend interface {
	EnsureImage(ctx context.Context, image string, logOut io.Writer) error
	StartContainer(ctx context.Context, image, workDir string, env []string) (string, error)
	CopyWorkspace(ctx context.Context, containerID, srcDir, destDir string) error
	ExecStep(ctx context.Context, containerID, script, shellSpec, workDir string, env []string, stdout, stderr io.Writer) (int, error)
	ReadAndResetGitHubFiles(ctx context.Context, containerID string) (GitHubFiles, error)
	CommitSnapshot(ctx context.Context, containerID, comment string) (string, error)
	RemoveContainer(ctx context.Context, containerID string) error
	OpenInteractiveShell(ctx context.Context, containerID, workDir string, env []string) error
	Cleanup(ctx context.Context, keep bool, out io.Writer)
}

// GitHubFiles holds the changes a step made through the $GITHUB_ENV, $GITHUB_PATH, and
// $GITHUB_OUTPUT command files.
type GitHubFiles struct {
	Env    map[string]string
	Path   []string
	Output map[string]string
}

// StepResult captures the outcome and metadata of a single step execution.
type StepResult struct {
	StepIndex  int
	ExitCode   int
	Err        error
	Script     string
	Env        map[string]string
	WorkingDir string
	BuiltIn    bool
	StdoutTail string
	StderrTail string
	OutputTail string
}

// FailureReason returns a concise, masked summary of why the step failed.
func (r *StepResult) FailureReason() string {
	if r == nil {
		return ""
	}
	var parts []string
	if r.Err != nil {
		parts = append(parts, r.Err.Error())
	}
	tail := strings.TrimSpace(r.StderrTail)
	if tail == "" {
		tail = strings.TrimSpace(r.OutputTail)
	}
	if tail != "" {
		lines := lastNonEmptyLines(tail, 10)
		if len(lines) > 0 {
			parts = append(parts, strings.Join(lines, "\n"))
		}
	}
	if len(parts) == 0 {
		return fmt.Sprintf("(step exited with code %d and produced no output)", r.ExitCode)
	}
	return strings.Join(parts, "\n")
}

func lastNonEmptyLines(s string, maxLines int) []string {
	raw := strings.Split(strings.ReplaceAll(s, "\r\n", "\n"), "\n")
	var nonEmpty []string
	for _, line := range raw {
		if strings.TrimSpace(line) != "" {
			nonEmpty = append(nonEmpty, line)
		}
	}
	if len(nonEmpty) > maxLines {
		return nonEmpty[len(nonEmpty)-maxLines:]
	}
	return nonEmpty
}

// tailBuffer is a thread-safe bounded buffer retaining the most recent maxBytes written.
type tailBuffer struct {
	mu       sync.Mutex
	maxBytes int
	buf      []byte
}

func newTailBuffer(maxBytes int) *tailBuffer {
	return &tailBuffer{maxBytes: maxBytes}
}

func (t *tailBuffer) Write(p []byte) (int, error) {
	t.mu.Lock()
	defer t.mu.Unlock()

	if len(p) >= t.maxBytes {
		t.buf = append(t.buf[:0], p[len(p)-t.maxBytes:]...)
		return len(p), nil
	}
	t.buf = append(t.buf, p...)
	if len(t.buf) > t.maxBytes {
		excess := len(t.buf) - t.maxBytes
		copy(t.buf, t.buf[excess:])
		t.buf = t.buf[:t.maxBytes]
	}
	return len(p), nil
}

func (t *tailBuffer) String() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return string(t.buf)
}

// SessionRunner orchestrates container lifecycle, per-step snapshots, execution, and rollback.
type SessionRunner struct {
	backend     Backend
	wf          *workflow.Workflow
	job         *workflow.Job
	editor      *workflow.SessionEditor
	image       string
	hostWorkDir string
	baseEnv     map[string]string
	secrets     map[string]string
	masker      *workflow.MaskWriter
	out         io.Writer

	containerID string
	dirty       bool
	snapshots   map[int]Snapshot
	outputs     workflow.StepOutputs
	records     map[int]workflow.StepStatus // result of each step that has run or been skipped

	pendingEnv         map[string]string
	pendingPathEntries []string
	basePath           string
}

// NewSessionRunner constructs a runner for a single workflow job.
func NewSessionRunner(
	backend Backend,
	wf *workflow.Workflow,
	job *workflow.Job,
	editor *workflow.SessionEditor,
	image string,
	hostWorkDir string,
	envVars map[string]string,
	secretVars map[string]string,
	masker *workflow.MaskWriter,
	out io.Writer,
) *SessionRunner {
	baseEnv := make(map[string]string, len(envVars)+len(secretVars))
	for k, v := range envVars {
		baseEnv[k] = v
	}
	for k, v := range secretVars {
		baseEnv[k] = v
	}

	return &SessionRunner{
		backend:     backend,
		wf:          wf,
		job:         job,
		editor:      editor,
		image:       image,
		hostWorkDir: hostWorkDir,
		baseEnv:     baseEnv,
		secrets:     secretVars,
		masker:      masker,
		out:         out,
		snapshots:   make(map[int]Snapshot),
		outputs:     make(workflow.StepOutputs),
		records:     make(map[int]workflow.StepStatus),
		pendingEnv:  make(map[string]string),
	}
}

// Init pulls the image, boots the base container, copies the workspace, and takes Snapshot[0].
func (r *SessionRunner) Init(ctx context.Context) error {
	if err := r.backend.EnsureImage(ctx, r.image, r.out); err != nil {
		return err
	}

	cid, err := r.backend.StartContainer(ctx, r.image, workflow.DefaultWorkspaceDir, nil)
	if err != nil {
		return err
	}
	r.containerID = cid

	// Capture container's default PATH so GITHUB_PATH prepends cleanly.
	var pathBuf strings.Builder
	if code, err := r.backend.ExecStep(ctx, cid, "printf '%s' \"$PATH\"", "sh", "/", nil, &pathBuf, io.Discard); err == nil && code == 0 {
		r.basePath = strings.TrimSpace(pathBuf.String())
	}

	if err := r.backend.CopyWorkspace(ctx, cid, r.hostWorkDir, workflow.DefaultWorkspaceDir); err != nil {
		return err
	}

	imgID, err := r.backend.CommitSnapshot(ctx, cid, "stepci: pre-step 1 baseline")
	if err != nil {
		return err
	}

	r.snapshots[0] = Snapshot{
		StepIndex:   0,
		ImageID:     imgID,
		Env:         cloneEnvMap(r.baseEnv),
		PathEntries: nil,
	}
	r.pendingEnv = cloneEnvMap(r.baseEnv)
	r.pendingPathEntries = nil
	r.dirty = false
	return nil
}

// ContainerID returns the currently active container ID.
func (r *SessionRunner) ContainerID() string {
	return r.containerID
}

// IsDirty reports whether the active container has uncommitted changes from a step run.
func (r *SessionRunner) IsDirty() bool {
	return r.dirty
}

// StepEnvAndCwd returns the effective masked-ready env map and working directory for stepIdx.
func (r *SessionRunner) StepEnvAndCwd(stepIdx int) (map[string]string, string) {
	step := &r.job.Steps[stepIdx]

	base := cloneEnvMap(r.pendingEnv)
	if r.dirty {
		// When dirty, baseEnv + pendingEnv reflects the step's runtime env.
	} else if snap, ok := r.snapshots[stepIdx]; ok {
		base = cloneEnvMap(snap.Env)
	}

	eff := workflow.EffectiveEnv(r.wf, r.job, step, base)
	eff["CI"] = "true"
	eff["GITHUB_ACTIONS"] = "true"
	eff["GITHUB_WORKSPACE"] = workflow.DefaultWorkspaceDir
	eff["GITHUB_ENV"] = githubEnvFilePath
	eff["GITHUB_PATH"] = githubPathFilePath
	eff["GITHUB_OUTPUT"] = githubOutputFilePath

	// Expand ${{ ... }} inside env values too.
	vars := workflow.Vars{Env: eff, Secrets: r.secrets, Workspace: workflow.DefaultWorkspaceDir, Steps: r.outputs}
	for k, v := range eff {
		eff[k] = vars.Substitute(v)
	}

	pathEntries := r.pendingPathEntries
	if !r.dirty {
		if snap, ok := r.snapshots[stepIdx]; ok {
			pathEntries = snap.PathEntries
		}
	}
	if len(pathEntries) > 0 {
		parts := append([]string(nil), pathEntries...)
		if r.basePath != "" {
			parts = append(parts, r.basePath)
		}
		eff["PATH"] = strings.Join(parts, ":")
	}

	cwd := workflow.EffectiveWorkingDirExpand(r.wf, r.job, step, workflow.DefaultWorkspaceDir, vars.Substitute)
	return eff, cwd
}

// RunStep executes stepIdx in the active container without committing yet, and records
// its outcome and conclusion for later `if:` evaluation.
func (r *SessionRunner) RunStep(ctx context.Context, stepIdx int) (*StepResult, error) {
	// A re-run must not leave the previous attempt's result behind.
	delete(r.records, stepIdx)
	res, err := r.runStep(ctx, stepIdx)
	if err == nil && res != nil {
		r.recordResult(stepIdx, res.ExitCode != 0 || res.Err != nil)
	}
	return res, err
}

func (r *SessionRunner) recordResult(stepIdx int, failed bool) {
	outcome := workflow.StatusSuccess
	if failed {
		outcome = workflow.StatusFailure
	}
	conclusion := outcome
	if failed && r.job.Steps[stepIdx].ContinueOnError {
		conclusion = workflow.StatusSuccess
	}
	r.records[stepIdx] = workflow.StepStatus{Outcome: outcome, Conclusion: conclusion}
}

func (r *SessionRunner) runStep(ctx context.Context, stepIdx int) (*StepResult, error) {
	step := &r.job.Steps[stepIdx]
	effEnv, cwd := r.StepEnvAndCwd(stepIdx)
	// A re-run must never see outputs left over from an earlier attempt of this step.
	r.outputs.Clear(step.ID)

	if step.Uses != "" {
		if workflow.IsCheckoutAction(step.Uses) {
			fmt.Fprintf(r.out, "  [built-in] %s -> workspace synced at %s\n", step.Uses, workflow.DefaultWorkspaceDir)
			r.dirty = true
			return &StepResult{
				StepIndex:  stepIdx,
				ExitCode:   0,
				Env:        effEnv,
				WorkingDir: cwd,
				BuiltIn:    true,
			}, nil
		}
		err := fmt.Errorf("step %d (%s) uses %q, which is not supported in v0.1 (only run: steps and actions/checkout are supported)",
			step.Index, workflow.DisplayStepName(step), step.Uses)
		r.dirty = true
		return &StepResult{
			StepIndex:  stepIdx,
			ExitCode:   1,
			Err:        err,
			Env:        effEnv,
			WorkingDir: cwd,
		}, nil
	}

	rawScript := r.editor.GetStepRun(stepIdx)
	script := workflow.Vars{Env: effEnv, Secrets: r.secrets, Workspace: workflow.DefaultWorkspaceDir, Steps: r.outputs}.Substitute(rawScript)
	shellSpec := workflow.EffectiveShell(r.wf, r.job, step)

	outTail := newTailBuffer(8192)
	errTail := newTailBuffer(8192)
	combinedTail := newTailBuffer(8192)

	outDst := r.out
	if outDst == nil {
		outDst = io.Discard
	}
	secretVals := workflow.CollectSecretValues(r.secrets)
	stdoutMask := workflow.NewMaskWriter(io.MultiWriter(outDst, outTail, combinedTail), secretVals)
	stderrMask := workflow.NewMaskWriter(io.MultiWriter(outDst, errTail, combinedTail), secretVals)

	exitCode, err := r.backend.ExecStep(ctx, r.containerID, script, shellSpec, cwd, envMapToSlice(effEnv), stdoutMask, stderrMask)
	_ = stdoutMask.Flush()
	_ = stderrMask.Flush()
	r.dirty = true

	if err != nil {
		return &StepResult{
			StepIndex:  stepIdx,
			ExitCode:   exitCode,
			Err:        err,
			Script:     rawScript,
			Env:        effEnv,
			WorkingDir: cwd,
			StdoutTail: outTail.String(),
			StderrTail: errTail.String(),
			OutputTail: combinedTail.String(),
		}, nil
	}

	// Capture any GITHUB_ENV / GITHUB_PATH updates written during this step.
	files, ghErr := r.backend.ReadAndResetGitHubFiles(ctx, r.containerID)
	if ghErr == nil {
		for k, v := range files.Env {
			r.pendingEnv[k] = v
		}
		if len(files.Path) > 0 {
			// Prepend new entries in reverse or order? GitHub Actions prepends later lines on top; keep order clean.
			r.pendingPathEntries = append(files.Path, r.pendingPathEntries...)
		}
		switch {
		case step.ID != "":
			r.outputs.Set(step.ID, files.Output)
		case len(files.Output) > 0:
			fmt.Fprintf(r.out, "  ⚠ Step %d wrote to $GITHUB_OUTPUT but has no `id:`; its outputs are discarded.\n", step.Index)
		}
	}
	return &StepResult{
		StepIndex:  stepIdx,
		ExitCode:   exitCode,
		Script:     rawScript,
		Env:        effEnv,
		WorkingDir: cwd,
		StdoutTail: outTail.String(),
		StderrTail: errTail.String(),
		OutputTail: combinedTail.String(),
	}, nil
}

// CommitStep saves the current container state as Snapshot[stepIdx+1].
func (r *SessionRunner) CommitStep(ctx context.Context, stepIdx int) error {
	step := &r.job.Steps[stepIdx]
	comment := fmt.Sprintf("stepci: after step %d (%s)", step.Index, workflow.DisplayStepName(step))
	imgID, err := r.backend.CommitSnapshot(ctx, r.containerID, comment)
	if err != nil {
		return err
	}

	r.snapshots[stepIdx+1] = Snapshot{
		StepIndex:   stepIdx + 1,
		ImageID:     imgID,
		Env:         cloneEnvMap(r.pendingEnv),
		PathEntries: append([]string(nil), r.pendingPathEntries...),
	}
	r.dirty = false
	return nil
}

// RollbackToStep discards the dirty container and boots a fresh container from Snapshot[stepIdx].
func (r *SessionRunner) RollbackToStep(ctx context.Context, stepIdx int) error {
	snap, ok := r.snapshots[stepIdx]
	if !ok {
		return fmt.Errorf("no snapshot available before step %d", stepIdx+1)
	}
	r.outputs.Clear(r.job.Steps[stepIdx].ID)
	delete(r.records, stepIdx)

	if r.containerID != "" {
		_ = r.backend.RemoveContainer(ctx, r.containerID)
		r.containerID = ""
	}

	cid, err := r.backend.StartContainer(ctx, snap.ImageID, workflow.DefaultWorkspaceDir, nil)
	if err != nil {
		return fmt.Errorf("restore snapshot for step %d: %w", stepIdx+1, err)
	}

	r.containerID = cid
	r.pendingEnv = cloneEnvMap(snap.Env)
	r.pendingPathEntries = append([]string(nil), snap.PathEntries...)
	r.dirty = false
	return nil
}

// ValidateConditions parses every step's `if:` so a syntax error is reported before any
// container starts.
func (r *SessionRunner) ValidateConditions() error {
	for i := range r.job.Steps {
		step := &r.job.Steps[i]
		if strings.TrimSpace(step.If) == "" {
			continue
		}
		if _, err := workflow.ParseCondition(step.If); err != nil {
			return fmt.Errorf("step %d (%s): %w", step.Index, workflow.DisplayStepName(step), err)
		}
	}
	return nil
}

// JobFailed reports whether any step before stepIdx has a failure conclusion.
func (r *SessionRunner) JobFailed(stepIdx int) bool {
	for i, st := range r.records {
		if i < stepIdx && st.Conclusion == workflow.StatusFailure {
			return true
		}
	}
	return false
}

// ShouldRun evaluates the step's `if:` against the job state so far. A step without `if:`
// behaves as `if: success()`. When the step must be skipped, reason explains why.
func (r *SessionRunner) ShouldRun(stepIdx int) (run bool, reason string, err error) {
	step := &r.job.Steps[stepIdx]
	src := strings.TrimSpace(step.If)
	if src == "" {
		src = "success()"
	}
	cond, err := workflow.ParseCondition(src)
	if err != nil {
		return false, "", fmt.Errorf("step %d (%s): %w", step.Index, workflow.DisplayStepName(step), err)
	}
	env, _ := r.StepEnvAndCwd(stepIdx)
	steps := make(map[string]workflow.StepStatus)
	for i, st := range r.records {
		if i < stepIdx && r.job.Steps[i].ID != "" {
			steps[r.job.Steps[i].ID] = st
		}
	}
	ok := cond.Eval(&workflow.EvalContext{
		Failed:  r.JobFailed(stepIdx),
		Env:     env,
		Outputs: r.outputs,
		Steps:   steps,
	})
	if ok {
		return true, "", nil
	}
	return false, fmt.Sprintf("if: %s evaluated to false", cond.Source), nil
}

// SkipStep records stepIdx as skipped without running or committing it. The container is
// unchanged, so the next step's snapshot reuses this step's image.
func (r *SessionRunner) SkipStep(stepIdx int, reason string) {
	step := &r.job.Steps[stepIdx]
	fmt.Fprintf(r.out, "[skip] %s — %s\n", workflow.DisplayStepName(step), reason)
	r.outputs.Clear(step.ID)
	r.records[stepIdx] = workflow.StepStatus{Outcome: workflow.StatusSkipped, Conclusion: workflow.StatusSkipped}
	if snap, ok := r.snapshots[stepIdx]; ok {
		r.snapshots[stepIdx+1] = Snapshot{
			StepIndex:   stepIdx + 1,
			ImageID:     snap.ImageID,
			Env:         cloneEnvMap(r.pendingEnv),
			PathEntries: append([]string(nil), r.pendingPathEntries...),
		}
	}
}

// StepOutputs returns a copy of the outputs recorded for stepIdx, or nil if there are none.
func (r *SessionRunner) StepOutputs(stepIdx int) map[string]string {
	return r.outputs.Snapshot(r.job.Steps[stepIdx].ID)
}

// OpenShell launches an interactive shell inside the current container at stepIdx's env/cwd.
func (r *SessionRunner) OpenShell(ctx context.Context, stepIdx int) error {
	effEnv, cwd := r.StepEnvAndCwd(stepIdx)
	return r.backend.OpenInteractiveShell(ctx, r.containerID, cwd, envMapToSlice(effEnv))
}

func envMapToSlice(m map[string]string) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	out := make([]string, 0, len(keys))
	for _, k := range keys {
		out = append(out, k+"="+m[k])
	}
	return out
}
