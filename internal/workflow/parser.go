package workflow

import (
	"fmt"
	"os"
	"path"
	"regexp"
	"sort"
	"strings"

	"gopkg.in/yaml.v3"
)

const DefaultWorkspaceDir = "/github/workspace"

var exprRegex = regexp.MustCompile(`\$\{\{\s*([a-zA-Z0-9_.-]+)\s*\}\}`)

// Workflow represents a parsed GitHub Actions workflow file plus its AST.
type Workflow struct {
	Name          string          `yaml:"name"`
	Env           OrderedEnv      `yaml:"env"`
	Defaults      Defaults        `yaml:"defaults"`
	Jobs          map[string]*Job `yaml:"jobs"`
	RawNode       *yaml.Node      `yaml:"-"`
	OriginalBytes []byte          `yaml:"-"`
	FilePath      string          `yaml:"-"`
}

// DisplayName returns the workflow name or file path fallback.
func (w *Workflow) DisplayName() string {
	if strings.TrimSpace(w.Name) != "" {
		return w.Name
	}
	return w.FilePath
}

// SelectJob picks the requested job or auto-selects when the workflow has only one job.
func (w *Workflow) SelectJob(jobID string) (string, *Job, error) {
	if len(w.Jobs) == 0 {
		return "", nil, fmt.Errorf("workflow %s defines no jobs", w.FilePath)
	}
	if jobID != "" {
		job, ok := w.Jobs[jobID]
		if !ok {
			available := sortedJobIDs(w.Jobs)
			return "", nil, fmt.Errorf("job %q not found in %s (available: %s)", jobID, w.FilePath, strings.Join(available, ", "))
		}
		return jobID, job, nil
	}
	if len(w.Jobs) == 1 {
		for id, job := range w.Jobs {
			return id, job, nil
		}
	}
	available := sortedJobIDs(w.Jobs)
	return "", nil, fmt.Errorf("multiple jobs found in %s; specify --job (%s)", w.FilePath, strings.Join(available, ", "))
}

