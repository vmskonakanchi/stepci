package workflow

import (
	"bytes"
	"fmt"
	"os"
	"sort"
	"strings"

	"github.com/pmezard/go-difflib/difflib"
	"gopkg.in/yaml.v3"
)

// SessionEditor tracks live in-memory step edits without mutating disk until Export.
type SessionEditor struct {
	wf        *Workflow
	jobID     string
	overrides map[int]string // 0-based step index -> replacement run script
}

// NewSessionEditor creates an editor bound to a workflow and job.
func NewSessionEditor(wf *Workflow, jobID string) *SessionEditor {
	return &SessionEditor{
		wf:        wf,
		jobID:     jobID,
		overrides: make(map[int]string),
	}
}

// SetStepRun stores an in-memory override for the 0-based step index.
func (e *SessionEditor) SetStepRun(stepIdx int, script string) {
	e.overrides[stepIdx] = script
}

// GetStepRun returns the active script (edited override if present, else original).
func (e *SessionEditor) GetStepRun(stepIdx int) string {
	if val, ok := e.overrides[stepIdx]; ok {
		return val
	}
	job := e.wf.Jobs[e.jobID]
	if job == nil || stepIdx < 0 || stepIdx >= len(job.Steps) {
		return ""
	}
	return job.Steps[stepIdx].Run
}

// HasEdits reports whether any steps have been modified in memory.
func (e *SessionEditor) HasEdits() bool {
	return len(e.overrides) > 0
}

// RenderModifiedYAML applies all in-memory step edits onto a cloned YAML AST and serializes it.
func (e *SessionEditor) RenderModifiedYAML() ([]byte, error) {
	if e.wf.RawNode == nil {
		return nil, fmt.Errorf("workflow AST not available")
	}

	root := cloneNode(e.wf.RawNode)
	doc := root
	if doc.Kind == yaml.DocumentNode && len(doc.Content) > 0 {
		doc = doc.Content[0]
	}

	jobsNode := findMapValue(doc, "jobs")
	if jobsNode == nil {
		return nil, fmt.Errorf("jobs mapping not found in YAML AST")
	}
	jobNode := findMapValue(jobsNode, e.jobID)
	if jobNode == nil {
		return nil, fmt.Errorf("job %q not found in YAML AST", e.jobID)
	}
	stepsNode := findMapValue(jobNode, "steps")
	if stepsNode == nil || stepsNode.Kind != yaml.SequenceNode {
		return nil, fmt.Errorf("steps sequence not found for job %q", e.jobID)
	}

	indices := make([]int, 0, len(e.overrides))
	for idx := range e.overrides {
		indices = append(indices, idx)
	}
	sort.Ints(indices)

	for _, idx := range indices {
		if idx < 0 || idx >= len(stepsNode.Content) {
			return nil, fmt.Errorf("step index %d out of range", idx)
		}
		stepNode := stepsNode.Content[idx]
		if stepNode.Kind != yaml.MappingNode {
			return nil, fmt.Errorf("step %d is not a YAML mapping", idx+1)
		}
		setStepRunNode(stepNode, e.overrides[idx])
	}

	var buf bytes.Buffer
	enc := yaml.NewEncoder(&buf)
	enc.SetIndent(2)
	if err := enc.Encode(root); err != nil {
		return nil, fmt.Errorf("encode modified YAML: %w", err)
	}
	if err := enc.Close(); err != nil {
		return nil, fmt.Errorf("close YAML encoder: %w", err)
	}
	return buf.Bytes(), nil
}

// UnifiedDiff returns a git-style unified diff between the original YAML file and in-memory edits.
func (e *SessionEditor) UnifiedDiff() (string, error) {
	if !e.HasEdits() {
		return "", nil
	}
	updated, err := e.RenderModifiedYAML()
	if err != nil {
		return "", err
	}

	diff := difflib.UnifiedDiff{
		A:        difflib.SplitLines(string(e.wf.OriginalBytes)),
		B:        difflib.SplitLines(string(updated)),
		FromFile: "a/" + e.wf.FilePath,
		ToFile:   "b/" + e.wf.FilePath,
		Context:  3,
	}
	return difflib.GetUnifiedDiffString(diff)
}

// Export writes the modified YAML back to the workflow file on disk.
func (e *SessionEditor) Export() error {
	if !e.HasEdits() {
		return nil
	}
	updated, err := e.RenderModifiedYAML()
	if err != nil {
		return err
	}

	mode := os.FileMode(0o644)
	if info, err := os.Stat(e.wf.FilePath); err == nil {
		mode = info.Mode()
	}
	if err := os.WriteFile(e.wf.FilePath, updated, mode); err != nil {
		return fmt.Errorf("write %s: %w", e.wf.FilePath, err)
	}

	// Sync baseline so subsequent diffs reflect what is now on disk.
	e.wf.OriginalBytes = updated
	var newDoc yaml.Node
	if err := yaml.Unmarshal(updated, &newDoc); err == nil {
		e.wf.RawNode = &newDoc
	}
	job := e.wf.Jobs[e.jobID]
	if job != nil {
		for idx, val := range e.overrides {
			if idx >= 0 && idx < len(job.Steps) {
				job.Steps[idx].Run = val
			}
		}
	}
	e.overrides = make(map[int]string)
	return nil
}

func setStepRunNode(stepNode *yaml.Node, script string) {
	valNode := findMapValue(stepNode, "run")
	if valNode == nil {
		keyNode := &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: "run"}
		valNode = &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str"}
		stepNode.Content = append(stepNode.Content, keyNode, valNode)
	}
	valNode.Kind = yaml.ScalarNode
	valNode.Tag = "!!str"
	valNode.Value = script
	if strings.Contains(script, "\n") {
		valNode.Style = yaml.LiteralStyle
	} else {
		valNode.Style = 0
	}
}

func findMapValue(mapping *yaml.Node, key string) *yaml.Node {
	if mapping == nil || mapping.Kind != yaml.MappingNode {
		return nil
	}
	for i := 0; i+1 < len(mapping.Content); i += 2 {
		if mapping.Content[i].Value == key {
			return mapping.Content[i+1]
		}
	}
	return nil
}

func cloneNode(n *yaml.Node) *yaml.Node {
	if n == nil {
		return nil
	}
	cp := *n
	if len(n.Content) > 0 {
		cp.Content = make([]*yaml.Node, len(n.Content))
		for i, child := range n.Content {
			cp.Content[i] = cloneNode(child)
		}
	}
	return &cp
}
