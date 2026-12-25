package cli

import (
	"bytes"
	"path/filepath"
	"strings"
	"testing"

	"github.com/vmskonakanchi/stepci/internal/workflow"
)

func TestCIFlagControlsPauseOnFail(t *testing.T) {
	cmd := newRunCmd()
	if err := cmd.ParseFlags([]string{"--ci"}); err != nil {
		t.Fatal(err)
	}
	for _, removed := range []string{"pause-on-fail", "no-pause"} {
		if cmd.Flags().Lookup(removed) != nil {
			t.Fatalf("flag --%s should not exist", removed)
		}
	}
	if !(RunOptions{}).pauseOnFail() {
		t.Fatal("expected pause-on-fail by default")
	}
	if (RunOptions{CI: true}).pauseOnFail() {
		t.Fatal("expected --ci to disable pause-on-fail")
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
