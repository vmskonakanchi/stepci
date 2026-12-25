package repl

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/vmskonakanchi/stepci/internal/engine"
	"github.com/vmskonakanchi/stepci/internal/workflow"
)

// execCall records one step execution seen by the mock.
type execCall struct {
	script  string
	workDir string
	env     []string
}

type mockBackend struct {
	nextContainer int
	nextImage     int
	containers    map[string]map[string]string // containerID -> files
	images        map[string]map[string]string // imageID -> files
	rollbacks     int
	calls         []execCall
	scriptOutputs map[string]map[string]string // script substring -> $GITHUB_OUTPUT content
	pendingOutput map[string]string
	cleaned       bool
}

func newMockBackend() *mockBackend {
	return &mockBackend{
		containers: make(map[string]map[string]string),
		images: map[string]map[string]string{
			"ubuntu:24.04": {},
		},
	}
}

func cloneFiles(src map[string]string) map[string]string {
	dst := make(map[string]string, len(src))
	for k, v := range src {
		dst[k] = v
	}
	return dst
}

func (m *mockBackend) EnsureImage(_ context.Context, _ string, _ io.Writer) error { return nil }

func (m *mockBackend) StartContainer(_ context.Context, image, _ string, _ []string) (string, error) {
	m.nextContainer++
	cid := fmt.Sprintf("c-%d", m.nextContainer)
	m.containers[cid] = cloneFiles(m.images[image])
	if len(m.images) > 1 {
		m.rollbacks++
	}
	return cid, nil
}

func (m *mockBackend) CopyWorkspace(_ context.Context, containerID, _, _ string) error {
	m.containers[containerID]["/github/workspace/README.md"] = "ok"
	return nil
}

func (m *mockBackend) ExecStep(_ context.Context, containerID, script, _ string, workDir string, env []string, stdout, stderr io.Writer) (int, error) {
	if !strings.Contains(script, "printf '%s' \"$PATH\"") {
		m.calls = append(m.calls, execCall{script: script, workDir: workDir, env: env})
		for sub, out := range m.scriptOutputs {
			if strings.Contains(script, sub) {
				m.pendingOutput = out
			}
		}
		if strings.Contains(script, "exit-1") {
			_, _ = io.WriteString(stderr, "boom\n")
			return 1, nil
		}
	}
	if strings.Contains(script, "printf '%s' \"$PATH\"") {
		_, _ = io.WriteString(stdout, "/usr/local/bin:/usr/bin:/bin")
		return 0, nil
	}
	if strings.Contains(script, "ls ./db/migrations") {
		m.containers[containerID]["/tmp/dirty"] = "broken"
		_, _ = io.WriteString(stderr, "ls: ./db/migrations: No such file or directory\n")
		return 2, nil
	}
	if strings.Contains(script, "ls ./migrations") {
		if _, dirty := m.containers[containerID]["/tmp/dirty"]; dirty {
			return 99, fmt.Errorf("rollback did not clean dirty state")
		}
		_, _ = io.WriteString(stdout, "001_init.sql\n")
		return 0, nil
	}
	_, _ = io.WriteString(stdout, "ok: "+strings.TrimSpace(script)+"\n")
	return 0, nil
}

func (m *mockBackend) ReadAndResetGitHubFiles(_ context.Context, _ string) (engine.GitHubFiles, error) {
	out := m.pendingOutput
	m.pendingOutput = nil
	return engine.GitHubFiles{Output: out}, nil
}

func (m *mockBackend) CommitSnapshot(_ context.Context, containerID, _ string) (string, error) {
	m.nextImage++
	imgID := fmt.Sprintf("img-%d", m.nextImage)
	m.images[imgID] = cloneFiles(m.containers[containerID])
	return imgID, nil
}

func (m *mockBackend) RemoveContainer(_ context.Context, containerID string) error {
	delete(m.containers, containerID)
	return nil
}

func (m *mockBackend) OpenInteractiveShell(_ context.Context, _, _ string, _ []string) error {
	return nil
}

