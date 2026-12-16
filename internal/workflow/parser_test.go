package workflow

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLoadWorkflowAndPrecedence(t *testing.T) {
	wfPath := filepath.Join("..", "..", "testdata", "workflows", "sample_ci.yml")
	wf, err := LoadWorkflow(wfPath)
	if err != nil {
		t.Fatalf("LoadWorkflow failed: %v", err)
	}

	if wf.Name != "Sample CI" {
		t.Fatalf("expected workflow name 'Sample CI', got %q", wf.Name)
	}

	jobID, buildJob, err := wf.SelectJob("build")
	if err != nil {
		t.Fatalf("SelectJob(build) failed: %v", err)
	}
	if jobID != "build" || len(buildJob.Steps) != 4 {
		t.Fatalf("unexpected build job: id=%q steps=%d", jobID, len(buildJob.Steps))
	}

	img, err := ResolveImage(buildJob, "")
	if err != nil || img != "ubuntu:24.04" {
		t.Fatalf("expected ubuntu:24.04, got %q (err=%v)", img, err)
	}

	_, lintJob, err := wf.SelectJob("lint")
	if err != nil {
		t.Fatalf("SelectJob(lint) failed: %v", err)
	}
	lintImg, err := ResolveImage(lintJob, "")
	if err != nil || lintImg != "golang:1.23" {
		t.Fatalf("expected golang:1.23 from container:, got %q (err=%v)", lintImg, err)
	}

	overrideImg, err := ResolveImage(lintJob, "alpine:3.20")
	if err != nil || overrideImg != "alpine:3.20" {
		t.Fatalf("expected --image override alpine:3.20, got %q (err=%v)", overrideImg, err)
	}

	if !IsCheckoutAction(buildJob.Steps[0].Uses) {
		t.Fatalf("expected step 1 to be recognized as checkout action, got %q", buildJob.Steps[0].Uses)
	}

	effEnv := EffectiveEnv(wf, buildJob, &buildJob.Steps[2], map[string]string{"FROM_FILE": "yes"})
	if effEnv["GLOBAL_FLAG"] != "1" || effEnv["SHARED_VAR"] != "from-step" || effEnv["FROM_FILE"] != "yes" {
		t.Fatalf("unexpected effective env: %+v", effEnv)
	}

	wd2 := EffectiveWorkingDir(wf, buildJob, &buildJob.Steps[2], DefaultWorkspaceDir)
	if wd2 != "/github/workspace/app" {
		t.Fatalf("expected /github/workspace/app, got %q", wd2)
	}

	wd3 := EffectiveWorkingDir(wf, buildJob, &buildJob.Steps[3], DefaultWorkspaceDir)
	if wd3 != "/custom/dir" {
		t.Fatalf("expected /custom/dir, got %q", wd3)
	}

	sub := SubstituteVars("pw=${{ secrets.DB_PASSWORD }} dir=${{ github.workspace }} flag=${{ env.GLOBAL_FLAG }}",
		effEnv, map[string]string{"DB_PASSWORD": "s3cr3t"}, DefaultWorkspaceDir)
	if sub != "pw=s3cr3t dir=/github/workspace flag=1" {
		t.Fatalf("unexpected substitution: %q", sub)
	}
}