func sortedJobIDs(jobs map[string]*Job) []string {
	ids := make([]string, 0, len(jobs))
	for id := range jobs {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	return ids
}

// SortedJobIDs returns the workflow's job IDs in deterministic sorted order.
func (w *Workflow) SortedJobIDs() []string {
	return sortedJobIDs(w.Jobs)
}

// Defaults holds workflow or job-level defaults.
type Defaults struct {
	Run RunDefaults `yaml:"run"`
}

// RunDefaults holds default shell and working-directory values.
type RunDefaults struct {
	Shell            string `yaml:"shell"`
	WorkingDirectory string `yaml:"working-directory"`
}

// Job represents a single GitHub Actions job.
type Job struct {
	ID        string           `yaml:"-"`
	Name      string           `yaml:"name"`
	RunsOn    RunsOnValue      `yaml:"runs-on"`
	Container *ContainerConfig `yaml:"container"`
	Env       OrderedEnv       `yaml:"env"`
	Defaults  Defaults         `yaml:"defaults"`
	Steps     []Step           `yaml:"steps"`
}

// Step represents a single step inside a job.
type Step struct {
	Index            int        `yaml:"-"`
	ID               string     `yaml:"id"`
	Name             string     `yaml:"name"`
	If               string     `yaml:"if"`
	Uses             string     `yaml:"uses"`
	Run              string     `yaml:"run"`
	Env              OrderedEnv `yaml:"env"`
	WorkingDirectory string     `yaml:"working-directory"`
	Shell            string     `yaml:"shell"`
	ContinueOnError  bool       `yaml:"continue-on-error"`
	With             OrderedEnv `yaml:"with"`
}

// OrderedEnv is a string map decoded cleanly from YAML scalars.
type OrderedEnv map[string]string

// UnmarshalYAML coerces scalar values (numbers, booleans, strings) to string.
func (e *OrderedEnv) UnmarshalYAML(value *yaml.Node) error {
	if value.Kind != yaml.MappingNode {
		return fmt.Errorf("expected mapping for env/with, got kind %d", value.Kind)
	}
	out := make(OrderedEnv, len(value.Content)/2)
	for i := 0; i+1 < len(value.Content); i += 2 {
		k := value.Content[i].Value
		v := value.Content[i+1].Value
		out[k] = v
	}
	*e = out
	return nil
}

// RunsOnValue supports both `runs-on: ubuntu-latest` and `runs-on: [ubuntu-latest]`.
type RunsOnValue struct {
	Labels []string
}

// UnmarshalYAML decodes scalar or sequence runs-on values.
func (r *RunsOnValue) UnmarshalYAML(value *yaml.Node) error {
	switch value.Kind {
	case yaml.ScalarNode:
		if value.Value != "" {
			r.Labels = []string{value.Value}
		}
		return nil
	case yaml.SequenceNode:
		labels := make([]string, 0, len(value.Content))
		for _, n := range value.Content {
			if n.Value != "" {
				labels = append(labels, n.Value)
			}
		}
		r.Labels = labels
		return nil
	default:
		return fmt.Errorf("unsupported runs-on YAML kind %d", value.Kind)
	}
}

// ContainerConfig supports both `container: golang:1.23` and `container: { image: ..., env: ... }`.
type ContainerConfig struct {
	Image string     `yaml:"image"`
	Env   OrderedEnv `yaml:"env"`
}

// UnmarshalYAML decodes string or mapping container definitions.
func (c *ContainerConfig) UnmarshalYAML(value *yaml.Node) error {
	switch value.Kind {
	case yaml.ScalarNode:
		c.Image = value.Value
		return nil
	case yaml.MappingNode:
		type rawContainer ContainerConfig
		var rc rawContainer
		if err := value.Decode(&rc); err != nil {
			return err
		}
		*c = ContainerConfig(rc)
		return nil
	default:
		return fmt.Errorf("unsupported container YAML kind %d", value.Kind)
	}
}

// LoadWorkflow reads and parses a GitHub Actions workflow YAML file, preserving its AST.
func LoadWorkflow(filePath string) (*Workflow, error) {
	data, err := os.ReadFile(filePath)
	if err != nil {
		return nil, fmt.Errorf("read workflow %s: %w", filePath, err)
	}

	var doc yaml.Node
	if err := yaml.Unmarshal(data, &doc); err != nil {
		return nil, fmt.Errorf("parse YAML %s: %w", filePath, err)
	}
	if doc.Kind == 0 || len(doc.Content) == 0 {
		return nil, fmt.Errorf("workflow %s is empty", filePath)
	}

	var wf Workflow
	if err := doc.Decode(&wf); err != nil {
		return nil, fmt.Errorf("decode workflow %s: %w", filePath, err)
	}

	wf.RawNode = &doc
	wf.OriginalBytes = data
	wf.FilePath = filePath

	for id, job := range wf.Jobs {
		if job == nil {
			continue
		}
		job.ID = id
		for i := range job.Steps {
			job.Steps[i].Index = i + 1
		}
	}

	return &wf, nil
}

// ResolveImage determines the Docker image to pull/run for a job.
// Explicit --image overrides YAML `container:`, which overrides `runs-on:` mapping.
func ResolveImage(job *Job, overrideImage string) (string, error) {
	if strings.TrimSpace(overrideImage) != "" {
		return strings.TrimSpace(overrideImage), nil
	}
	if job.Container != nil && strings.TrimSpace(job.Container.Image) != "" {
		return strings.TrimSpace(job.Container.Image), nil
	}
	hasSelfHosted := false
	for _, label := range job.RunsOn.Labels {
		norm := strings.ToLower(strings.TrimSpace(label))
		switch norm {
		case "ubuntu-latest", "ubuntu-24.04":
			return "ubuntu:24.04", nil
		case "ubuntu-22.04":
			return "ubuntu:22.04", nil
		case "ubuntu-20.04":
			return "ubuntu:20.04", nil
		case "self-hosted":
			hasSelfHosted = true
		default:
			if strings.HasPrefix(norm, "macos-") || strings.HasPrefix(norm, "windows-") {
				return "", fmt.Errorf("runner %q is not supported by local Linux Docker containers (use an ubuntu-* runner or pass --image)", label)
			}
		}
	}
	if hasSelfHosted {
		return "ubuntu:24.04", nil
	}
	if len(job.RunsOn.Labels) == 0 {
		return "", fmt.Errorf("job %q specifies neither `container:` nor `runs-on:` (pass --image to specify one)", job.ID)
	}
	return "", fmt.Errorf("unsupported runs-on labels %v for job %q (pass --image to specify a Docker image)", job.RunsOn.Labels, job.ID)
}

// EffectiveEnv merges environment variables in GitHub Actions precedence:
// baseEnv (.env/.secrets/GITHUB_ENV) < workflow.env < job.container.env < job.env < step.env.
func EffectiveEnv(w *Workflow, j *Job, s *Step, baseEnv map[string]string) map[string]string {
	merged := make(map[string]string)
	copyMapInto(merged, baseEnv)
	if w != nil {
		copyMapInto(merged, w.Env)
	}
	if j != nil {
		if j.Container != nil {
			copyMapInto(merged, j.Container.Env)
		}
		copyMapInto(merged, j.Env)
	}
	if s != nil {
		copyMapInto(merged, s.Env)
	}
	return merged
}

func copyMapInto(dst, src map[string]string) {
	for k, v := range src {
		dst[k] = v
	}
}

// EffectiveWorkingDir computes the container working directory for a step.
func EffectiveWorkingDir(w *Workflow, j *Job, s *Step, workspaceDir string) string {
	return EffectiveWorkingDirExpand(w, j, s, workspaceDir, nil)
}

// EffectiveWorkingDirExpand is EffectiveWorkingDir with an optional expand function that
// resolves ${{ }} expressions in the configured working-directory before it is joined.
func EffectiveWorkingDirExpand(w *Workflow, j *Job, s *Step, workspaceDir string, expand func(string) string) string {
	if workspaceDir == "" {
		workspaceDir = DefaultWorkspaceDir
	}
	wd := ""
	if s != nil && s.WorkingDirectory != "" {
		wd = s.WorkingDirectory
	} else if j != nil && j.Defaults.Run.WorkingDirectory != "" {
		wd = j.Defaults.Run.WorkingDirectory
	} else if w != nil && w.Defaults.Run.WorkingDirectory != "" {
		wd = w.Defaults.Run.WorkingDirectory
	}
	if expand != nil {
		wd = expand(wd)
	}
	if wd == "" {
		return workspaceDir
	}
	if path.IsAbs(wd) {
		return path.Clean(wd)
	}
	return path.Clean(path.Join(workspaceDir, wd))
}

// EffectiveShell resolves the step's shell preference.
func EffectiveShell(w *Workflow, j *Job, s *Step) string {
	if s != nil && s.Shell != "" {
		return s.Shell
	}
	if j != nil && j.Defaults.Run.Shell != "" {
		return j.Defaults.Run.Shell
	}
	if w != nil && w.Defaults.Run.Shell != "" {
		return w.Defaults.Run.Shell
	}
	return ""
}

// DisplayStepName returns a concise human-readable label for a step.
func DisplayStepName(s *Step) string {
	if strings.TrimSpace(s.Name) != "" {
		return strings.TrimSpace(s.Name)
	}
	if strings.TrimSpace(s.Uses) != "" {
		return strings.TrimSpace(s.Uses)
	}
	for _, line := range strings.Split(s.Run, "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed != "" {
			if len(trimmed) > 40 {
				return trimmed[:37] + "..."
			}
			return trimmed
		}
	}
	return fmt.Sprintf("step %d", s.Index)
}

