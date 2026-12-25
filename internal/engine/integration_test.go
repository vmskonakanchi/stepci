//go:build integration

package engine

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/vmskonakanchi/stepci/internal/workflow"
)

func TestDockerRunnerSnapshotAndRollbackIntegration(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()

	docker, err := NewDockerEngine()
	if err != nil {
		t.Fatalf("NewDockerEngine: %v", err)
	}
	defer docker.Close()

	if err := docker.Ping(ctx); err != nil {
		t.Fatalf("Docker daemon not reachable: %v", err)
	}

	var out bytes.Buffer
	defer docker.Cleanup(context.Background(), false, &out)

	repoDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(repoDir, "hello.txt"), []byte("hello from repo\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	wfYAML := `
name: Integration
jobs:
  test:
    runs-on: ubuntu-latest
    container: alpine:latest
    steps:
      - name: Create persistent file
        run: |
          cat hello.txt
          echo "step1-ok" > /github/workspace/step1.txt
          echo "FROM_STEP1=yes" >> "$GITHUB_ENV"
      - name: Fail with dirty state
        run: |
          echo "dirty" > /github/workspace/dirty.txt
          exit 1
`
	wfPath := filepath.Join(repoDir, "ci.yml")
	if err := os.WriteFile(wfPath, []byte(wfYAML), 0o644); err != nil {
		t.Fatal(err)
	}

	wf, err := workflow.LoadWorkflow(wfPath)
	if err != nil {
		t.Fatal(err)
	}
	_, job, err := wf.SelectJob("test")
	if err != nil {
		t.Fatal(err)
	}
	editor := workflow.NewSessionEditor(wf, "test")

	runner := NewSessionRunner(docker, wf, job, editor, "alpine:latest", repoDir, nil, nil, nil, &out)
	if err := runner.Init(ctx); err != nil {
		t.Fatalf("Init: %v", err)
	}

	// Step 1 succeeds and commits snapshot[1].
	res1, err := runner.RunStep(ctx, 0)
	if err != nil || res1.ExitCode != 0 {
		t.Fatalf("Step 1 failed: code=%d err=%v out=%s", res1.ExitCode, err, out.String())
	}
	if err := runner.CommitStep(ctx, 0); err != nil {
		t.Fatalf("CommitStep(0): %v", err)
	}

	// Step 2 creates dirty.txt and fails.
	res2, err := runner.RunStep(ctx, 1)
	if err != nil || res2.ExitCode != 1 {
		t.Fatalf("expected Step 2 exit code 1, got code=%d err=%v", res2.ExitCode, err)
	}

	// Roll back to snapshot before Step 2.
	if err := runner.RollbackToStep(ctx, 1); err != nil {
		t.Fatalf("RollbackToStep(1): %v", err)
	}

	// Edit Step 2 to verify step1.txt + FROM_STEP1 survived while dirty.txt was rolled back.
	editor.SetStepRun(1, `
test -f /github/workspace/step1.txt
test ! -f /github/workspace/dirty.txt
test "$FROM_STEP1" = "yes"
echo "rollback-verified"
`)

	res2Retry, err := runner.RunStep(ctx, 1)
	if err != nil || res2Retry.ExitCode != 0 {
		t.Fatalf("Step 2 retry failed: code=%d err=%v out=%s", res2Retry.ExitCode, err, out.String())
	}
	if !strings.Contains(out.String(), "rollback-verified") {
		t.Fatalf("expected rollback-verified in output:\n%s", out.String())
	}
}

func TestDockerRunnerGitHubOutputIntegration(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	docker, err := NewDockerEngine()
	if err != nil {
		t.Fatalf("NewDockerEngine: %v", err)
	}
	defer docker.Close()
	if err := docker.Ping(ctx); err != nil {
		t.Fatalf("Docker daemon not reachable: %v", err)
	}
	var out bytes.Buffer
	defer docker.Cleanup(context.Background(), false, &out)

	repoDir := t.TempDir()
	wfYAML := `
name: Outputs
jobs:
  test:
    runs-on: ubuntu-latest
    container: alpine:latest
    steps:
      - id: gen
        run: |
          echo "version=1.2.3" >> "$GITHUB_OUTPUT"
          echo "token=abc==" >> "$GITHUB_OUTPUT"
          {
            echo "notes<<EOF"
            echo "line 1"
            echo "EOF is not the end"
            echo "EOF"
          } >> "$GITHUB_OUTPUT"
          echo "version=9.9.9" >> "$GITHUB_OUTPUT"
      - id: use
        run: echo "got ${{ steps.gen.outputs.version }}"
`
	wfPath := filepath.Join(repoDir, "ci.yml")
	if err := os.WriteFile(wfPath, []byte(wfYAML), 0o644); err != nil {
		t.Fatal(err)
	}
	wf, err := workflow.LoadWorkflow(wfPath)
	if err != nil {
		t.Fatal(err)
	}
	_, job, err := wf.SelectJob("test")
	if err != nil {
		t.Fatal(err)
	}
	runner := NewSessionRunner(docker, wf, job, workflow.NewSessionEditor(wf, "test"), "alpine:latest", repoDir, nil, nil, nil, &out)
	if err := runner.Init(ctx); err != nil {
		t.Fatalf("Init: %v", err)
	}
	res, err := runner.RunStep(ctx, 0)
	if err != nil || res.ExitCode != 0 {
		t.Fatalf("step 1 failed: code=%d err=%v out=%s", res.ExitCode, err, out.String())
	}
	got := runner.StepOutputs(0)
	want := map[string]string{"version": "9.9.9", "token": "abc==", "notes": "line 1\nEOF is not the end"}
	for k, v := range want {
		if got[k] != v {
			t.Fatalf("output %q = %q, want %q (all: %v)", k, got[k], v, got)
		}
	}
	if err := runner.CommitStep(ctx, 0); err != nil {
		t.Fatal(err)
	}
	res, err = runner.RunStep(ctx, 1)
	if err != nil || res.ExitCode != 0 {
		t.Fatalf("step 2 failed: code=%d err=%v out=%s", res.ExitCode, err, out.String())
	}
	if !strings.Contains(out.String(), "got 9.9.9") {
		t.Fatalf("expected substituted output in step 2:\n%s", out.String())
	}
	// Outputs must not leak into the next step's file: step 2 wrote nothing.
	if left := runner.StepOutputs(1); len(left) != 0 {
		t.Fatalf("step 2 should have no outputs, got %v", left)
	}
}
