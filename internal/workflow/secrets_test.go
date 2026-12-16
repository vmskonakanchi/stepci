package workflow

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
)

func TestMaskWriterSplitsAcrossChunks(t *testing.T) {
	var buf bytes.Buffer
	mw := NewMaskWriter(&buf, []string{"supersecret123", "secret"})

	chunks := []string{
		"Connecting with supersec",
		"ret",
		"123 and also sec",
		"ret!\n",
	}
	for _, c := range chunks {
		if _, err := mw.Write([]byte(c)); err != nil {
			t.Fatalf("Write failed: %v", err)
		}
	}
	if err := mw.Flush(); err != nil {
		t.Fatalf("Flush failed: %v", err)
	}

	want := "Connecting with *** and also ***!\n"
	if got := buf.String(); got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
}

func TestLoadEnvAndSecrets(t *testing.T) {
	dir := t.TempDir()
	envFile := filepath.Join(dir, ".env")
	secFile := filepath.Join(dir, ".secrets")

	if err := os.WriteFile(envFile, []byte("APP_ENV=local\nPORT=8080\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(secFile, []byte("API_TOKEN=tok_abc123\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	envVars, secVars, err := LoadEnvAndSecrets([]string{envFile}, []string{secFile})
	if err != nil {
		t.Fatalf("LoadEnvAndSecrets failed: %v", err)
	}
	if envVars["APP_ENV"] != "local" || envVars["PORT"] != "8080" {
		t.Fatalf("unexpected envVars: %+v", envVars)
	}
	if secVars["API_TOKEN"] != "tok_abc123" {
		t.Fatalf("unexpected secVars: %+v", secVars)
	}
}