// Vars is the data available to ${{ ... }} expressions.
type Vars struct {
	Env       map[string]string
	Secrets   map[string]string
	Workspace string
	Steps     StepOutputs
}

// SubstituteVars expands basic ${{ env.KEY }}, ${{ secrets.KEY }}, and ${{ github.workspace }} expressions.
func SubstituteVars(input string, env map[string]string, secrets map[string]string, workspace string) string {
	return Vars{Env: env, Secrets: secrets, Workspace: workspace}.Substitute(input)
}

// Substitute expands ${{ env.KEY }}, ${{ secrets.KEY }}, ${{ github.workspace }}, and
// ${{ steps.<id>.outputs.<key> }}. Unset env, secret, and step output values become "".
// Any other expression is left unchanged.
func (v Vars) Substitute(input string) string {
	workspace := v.Workspace
	if workspace == "" {
		workspace = DefaultWorkspaceDir
	}
	return exprRegex.ReplaceAllStringFunc(input, func(match string) string {
		parts := exprRegex.FindStringSubmatch(match)
		if len(parts) != 2 {
			return match
		}
		expr := parts[1]
		switch {
		case expr == "github.workspace":
			return workspace
		case strings.HasPrefix(expr, "env."):
			return v.Env[strings.TrimPrefix(expr, "env.")]
		case strings.HasPrefix(expr, "secrets."):
			return v.Secrets[strings.TrimPrefix(expr, "secrets.")]
		case strings.HasPrefix(expr, "steps."):
			if p := strings.SplitN(expr, ".", 4); len(p) == 4 && p[2] == "outputs" {
				return v.Steps.Get(p[1], p[3])
			}
			return match
		default:
			return match
		}
	})
}

// IsCheckoutAction reports whether a `uses:` reference is actions/checkout.
func IsCheckoutAction(uses string) bool {
	u := strings.ToLower(strings.TrimSpace(uses))
	return u == "actions/checkout" || strings.HasPrefix(u, "actions/checkout@")
}
