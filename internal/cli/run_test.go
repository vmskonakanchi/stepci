package cli

import (
	"bytes"
	"path/filepath"
	"strings"
	"testing"

	"github.com/vmskonakanchi/stepci/internal/workflow"
)

func TestEffectivePauseOnFailDefaultsAndOverrides(t *testing.T) {
	cmd := newRunCmd()
	if err := cmd.ParseFlags([]string{"testdata/workflows/go_service.yml"}); err != nil {
		t.Fatal(err)
	}
	pauseFlag, err := cmd.Flags().GetBool("pause-on-fail")
	if err != nil || !pauseFlag {
		t.Fatalf("expected --pause-on-fail default to be true, got %v (err=%v)", pauseFlag, err)
	}

	if !(RunOptions{PauseOnFail: true}).effectivePauseOnFail() {
		t.Fatal("expected default PauseOnFail=true to be active")
	}
	if (RunOptions{PauseOnFail: true, NoPause: true}).effectivePauseOnFail() {
		t.Fatal("expected --no-pause to disable pause-on-fail")
	}
	if (RunOptions{PauseOnFail: true, CI: true}).effectivePauseOnFail() {
		t.Fatal("expected --ci to disable pause-on-fail")
	}
	if (RunOptions{PauseOnFail: false}).effectivePauseOnFail() {
		t.Fatal("expected --pause-on-fail=false to disable pause-on-fail")
	}
}

func TestResolveJobAutoSelectAndInteractivePicker(t *testing.T) {
	singlePath := filepath.Join("..", "..", "testdata", "workflows", "go_service.yml")
	singleWf, err := workflow.LoadWorkflow(singlePath)
	if err != nil {
		t.Fatal(err)
	}
	id, _, err := resolveJob(singleWf, "", false, strings.NewReader(""), &bytes.Buffer{})
	if err != nil || id != "test-and-build" {
		t.Fatalf("expected auto-selected 'test-and-build', got %q (err=%v)", id, err)
	}

	multiPath := filepath.Join("..", "..", "testdata", "workflows", "monorepo_failing.yml")
	multiWf, err := workflow.LoadWorkflow(multiPath)
	if err != nil {
		t.Fatal(err)
	}

	// Non-interactive without --job should fail with a clear warning/instruction.
	if _, _, err := resolveJob(multiWf, "", false, strings.NewReader(""), &bytes.Buffer{}); err == nil {
		t.Fatal("expected error in non-interactive mode when multiple jobs exist")
	}

	// Interactive numeric choice ("1" -> "backend" since sorted: backend, frontend).
	var out bytes.Buffer
	id, _, err = resolveJob(multiWf, "", true, strings.NewReader("1\n"), &out)
	if err != nil || id != "backend" {
		t.Fatalf("expected 'backend' for choice 1, got %q (err=%v)\n%s", id, err, out.String())
	}

	// Interactive invalid input followed by job ID name ("frontend").
	out.Reset()
	id, _, err = resolveJob(multiWf, "", true, strings.NewReader("99\nfrontend\n"), &out)
	if err != nil || id != "frontend" {
		t.Fatalf("expected 'frontend', got %q (err=%v)\n%s", id, err, out.String())
	}
	if !strings.Contains(out.String(), "Invalid selection") {
		t.Fatalf("expected invalid selection warning in prompt:\n%s", out.String())
	}
}
