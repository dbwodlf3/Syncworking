package agentapi

type Checkpoint struct {
	ChangedPaths []string `json:"changed_paths,omitempty" jsonschema:"Files changed so far, relative to the current working directory."`
	NextStep     string   `json:"next_step,omitempty" jsonschema:"First concrete step when resuming work."`
}

type CheckScope struct {
	Paths  []string `json:"paths" jsonschema:"Planned edit paths relative to this working directory."`
	TaskID string   `json:"task_id,omitempty" jsonschema:"Exclude this task when rechecking its scope."`
}

type ScopeMatch struct {
	ID     string   `json:"id"`
	Kind   string   `json:"kind"`
	Title  string   `json:"title"`
	Device string   `json:"device"`
	Paths  []string `json:"paths"`
}

type ScopeResult struct {
	Overlaps []ScopeMatch `json:"overlaps"`
}
