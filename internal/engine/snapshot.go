package engine

// Snapshot captures the clean pre-step container image and accumulated runner env/PATH state.
// Snapshot[i] represents the clean state right BEFORE step index i runs.
type Snapshot struct {
	StepIndex   int
	ImageID     string
	Env         map[string]string
	PathEntries []string
}

func cloneEnvMap(src map[string]string) map[string]string {
	dst := make(map[string]string, len(src))
	for k, v := range src {
		dst[k] = v
	}
	return dst
}
