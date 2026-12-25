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

const outputsWorkflow = `name: outputs
on: push
jobs:
  build:
    runs-on: ubuntu-latest
    steps:
      - id: gen
        run: gen-outputs
      - name: use
        run: echo version=${{ steps.gen.outputs.version }} missing=[${{ steps.gen.outputs.nope }}]
        working-directory: ${{ steps.gen.outputs.dir }}
        env:
          TOK: ${{ steps.gen.outputs.token }}
      - id: flaky
        run: flaky-exit-1
`

func TestStepOutputsFlowRetryAndRollback(t *testing.T) {
	wfPath := filepath.Join(t.TempDir(), "ci.yml")
	if err := os.WriteFile(wfPath, []byte(outputsWorkflow), 0o644); err != nil {
		t.Fatal(err)
	}
	wf, err := workflow.LoadWorkflow(wfPath)
	if err != nil {
		t.Fatal(err)
	}
	_, job, err := wf.SelectJob("build")
	if err != nil {
		t.Fatal(err)
	}

	var out bytes.Buffer
	secrets := map[string]string{"API_KEY": "super-secret-value"}
	masker := workflow.NewMaskWriter(&out, workflow.CollectSecretValues(secrets))
	editor := workflow.NewSessionEditor(wf, "build")
	backend := newMockBackend()
	backend.scriptOutputs = map[string]map[string]string{
		"gen-outputs":  {"version": "1.2.3", "token": "abc==", "dir": "pkg/api", "key": "super-secret-value"},
		"flaky-exit-1": {"stale": "old-value"},
		"flaky-ok":     {"fresh": "new-value"},
	}
	runner := engine.NewSessionRunner(backend, wf, job, editor, "ubuntu:24.04", t.TempDir(), nil, secrets, masker, &out)

	// show (stale present) -> rollback -> show (cleared) -> edit -> retry -> show (only fresh) -> continue
	cmds := []string{"show", "rollback", "show", "edit", "retry", "show", "continue"}
	marks := make([]int, 0, len(cmds)+1)
	idx := 0
	dbg, err := NewDebugger(DebuggerConfig{
		Runner: runner, Workflow: wf, Job: job, Editor: editor, Masker: masker, Out: &out,
		PauseOnFail: true,
		ReadLineFunc: func(_ string) (string, error) {
			marks = append(marks, out.Len())
			if idx >= len(cmds) {
				return "quit", nil
			}
			c := cmds[idx]
			idx++
			return c, nil
		},
		EditFunc: func(initial string) (string, error) {
			return strings.ReplaceAll(initial, "flaky-exit-1", "flaky-ok"), nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer dbg.Close()
	if err := dbg.Run(context.Background()); err != nil && !errors.Is(err, ErrSessionAborted) {
		t.Fatalf("Run failed: %v\n%s", err, out.String())
	}
	marks = append(marks, out.Len())
	text := out.String()
	seg := func(i int) string { return text[marks[i]:marks[i+1]] }

	// Step 2 saw step 1's outputs in run, env, and working-directory.
	var useCall *execCall
	for i := range backend.calls {
		if strings.Contains(backend.calls[i].script, "echo version=") {
			useCall = &backend.calls[i]
		}
	}
	if useCall == nil {
		t.Fatalf("step 2 never ran:\n%s", text)
	}
	if want := "echo version=1.2.3 missing=[]"; strings.TrimSpace(useCall.script) != want {
		t.Fatalf("run substitution: got %q want %q", useCall.script, want)
	}
	if useCall.workDir != "/github/workspace/pkg/api" {
		t.Fatalf("working-directory substitution: got %q", useCall.workDir)
	}
	if !containsString(useCall.env, "TOK=abc==") {
		t.Fatalf("env substitution (value with '='): got %v", useCall.env)
	}

	if !strings.Contains(seg(0), "stale=old-value") {
		t.Fatalf("expected the failed step's outputs in show:\n%s", seg(0))
	}
	if strings.Contains(seg(2), "Outputs:") || strings.Contains(seg(2), "stale") {
		t.Fatalf("rollback must clear the step's outputs:\n%s", seg(2))
	}
	if strings.Contains(seg(5), "stale") || !strings.Contains(seg(5), "fresh=new-value") {
		t.Fatalf("retry must replace stale outputs with fresh ones:\n%s", seg(5))
	}
	if strings.Contains(text, "super-secret-value") {
		t.Fatalf("secret leaked:\n%s", text)
	}
}

func TestStepWithoutIDDiscardsOutputsWithWarning(t *testing.T) {
	wfPath := filepath.Join(t.TempDir(), "ci.yml")
	src := "name: x\non: push\njobs:\n  build:\n    runs-on: ubuntu-latest\n    steps:\n      - run: gen-outputs\n"
	if err := os.WriteFile(wfPath, []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	wf, err := workflow.LoadWorkflow(wfPath)
	if err != nil {
		t.Fatal(err)
	}
	_, job, _ := wf.SelectJob("build")
	var out bytes.Buffer
	backend := newMockBackend()
	backend.scriptOutputs = map[string]map[string]string{"gen-outputs": {"a": "1"}}
	runner := engine.NewSessionRunner(backend, wf, job, workflow.NewSessionEditor(wf, "build"),
		"ubuntu:24.04", t.TempDir(), nil, nil, nil, &out)
	if err := runner.Init(context.Background()); err != nil {
		t.Fatal(err)
	}
	if _, err := runner.RunStep(context.Background(), 0); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "has no `id:`") {
		t.Fatalf("expected missing-id warning:\n%s", out.String())
	}
	if got := runner.StepOutputs(0); got != nil {
		t.Fatalf("outputs without id must be discarded, got %v", got)
	}

	// A step with no outputs and no id stays silent.
	backend.scriptOutputs = nil
	out.Reset()
	if _, err := runner.RunStep(context.Background(), 0); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(out.String(), "has no `id:`") {
		t.Fatalf("warning must only appear when the file is non-empty:\n%s", out.String())
	}
}

func containsString(list []string, want string) bool {
	for _, s := range list {
		if s == want {
			return true
		}
	}
	return false
}
