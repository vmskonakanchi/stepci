package workflow

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"

	"github.com/joho/godotenv"
)

// LoadEnvAndSecrets loads `.env` and `.secrets` files cleanly.
// If explicit paths are omitted, `.env` and `.secrets` inside workspaceDir (defaulting to ".") are loaded if present.
func LoadEnvAndSecrets(workspaceDir string, envFiles, secretFiles []string) (map[string]string, map[string]string, error) {
	if strings.TrimSpace(workspaceDir) == "" {
		workspaceDir = "."
	}
	envVars, err := loadEnvList(envFiles, filepath.Join(workspaceDir, ".env"))
	if err != nil {
		return nil, nil, err
	}
	secretVars, err := loadEnvList(secretFiles, filepath.Join(workspaceDir, ".secrets"))
	if err != nil {
		return nil, nil, err
	}
	return envVars, secretVars, nil
}

func loadEnvList(explicit []string, defaultFile string) (map[string]string, error) {
	merged := make(map[string]string)
	if len(explicit) == 0 {
		if _, err := os.Stat(defaultFile); err == nil {
			vals, err := godotenv.Read(defaultFile)
			if err != nil {
				return nil, fmt.Errorf("read %s: %w", defaultFile, err)
			}
			copyMapInto(merged, vals)
		}
		return merged, nil
	}

	for _, p := range explicit {
		vals, err := godotenv.Read(p)
		if err != nil {
			return nil, fmt.Errorf("read %s: %w", p, err)
		}
		copyMapInto(merged, vals)
	}
	return merged, nil
}

// CollectSecretValues returns unique non-empty secret values sorted longest-first
// so overlapping secrets mask cleanly (longer secret before shorter substring).
func CollectSecretValues(secrets map[string]string) []string {
	seen := make(map[string]struct{}, len(secrets))
	vals := make([]string, 0, len(secrets))
	for _, v := range secrets {
		if v == "" {
			continue
		}
		if _, ok := seen[v]; ok {
			continue
		}
		seen[v] = struct{}{}
		vals = append(vals, v)
	}
	sort.Slice(vals, func(i, j int) bool {
		if len(vals[i]) != len(vals[j]) {
			return len(vals[i]) > len(vals[j])
		}
		return vals[i] < vals[j]
	})
	return vals
}

// MaskWriter wraps an io.Writer and replaces secret values with "***",
// holding back up to (maxSecretLen - 1) bytes across Write boundaries so secrets
// split across chunk boundaries are still masked.
type MaskWriter struct {
	mu      sync.Mutex
	dst     io.Writer
	secrets []string
	maxLen  int
	pending string
}

// NewMaskWriter builds a streaming secret-redacting writer.
func NewMaskWriter(dst io.Writer, secrets []string) *MaskWriter {
	filtered := make([]string, 0, len(secrets))
	seen := make(map[string]struct{}, len(secrets))
	maxLen := 0
	for _, s := range secrets {
		if s == "" {
			continue
		}
		if _, ok := seen[s]; ok {
			continue
		}
		seen[s] = struct{}{}
		filtered = append(filtered, s)
		if len(s) > maxLen {
			maxLen = len(s)
		}
	}
	sort.Slice(filtered, func(i, j int) bool {
		if len(filtered[i]) != len(filtered[j]) {
			return len(filtered[i]) > len(filtered[j])
		}
		return filtered[i] < filtered[j]
	})
	return &MaskWriter{
		dst:     dst,
		secrets: filtered,
		maxLen:  maxLen,
	}
}

// Write masks secrets in p and writes the safe prefix downstream.
func (m *MaskWriter) Write(p []byte) (int, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	if len(m.secrets) == 0 {
		return m.dst.Write(p)
	}

	raw := m.pending + string(p)
	holdback := m.holdbackLength(raw)
	safeEnd := len(raw) - holdback
	if safeEnd > 0 {
		masked := m.maskAll(raw[:safeEnd])
		if _, err := io.WriteString(m.dst, masked); err != nil {
			return 0, err
		}
	}
	m.pending = raw[safeEnd:]
	return len(p), nil
}

// Flush emits any buffered tail bytes after masking.
func (m *MaskWriter) Flush() error {
	m.mu.Lock()
	defer m.mu.Unlock()

	if m.pending == "" {
		return nil
	}
	masked := m.maskAll(m.pending)
	m.pending = ""
	_, err := io.WriteString(m.dst, masked)
	return err
}

// MaskString masks all configured secret values in a complete string.
func (m *MaskWriter) MaskString(s string) string {
	return m.maskAll(s)
}

func (m *MaskWriter) maskAll(s string) string {
	for _, sec := range m.secrets {
		s = strings.ReplaceAll(s, sec, "***")
	}
	return s
}

// holdbackLength returns how many trailing bytes might be a partial prefix of a secret.
// If the buffer ends at a newline and no secret contains a newline, 0 bytes need to be held back.
func (m *MaskWriter) holdbackLength(s string) int {
	if m.maxLen <= 1 || s == "" {
		return 0
	}
	maxCheck := m.maxLen - 1
	if len(s) < maxCheck {
		maxCheck = len(s)
	}
	for l := maxCheck; l >= 1; l-- {
		suffix := s[len(s)-l:]
		for _, sec := range m.secrets {
			if len(sec) > l && strings.HasPrefix(sec, suffix) {
				return l
			}
		}
	}
	return 0
}
