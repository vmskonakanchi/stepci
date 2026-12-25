package repl

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/vmskonakanchi/stepci/internal/engine"
	"github.com/vmskonakanchi/stepci/internal/workflow"
)

// Mirrors the v0.2 done criteria:
//  1. writes single-line and multiline values to $GITHUB_OUTPUT
//  2. reads ${{ steps.gen.outputs.* }}
//  3. fails intentionally
//  4. if: success()  -> skipped
//  5. if: failure()  -> runs
const e2eWorkflow = `name: e2e
on: push
jobs:
  build:
    runs-on: ubuntu-latest
    steps:
      - id: gen
        run: gen-outputs
      - name: read outputs
        run: read-outputs ${{ steps.gen.outputs.version }} ${{ steps.gen.outputs.notes }}
      - id: flaky
        name: fails on purpose
        run: flaky-exit-1
      - name: only on success
        if: success()
        run: step4-success-only
      - name: only on failure
        if: failure()
        run: step5-failure-only
`

type session struct {
	out     string
	err     error
	backend *mockBackend
	marks   []int
}

func (s *session) segment(i int) string { return s.out[s.marks[i]:s.marks[i+1]] }

func (s *session) ran(sub string) bool {
	for _, c := range s.backend.calls {
		if strings.Contains(c.script, sub) {
			return true
		}
	}
	return false
}

func runSession(t *testing.T, yml string, pause bool, cmds []string, edit func(string) string) *session {
	t.Helper()
	path := filepath.Join(t.TempDir(), "ci.yml")
	if err := os.WriteFile(path, []byte(yml), 0o644); err != nil {
		t.Fatal(err)
	}
	wf, err := workflow.LoadWorkflow(path)
	if err != nil {
		t.Fatal(err)
	}
	_, job, err := wf.SelectJob("build")
	if err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	backend := newMockBackend()
	backend.scriptOutputs = map[string]map[string]string{
		"gen-outputs":  {"version": "1.2.3", "notes": "line1\nline2"},
		"flaky-exit-1": {"stale": "old"},
		"flaky-fixed":  {"fresh": "new"},
	}
	editor := workflow.NewSessionEditor(wf, "build")
	runner := engine.NewSessionRunner(backend, wf, job, editor, "ubuntu:24.04", t.TempDir(), nil, nil, nil, &out)
	s := &session{backend: backend}
	idx := 0
	dbg, err := NewDebugger(DebuggerConfig{
		Runner: runner, Workflow: wf, Job: job, Editor: editor, Out: &out, PauseOnFail: pause,
		ReadLineFunc: func(_ string) (string, error) {
			s.marks = append(s.marks, out.Len())
			if idx >= len(cmds) {
				return "quit", nil
			}
			c := cmds[idx]
			idx++
			return c, nil
		},
		EditFunc: func(initial string) (string, error) { return edit(initial), nil },
	})
	if err != nil {
		t.Fatal(err)
	}
	defer dbg.Close()
	s.err = dbg.Run(context.Background())
	s.marks = append(s.marks, out.Len())
	s.out = out.String()
	return s
}

func fixFlaky(in string) string { return strings.ReplaceAll(in, "flaky-exit-1", "flaky-fixed") }

func TestE2EFailureSkipsSuccessStepAndRunsFailureStep(t *testing.T) {
	// Non-interactive: step 3 fails, step 4 (success()) is skipped, step 5 (failure()) runs.
	s := runSession(t, e2eWorkflow, false, nil, fixFlaky)

	if s.err == nil || !strings.Contains(s.err.Error(), "step 3") {
		t.Fatalf("expected a step 3 failure error, got %v\n%s", s.err, s.out)
	}
	if !s.ran("read-outputs 1.2.3 line1\nline2") {
		t.Fatalf("step 2 should see step 1's single-line and multiline outputs:\n%+v", s.backend.calls)
	}
	if s.ran("step4-success-only") {
		t.Fatal("step 4 (if: success()) must not run after a failure")
	}
	if !s.ran("step5-failure-only") {
		t.Fatalf("step 5 (if: failure()) must run after a failure:\n%s", s.out)
	}
	if !strings.Contains(s.out, "[skip] only on success — if: success() evaluated to false") {
		t.Fatalf("expected the skip log line:\n%s", s.out)
	}
	// Snapshots: baseline + steps 1, 2, 3 (failed, kept for continuity) + 5. Step 4 is skipped.
	if s.backend.nextImage != 5 {
		t.Fatalf("a skipped step must not be committed: got %d images, want 5", s.backend.nextImage)
	}
}

func TestE2EStepsWithoutIfAreSkippedAfterFailure(t *testing.T) {
	yml := strings.Replace(e2eWorkflow, "        if: success()\n", "", 1)
	s := runSession(t, yml, false, nil, fixFlaky)
	if s.ran("step4-success-only") {
		t.Fatal("a step with no if: must behave as if: success()")
	}
	if !strings.Contains(s.out, "[skip] only on success — if: success() evaluated to false") {
		t.Fatalf("expected skip line for the implicit condition:\n%s", s.out)
	}
}