func TestSessionEditorDiffAndExportPreservesComments(t *testing.T) {
	srcPath := filepath.Join("..", "..", "testdata", "workflows", "sample_ci.yml")
	origBytes, err := os.ReadFile(srcPath)
	if err != nil {
		t.Fatalf("read fixture: %v", err)
	}

	tmpPath := filepath.Join(t.TempDir(), "ci.yml")
	if err := os.WriteFile(tmpPath, origBytes, 0o644); err != nil {
		t.Fatalf("write temp workflow: %v", err)
	}

	wf, err := LoadWorkflow(tmpPath)
	if err != nil {
		t.Fatalf("LoadWorkflow(tmp): %v", err)
	}

	editor := NewSessionEditor(wf, "build")
	newScript := "ls ./migrations\necho \"Running migrations...\"\n"
	editor.SetStepRun(2, newScript)

	diff, err := editor.UnifiedDiff()
	if err != nil {
		t.Fatalf("UnifiedDiff: %v", err)
	}
	if !strings.Contains(diff, "-          ls ./db/migrations") || !strings.Contains(diff, "+          ls ./migrations") {
		t.Fatalf("unexpected unified diff:\n%s", diff)
	}

	if err := editor.Export(); err != nil {
		t.Fatalf("Export: %v", err)
	}

	exported, err := os.ReadFile(tmpPath)
	if err != nil {
		t.Fatalf("read exported file: %v", err)
	}
	exportedStr := string(exported)
	if !strings.Contains(exportedStr, "# Keep this comment intact on export") {
		t.Fatalf("expected comment to be preserved in exported YAML:\n%s", exportedStr)
	}
	if !strings.Contains(exportedStr, "container: golang:1.23") {
		t.Fatalf("expected untouched lint job to remain intact:\n%s", exportedStr)
	}
	if !strings.Contains(exportedStr, "ls ./migrations") {
		t.Fatalf("expected updated script in exported YAML:\n%s", exportedStr)
	}
	if editor.HasEdits() {
		t.Fatalf("expected HasEdits() to be false after Export()")
	}
}

func TestSessionEditorSurgicalSplicePreservesBlankLinesAndIndent(t *testing.T) {
	original := `name: Custom Formatting
on: [push, pull_request]


jobs:
    custom:
        runs-on: ubuntu-latest

        steps:
            - name: First
              run: echo "one"

            # Keep this blank line and comment!
            - name: Second
              run: |
                  echo "alpha"

                  echo "beta"

            - run: echo "inline-dash"
              env:
                  FOO: "bar"
`
	tmpPath := filepath.Join(t.TempDir(), "ci.yml")
	if err := os.WriteFile(tmpPath, []byte(original), 0o644); err != nil {
		t.Fatal(err)
	}

	wf, err := LoadWorkflow(tmpPath)
	if err != nil {
		t.Fatalf("LoadWorkflow: %v", err)
	}
	editor := NewSessionEditor(wf, "custom")

	// Edit step 2 (4-space indent + internal blank line) and step 3 (- run: to multi-line).
	editor.SetStepRun(1, "echo \"fixed-alpha\"\necho \"fixed-beta\"\n")
	editor.SetStepRun(2, "echo \"line-1\"\necho \"line-2\"\n")

	diff, err := editor.UnifiedDiff()
	if err != nil {
		t.Fatalf("UnifiedDiff: %v", err)
	}
	// Untouched lines (double blank lines, 4-space indent, comments, env) must NOT appear as diffs.
	if strings.Contains(diff, "-jobs:") || strings.Contains(diff, "-    custom:") || strings.Contains(diff, "-            # Keep") {
		t.Fatalf("diff modified untouched lines/formatting:\n%s", diff)
	}

	if err := editor.Export(); err != nil {
		t.Fatalf("Export: %v", err)
	}

	gotBytes, err := os.ReadFile(tmpPath)
	if err != nil {
		t.Fatal(err)
	}
	got := string(gotBytes)

	for _, mustKeep := range []string{
		"on: [push, pull_request]\n\n\njobs:",
		"    custom:\n        runs-on: ubuntu-latest\n\n        steps:",
		"            - name: First\n              run: echo \"one\"\n\n            # Keep this blank line and comment!",
		"                  echo \"fixed-alpha\"\n                  echo \"fixed-beta\"",
		"            - run: |\n                echo \"line-1\"\n                echo \"line-2\"\n              env:\n                  FOO: \"bar\"",
	} {
		if !strings.Contains(got, mustKeep) {
			t.Fatalf("expected exported YAML to preserve %q\nGot:\n%s", mustKeep, got)
		}
	}

	// Re-parse exported YAML to guarantee it remains valid YAML.
	if _, err := LoadWorkflow(tmpPath); err != nil {
		t.Fatalf("exported YAML failed re-parse: %v\n%s", err, got)
	}
}

