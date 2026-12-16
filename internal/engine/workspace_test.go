package engine

import (
	"archive/tar"
	"bytes"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestCreateWorkspaceTarRespectsGitignoreAndUncommitted(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git binary not available")
	}

	dir := t.TempDir()
	runGit := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v failed: %v\n%s", args, err, string(out))
		}
	}

	runGit("init")
	runGit("config", "user.email", "test@example.com")
	runGit("config", "user.name", "Test")

	if err := os.WriteFile(filepath.Join(dir, ".gitignore"), []byte("ignored.log\nbuild/\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "committed.txt"), []byte("v1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit("add", ".gitignore", "committed.txt")
	runGit("commit", "-m", "init")

	// Uncommitted edit + new untracked non-ignored file + ignored files.
	if err := os.WriteFile(filepath.Join(dir, "committed.txt"), []byte("v2-local\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "untracked.txt"), []byte("hello\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "ignored.log"), []byte("secret-noise\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(dir, "build"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "build", "bin"), []byte("exe"), 0o644); err != nil {
		t.Fatal(err)
	}

	tarBuf, err := CreateWorkspaceTar(dir)
	if err != nil {
		t.Fatalf("CreateWorkspaceTar: %v", err)
	}

	entries := make(map[string]string)
	tr := tar.NewReader(bytes.NewReader(tarBuf.Bytes()))
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatalf("read tar: %v", err)
		}
		if hdr.Uid != 0 || hdr.Gid != 0 {
			t.Fatalf("expected normalized uid/gid 0:0 for %s, got %d:%d", hdr.Name, hdr.Uid, hdr.Gid)
		}
		if hdr.Typeflag == tar.TypeReg {
			b, _ := io.ReadAll(tr)
			entries[hdr.Name] = string(b)
		}
	}

	if entries["committed.txt"] != "v2-local\n" {
		t.Fatalf("expected uncommitted edit in committed.txt, got %q", entries["committed.txt"])
	}
	if entries["untracked.txt"] != "hello\n" {
		t.Fatalf("expected untracked.txt in tar, got %q", entries["untracked.txt"])
	}
	if _, ok := entries["ignored.log"]; ok {
		t.Fatal("ignored.log should have been excluded by .gitignore")
	}
	if _, ok := entries["build/bin"]; ok {
		t.Fatal("build/bin should have been excluded by .gitignore")
	}
}

func TestParseGitHubEnvAndPath(t *testing.T) {
	envData := []byte("FOO=bar\nMULTI<<EOF\nline1\nline2\nEOF\n")
	parsed := parseGitHubEnv(envData)
	if parsed["FOO"] != "bar" {
		t.Fatalf("expected FOO=bar, got %q", parsed["FOO"])
	}
	if parsed["MULTI"] != "line1\nline2" {
		t.Fatalf("expected multiline MULTI, got %q", parsed["MULTI"])
	}

	paths := parseGitHubPath([]byte("/opt/tools/bin\n  /usr/local/custom/bin \n"))
	if len(paths) != 2 || paths[0] != "/opt/tools/bin" || paths[1] != "/usr/local/custom/bin" {
		t.Fatalf("unexpected paths: %+v", paths)
	}
}

func TestBuildInteractiveShellCmdFallback(t *testing.T) {
	missingDir := filepath.Join(t.TempDir(), "does-not-exist", "services", "api")
	args := buildInteractiveShellCmd(missingDir)
	cmd := exec.Command(args[0], args[1:]...)
	cmd.Stdin = strings.NewReader("pwd\n")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("shell fallback failed: %v\n%s", err, string(out))
	}
	got := string(out)
	if !strings.Contains(got, "does not exist; falling back to /github/workspace") {
		t.Fatalf("expected fallback warning, got:\n%s", got)
	}
}
