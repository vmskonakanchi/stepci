package workflow

import (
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

type lineEdit struct {
	startLine   int // 0-based inclusive
	endLine     int // 0-based exclusive
	replacement []string
}

// RenderModifiedYAML splices only the modified `run:` blocks into the original YAML bytes,
// leaving all untouched lines, blank lines, comments, and custom indentation intact.
func (e *SessionEditor) RenderModifiedYAML() ([]byte, error) {
	if e.wf.RawNode == nil {
		return nil, fmt.Errorf("workflow AST not available")
	}
	if len(e.overrides) == 0 {
		return append([]byte(nil), e.wf.OriginalBytes...), nil
	}

	doc := e.wf.RawNode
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

	orig := string(e.wf.OriginalBytes)
	lineSep := "\n"
	if strings.Contains(orig, "\r\n") {
		lineSep = "\r\n"
		orig = strings.ReplaceAll(orig, "\r\n", "\n")
	}
	lines := strings.Split(orig, "\n")

	var edits []lineEdit
	for idx, script := range e.overrides {
		if idx < 0 || idx >= len(stepsNode.Content) {
			return nil, fmt.Errorf("step index %d out of range", idx)
		}
		stepNode := stepsNode.Content[idx]
		if stepNode.Kind != yaml.MappingNode {
			return nil, fmt.Errorf("step %d is not a YAML mapping", idx+1)
		}
		ed, err := buildStepRunLineEdit(e.wf.RawNode, stepNode, lines, script)
		if err != nil {
			return nil, fmt.Errorf("step %d: %w", idx+1, err)
		}
		edits = append(edits, ed)
	}

	// Apply edits bottom-to-top so earlier line indices remain valid.
	sort.Slice(edits, func(i, j int) bool {
		return edits[i].startLine > edits[j].startLine
	})

	for _, ed := range edits {
		updated := make([]string, 0, len(lines)-(ed.endLine-ed.startLine)+len(ed.replacement))
		updated = append(updated, lines[:ed.startLine]...)
		updated = append(updated, ed.replacement...)
		updated = append(updated, lines[ed.endLine:]...)
		lines = updated
	}

	out := strings.Join(lines, lineSep)
	return []byte(out), nil
}

func buildStepRunLineEdit(root, stepNode *yaml.Node, lines []string, newScript string) (lineEdit, error) {
	keyNode, valNode := findMapPair(stepNode, "run")
	if keyNode == nil || valNode == nil {
		// Fallback: insert `run:` at the end of the step mapping.
		lastLine := maxNodeLine(stepNode) - 1
		if lastLine < 0 || lastLine >= len(lines) {
			return lineEdit{}, fmt.Errorf("cannot locate step lines in YAML")
		}
		indent := strings.Repeat(" ", stepContentColumn(stepNode)-1)
		rep := formatRunProperty(indent, indent+"  ", newScript, false)
		return lineEdit{
			startLine:   lastLine + 1,
			endLine:     lastLine + 1,
			replacement: rep,
		}, nil
	}

	startLine := keyNode.Line - 1
	if startLine < 0 || startLine >= len(lines) {
		return lineEdit{}, fmt.Errorf("invalid run line %d", keyNode.Line)
	}

	// Limit scan up to the next AST node after `run:` (or EOF excluding trailing split element).
	limitLine := len(lines)
	if len(lines) > 0 && lines[len(lines)-1] == "" {
		limitLine = len(lines) - 1
	}
	if nextLine := findNextASTLine(root, keyNode, valNode); nextLine > 0 && nextLine-1 < limitLine {
		limitLine = nextLine - 1
	}

	keyCol0 := keyNode.Column - 1
	prefix := ""
	if keyCol0 <= len(lines[startLine]) {
		prefix = lines[startLine][:keyCol0]
	} else {
		prefix = strings.Repeat(" ", keyCol0)
	}

	isBlockStyle := valNode.Style == yaml.LiteralStyle || valNode.Style == yaml.FoldedStyle
	bodyIndent := strings.Repeat(" ", keyCol0+2)
	endLine := startLine + 1

	if isBlockStyle {
		detectedIndent := ""
		minIndent := keyCol0 + 1
		lastContent := startLine
		for i := startLine + 1; i < limitLine; i++ {
			ln := lines[i]
			if strings.TrimSpace(ln) == "" {
				continue
			}
			lead := leadingSpaces(ln)
			if lead < minIndent {
				break
			}
			if detectedIndent == "" {
				detectedIndent = ln[:lead]
			}
			lastContent = i
		}
		if detectedIndent != "" {
			bodyIndent = detectedIndent
		}
		endLine = lastContent + 1
	} else {
		// Plain or quoted scalar may wrap onto deeper-indented continuation lines.
		lastContent := startLine
		for i := startLine + 1; i < limitLine; i++ {
			ln := lines[i]
			trimmed := strings.TrimSpace(ln)
			if trimmed == "" || strings.HasPrefix(trimmed, "#") {
				break
			}
			if leadingSpaces(ln) <= keyCol0 {
				break
			}
			lastContent = i
		}
		endLine = lastContent + 1
	}

	rep := formatRunProperty(prefix, bodyIndent, newScript, isBlockStyle)
	return lineEdit{
		startLine:   startLine,
		endLine:     endLine,
		replacement: rep,
	}, nil
}

func formatRunProperty(prefix, bodyIndent, script string, preferBlock bool) []string {
	trimmed := strings.TrimSuffix(script, "\n")
	if strings.Contains(trimmed, "\n") || (preferBlock && trimmed != "") {
		// Keep literal block style when multi-line or originally block-styled.
		if strings.Contains(trimmed, "\n") || preferBlock {
			out := []string{prefix + "run: |"}
			for _, ln := range strings.Split(trimmed, "\n") {
				if ln == "" {
					out = append(out, "")
				} else {
					out = append(out, bodyIndent+ln)
				}
			}
			return out
		}
	}

	scalar, err := yaml.Marshal(trimmed)
	if err != nil {
		return []string{fmt.Sprintf("%srun: %q", prefix, trimmed)}
	}
	scalarStr := strings.TrimRight(string(scalar), "\n")
	return []string{prefix + "run: " + scalarStr}
}

func leadingSpaces(s string) int {
	n := 0
	for n < len(s) && s[n] == ' ' {
		n++
	}
	return n
}

func stepContentColumn(stepNode *yaml.Node) int {
	if len(stepNode.Content) > 0 && stepNode.Content[0].Column > 0 {
		return stepNode.Content[0].Column
	}
	if stepNode.Column > 0 {
		return stepNode.Column + 2
	}
	return 9
}

func maxNodeLine(n *yaml.Node) int {
	if n == nil {
		return 0
	}
	m := n.Line
	for _, c := range n.Content {
		if cm := maxNodeLine(c); cm > m {
			m = cm
		}
	}
	return m
}

func findNextASTLine(root, skipA, skipB *yaml.Node) int {
	best := 0
	var walk func(n *yaml.Node)
	walk = func(n *yaml.Node) {
		if n == nil || n == skipA || n == skipB {
			return
		}
		if n.Line > skipA.Line {
			if best == 0 || n.Line < best {
				best = n.Line
			}
		}
		for _, c := range n.Content {
			walk(c)
		}
	}
	walk(root)
	return best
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

func findMapPair(mapping *yaml.Node, key string) (*yaml.Node, *yaml.Node) {
	if mapping == nil || mapping.Kind != yaml.MappingNode {
		return nil, nil
	}
	for i := 0; i+1 < len(mapping.Content); i += 2 {
		if mapping.Content[i].Value == key {
			return mapping.Content[i], mapping.Content[i+1]
		}
	}
	return nil, nil
}

func findMapValue(mapping *yaml.Node, key string) *yaml.Node {
	_, v := findMapPair(mapping, key)
	return v
}