func (m *mockBackend) Cleanup(_ context.Context, keep bool, _ io.Writer) {
	if !keep {
		m.cleaned = true
	}
}

func TestDebuggerPauseOnFailEditRetryDiffExportContinue(t *testing.T) {
	srcPath := filepath.Join("..", "..", "testdata", "workflows", "sample_ci.yml")
	origBytes, err := os.ReadFile(srcPath)
	if err != nil {
		t.Fatal(err)
	}
	tmpPath := filepath.Join(t.TempDir(), "ci.yml")
	if err := os.WriteFile(tmpPath, origBytes, 0o644); err != nil {
		t.Fatal(err)
	}

	wf, err := workflow.LoadWorkflow(tmpPath)
	if err != nil {
		t.Fatal(err)
	}
	_, job, err := wf.SelectJob("build")
	if err != nil {
		t.Fatal(err)
	}

	var out bytes.Buffer
	secrets := map[string]string{"DB_PASSWORD": "super-secret-value"}
	masker := workflow.NewMaskWriter(&out, workflow.CollectSecretValues(secrets))
	editor := workflow.NewSessionEditor(wf, "build")
	backend := newMockBackend()

	runner := engine.NewSessionRunner(
		backend, wf, job, editor, "ubuntu:24.04", t.TempDir(), nil, secrets, masker, &out,
	)

	cmds := []string{"why", "clear", "show", "edit", "retry", "diff", "export", "continue"}
	cmdIdx := 0

	dbg, err := NewDebugger(DebuggerConfig{
		Runner:      runner,
		Workflow:    wf,
		Job:         job,
		Editor:      editor,
		Masker:      masker,
		Out:         &out,
		PauseOnFail: true,
		ReadLineFunc: func(_ string) (string, error) {
			if cmdIdx >= len(cmds) {
				return "quit", nil
			}
			c := cmds[cmdIdx]
			cmdIdx++
			return c, nil
		},
		EditFunc: func(initial string) (string, error) {
			return strings.ReplaceAll(initial, "./db/migrations", "./migrations"), nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer dbg.Close()

	if err := dbg.Run(context.Background()); err != nil {
		t.Fatalf("Debugger.Run failed: %v\nOutput:\n%s", err, out.String())
	}

	output := out.String()
	if strings.Contains(output, "super-secret-value") {
		t.Fatalf("secret leaked in debugger output:\n%s", output)
	}
	if count := strings.Count(output, "PAUSED ON FAILURE"); count < 3 {
		t.Fatalf("expected pinned failure banner on pause, why, and clear (got %d):\n%s", count, output)
	}
	if !strings.Contains(output, "ls: ./db/migrations: No such file or directory") {
		t.Fatalf("expected stderr failure message in pinned banner:\n%s", output)
	}
	if !strings.Contains(output, "STEP 3 PASSED") {
		t.Fatalf("expected Step 3 retry to pass:\n%s", output)
	}
	if !strings.Contains(output, "001_init.sql") {
		t.Fatalf("expected updated migration output:\n%s", output)
	}
	if !strings.Contains(output, "Exported changes") {
		t.Fatalf("expected export confirmation:\n%s", output)
	}

	exported, err := os.ReadFile(tmpPath)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(exported), "ls ./migrations") {
		t.Fatalf("expected exported YAML to contain fix:\n%s", string(exported))
	}
}

func TestMatchesBreak(t *testing.T) {
	step := &workflow.Step{Index: 3, ID: "migrate", Name: "Run migrations"}
	if !MatchesBreak("3", step) {
		t.Fatal("expected index 3 to match")
	}
	if !MatchesBreak("migrate", step) {
		t.Fatal("expected ID to match")
	}
	if !MatchesBreak("migrations", step) {
		t.Fatal("expected substring to match")
	}
	if MatchesBreak("deploy", step) {
		t.Fatal("did not expect deploy to match")
	}
}
