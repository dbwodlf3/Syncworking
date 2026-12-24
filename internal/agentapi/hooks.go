package agentapi

// The task hook runs before each client tool that can change files and after
// each task report. Client setup writes these names into the hook settings.
var (
	EditTools   = []string{"Bash", "PowerShell", "exec_command", "apply_patch", "Edit", "Write", "MultiEdit", "NotebookEdit"}
	ReportTools = []string{"mcp__syncworking__start_task", "mcp__syncworking__update_task", "mcp__syncworking__complete_task"}
)