func TestE2ERetryOfFailedStepUpdatesDownstreamConditions(t *testing.T) {
	// Step 3 fails, the user fixes and retries it, then continues. The job is now healthy,
	// so step 4 (success()) runs and step 5 (failure()) is skipped.
	s := runSession(t, e2eWorkflow, true, []string{"edit", "retry", "continue"}, fixFlaky)
	if s.err != nil && !errors.Is(s.err, ErrSessionAborted) {
		t.Fatalf("unexpected error: %v\n%s", s.err, s.out)
	}
	if !s.ran("step4-success-only") {
		t.Fatalf("step 4 must run once the retry succeeded:\n%s", s.out)
	}
	if s.ran("step5-failure-only") {
		t.Fatal("step 5 (if: failure()) must be skipped after a successful retry")
	}
	if !strings.Contains(s.out, "[skip] only on failure — if: failure() evaluated to false") {
		t.Fatalf("expected skip line for step 5:\n%s", s.out)
	}
	if strings.Contains(s.out, "stale") {
		t.Fatalf("stale outputs from the failed attempt leaked:\n%s", s.out)
	}
}

func TestE2EProceedPastFailureThenRollbackAfterSkippedStep(t *testing.T) {
	// Proceed past the failed step 3. Step 4 is skipped, step 5 runs and fails. A rollback at
	// step 5 needs a snapshot that exists even though step 4 never committed.
	yml := strings.Replace(e2eWorkflow, "run: step5-failure-only", "run: step5-exit-1", 1)
	s := runSession(t, yml, true, []string{"continue", "y", "rollback", "show"}, fixFlaky)
	if strings.Contains(s.out, "rollback error") {
		t.Fatalf("rollback after a skipped step failed:\n%s", s.out)
	}
	if !strings.Contains(s.out, "Restored clean state before Step 5") {
		t.Fatalf("expected step 5 rollback:\n%s", s.out)
	}
	if s.ran("step4-success-only") {
		t.Fatal("step 4 must be skipped")
	}
}

func TestBreakpointBeforeSkippedStepPausesThenSkipsWithoutCommit(t *testing.T) {
	path := filepath.Join(t.TempDir(), "ci.yml")
	if err := os.WriteFile(path, []byte(e2eWorkflow), 0o644); err != nil {
		t.Fatal(err)
	}
	wf, err := workflow.LoadWorkflow(path)
	if err != nil {
		t.Fatal(err)
	}
	_, job, _ := wf.SelectJob("build")
	var out bytes.Buffer
	backend := newMockBackend()
	editor := workflow.NewSessionEditor(wf, "build")
	runner := engine.NewSessionRunner(backend, wf, job, editor, "ubuntu:24.04", t.TempDir(), nil, nil, nil, &out)
	// Step 3 fails: proceed past it. The break before step 4 pauses; `next` skips it
	// (success() is false), then `continue` runs step 5 (failure()).
	cmds := []string{"continue", "y", "next", "continue"}
	idx := 0
	dbg, err := NewDebugger(DebuggerConfig{
		Runner: runner, Workflow: wf, Job: job, Editor: editor, Out: &out,
		PauseOnFail: true, BreakStep: "only on success",
		ReadLineFunc: func(string) (string, error) {
			if idx >= len(cmds) {
				return "quit", nil
			}
			c := cmds[idx]
			idx++
			return c, nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer dbg.Close()
	if err := dbg.Run(context.Background()); err != nil && !errors.Is(err, ErrSessionAborted) {
		t.Fatalf("Run: %v\n%s", err, out.String())
	}
	text := out.String()
	if !strings.Contains(text, "PAUSED BEFORE STEP 4") {
		t.Fatalf("expected a pause before step 4:\n%s", text)
	}
	if !strings.Contains(text, "[skip] only on success") {
		t.Fatalf("`next` at a breakpoint must skip a false condition:\n%s", text)
	}
	for _, c := range backend.calls {
		if strings.Contains(c.script, "step4-success-only") {
			t.Fatal("step 4 must not run")
		}
	}
	ran5 := false
	for _, c := range backend.calls {
		ran5 = ran5 || strings.Contains(c.script, "step5-failure-only")
	}
	if !ran5 {
		t.Fatalf("step 5 must run:\n%s", text)
	}
	if backend.nextImage != 5 {
		t.Fatalf("skipped step must not commit: got %d images, want 5", backend.nextImage)
	}
}

func TestInvalidIfExpressionFailsBeforeStartingContainer(t *testing.T) {
	yml := strings.Replace(e2eWorkflow, "if: success()", "if: contains(env.A, 'x')", 1)
	s := runSession(t, yml, false, nil, fixFlaky)
	if s.err == nil || !strings.Contains(s.err.Error(), "unsupported function") || !strings.Contains(s.err.Error(), "step 4") {
		t.Fatalf("expected a step 4 parse error, got %v", s.err)
	}
	if len(s.backend.calls) != 0 || s.backend.nextContainer != 0 {
		t.Fatal("no container should start when an if: expression is invalid")
	}
}
