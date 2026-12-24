package agentapi

import "github.com/dbwodlf3/Syncworking/internal/conflicts"

type Checkpoint struct {
	ChangedPaths []string `json:"changed_paths,omitempty" jsonschema:"Files changed so far, relative to the current working directory. Up to 32 paths and 1024 UTF-8 bytes in total. Name a parent directory for more files."`
	NextStep     string   `json:"next_step,omitempty" jsonschema:"First concrete step when resuming work, up to 1024 UTF-8 bytes."`
}

type CheckScope struct {
	Paths          []string `json:"paths" jsonschema:"Planned edit paths relative to this working directory."`
	TaskID         string   `json:"task_id,omitempty" jsonschema:"Exclude this task when rechecking its scope."`
	ConflictOffset int      `json:"conflict_offset,omitempty" jsonschema:"Use file_conflicts.next_offset with the same paths to read more conflict pairs."`
}

type ScopeMatch struct {
	ID     string   `json:"id"`
	Kind   string   `json:"kind"`
	Title  string   `json:"title"`
	Device string   `json:"device"`
	Paths  []string `json:"paths"`

	InUnsharedWorktree bool `json:"in_unshared_worktree,omitempty" jsonschema:"The other agent changes these files in a Git worktree of its own. They reach this folder once they are merged there."`
}

type ScopeResult struct {
	Overlaps      []ScopeMatch    `json:"overlaps"`
	FileConflicts *ScopeConflicts `json:"file_conflicts,omitempty"`
}

type ScopeConflicts struct {
	Status     conflicts.ScanStatus `json:"status" jsonschema:"pending before the folder is scanned, partial if the scan was incomplete, or ready."`
	Total      int                  `json:"total" jsonschema:"Number of known matching original and copy pairs."`
	Pairs      []ConflictPair       `json:"pairs" jsonschema:"Listed paths relative to the current working directory."`
	NextOffset int                  `json:"next_offset,omitempty" jsonschema:"Next conflict_offset for check_work_scope when more pairs are available."`
}
