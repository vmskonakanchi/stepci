package workflow

import (
	"sort"
	"strings"
)

// ParseGitHubOutput parses the contents of a $GITHUB_OUTPUT file.
//
// Two forms are supported:
//
//	key=value                 (split on the first "=" only)
//	key<<DELIMITER            (multiline; closed by a line equal to DELIMITER)
//	line 1
//	DELIMITER
//
// Blank lines and lines that match neither form are ignored, "\r" line endings are
// trimmed, and the last write to a key wins. A heredoc with no closing delimiter is
// discarded, as GitHub rejects it.
func ParseGitHubOutput(data []byte) map[string]string {
	out := make(map[string]string)
	if len(data) == 0 {
		return out
	}
	lines := strings.Split(string(data), "\n")
	for i := 0; i < len(lines); i++ {
		line := strings.TrimRight(lines[i], "\r")
		if line == "" {
			continue
		}
		eq := strings.Index(line, "=")
		hd := strings.Index(line, "<<")
		// Whichever token appears first decides the form, so "a=b<<c" is a plain assignment.
		if hd > 0 && (eq < 0 || hd < eq) {
			key, delim := line[:hd], line[hd+2:]
			var valLines []string
			closed := false
			for i++; i < len(lines); i++ {
				next := strings.TrimRight(lines[i], "\r")
				if next == delim {
					closed = true
					break
				}
				valLines = append(valLines, next)
			}
			if closed && delim != "" {
				out[key] = strings.Join(valLines, "\n")
			}
			continue
		}
		if eq > 0 {
			out[line[:eq]] = line[eq+1:]
		}
	}
	return out
}

// StepOutputs holds the outputs recorded by each step, keyed by step id then output key.
type StepOutputs map[string]map[string]string

// Set replaces all recorded outputs for a step. An empty id is ignored.
func (s StepOutputs) Set(id string, outputs map[string]string) {
	if id == "" {
		return
	}
	cp := make(map[string]string, len(outputs))
	for k, v := range outputs {
		cp[k] = v
	}
	s[id] = cp
}

// Clear removes every recorded output for a step.
func (s StepOutputs) Clear(id string) {
	delete(s, id)
}

// Get returns an output value, or an empty string when the step or key is unset.
func (s StepOutputs) Get(id, key string) string {
	return s[id][key]
}

// Snapshot returns a copy of a step's outputs, or nil if there are none.
func (s StepOutputs) Snapshot(id string) map[string]string {
	cur := s[id]
	if len(cur) == 0 {
		return nil
	}
	cp := make(map[string]string, len(cur))
	for k, v := range cur {
		cp[k] = v
	}
	return cp
}

// SortedKeys returns the keys of an output map in sorted order.
func SortedKeys(m map[string]string) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}