func TestResolveImageRejectsMacOS(t *testing.T) {
	job := &Job{ID: "mac", RunsOn: RunsOnValue{Labels: []string{"macos-latest"}}}
	if _, err := ResolveImage(job, ""); err == nil {
		t.Fatal("expected error for macos-latest without --image")
	}

	selfHosted := &Job{ID: "self", RunsOn: RunsOnValue{Labels: []string{"self-hosted"}}}
	if img, err := ResolveImage(selfHosted, ""); err != nil || img != "ubuntu:24.04" {
		t.Fatalf("expected ubuntu:24.04 fallback for self-hosted, got %q (err=%v)", img, err)
	}

	selfHosted22 := &Job{ID: "self22", RunsOn: RunsOnValue{Labels: []string{"self-hosted", "ubuntu-22.04"}}}
	if img, err := ResolveImage(selfHosted22, ""); err != nil || img != "ubuntu:22.04" {
		t.Fatalf("expected ubuntu:22.04 for [self-hosted, ubuntu-22.04], got %q (err=%v)", img, err)
	}

	selfHostedMac := &Job{ID: "selfmac", RunsOn: RunsOnValue{Labels: []string{"self-hosted", "macos-14"}}}
	if _, err := ResolveImage(selfHostedMac, ""); err == nil {
		t.Fatal("expected error for [self-hosted, macos-14] without --image")
	}
}

func TestAllWorkflowFixturesParseAndResolve(t *testing.T) {
	cases := []struct {
		file      string
		jobID     string
		wantImage string
		wantShell string
		wantSteps int
	}{
		{
			file:      "go_service.yml",
			jobID:     "", // single job auto-select
			wantImage: "golang:1.23",
			wantSteps: 4,
		},
		{
			file:      "node_api.yml",
			jobID:     "api",
			wantImage: "node:20-bookworm",
			wantSteps: 4,
		},
		{
			file:      "python_ml.yml",
			jobID:     "train",
			wantImage: "python:3.12-slim",
			wantShell: "python",
			wantSteps: 3,
		},
		{
			file:      "monorepo_failing.yml",
			jobID:     "frontend",
			wantImage: "ubuntu:24.04",
			wantShell: "bash",
			wantSteps: 2,
		},
		{
			file:      "monorepo_failing.yml",
			jobID:     "backend",
			wantImage: "ubuntu:22.04",
			wantSteps: 4,
		},
		{
			file:      "../../examples/demo.yml",
			jobID:     "demo",
			wantImage: "alpine:3.21",
			wantSteps: 4,
		},
	}

	for _, tc := range cases {
		t.Run(tc.file+"_"+tc.jobID, func(t *testing.T) {
			p := filepath.Join("..", "..", "testdata", "workflows", tc.file)
			wf, err := LoadWorkflow(p)
			if err != nil {
				t.Fatalf("LoadWorkflow(%s): %v", tc.file, err)
			}
			_, job, err := wf.SelectJob(tc.jobID)
			if err != nil {
				t.Fatalf("SelectJob(%q): %v", tc.jobID, err)
			}
			if len(job.Steps) != tc.wantSteps {
				t.Fatalf("got %d steps, want %d", len(job.Steps), tc.wantSteps)
			}
			img, err := ResolveImage(job, "")
			if err != nil {
				t.Fatalf("ResolveImage: %v", err)
			}
			if img != tc.wantImage {
				t.Fatalf("got image %q, want %q", img, tc.wantImage)
			}
			if tc.wantShell != "" && len(job.Steps) > 1 {
				gotShell := EffectiveShell(wf, job, &job.Steps[1])
				if gotShell != tc.wantShell {
					t.Fatalf("got shell %q, want %q", gotShell, tc.wantShell)
				}
			}
		})
	}
}
