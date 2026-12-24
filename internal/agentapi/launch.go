package agentapi

import (
	"errors"
	"flag"
	"io"
	"strings"

	"github.com/dbwodlf3/Syncworking/internal/projects"
)

// LaunchOptions are the options of the mcp command. Client setup reads the
// entries that people wrote by hand with the same parser.
type LaunchOptions struct {
	Port          string
	FolderID      string
	StateDir      string
	TaskHook      string
	ClaudeProject bool
	Manage        bool
}

// ParseLaunch reads the arguments after "mcp". The usage goes to output.
func ParseLaunch(args []string, output io.Writer) (LaunchOptions, error) {
	var o LaunchOptions
	flags := flag.NewFlagSet("mcp", flag.ContinueOnError)
	flags.SetOutput(output)
	flags.StringVar(&o.Port, "api-port", "", "override this instance's API port on 127.0.0.1")
	flags.StringVar(&o.FolderID, "folder-id", "", "require the originally registered folder")
	flags.StringVar(&o.StateDir, "state-dir", "", "local directory containing the agent-api-token file")
	flags.BoolVar(&o.ClaudeProject, "claude-project", false, "use the project root supplied by Claude Code")
	flags.BoolVar(&o.Manage, "manage", false, "inspect and manage this computer's Syncworking projects from any directory")
	flags.StringVar(&o.TaskHook, "task-hook", "", "handle a Codex or Claude Code task lifecycle hook (codex or claude)")
	if err := flags.Parse(args); err != nil {
		return o, err
	}
	projectID, _, _ := strings.Cut(o.FolderID, "-")
	wrongFolder := o.FolderID != "" && (o.Manage || !projects.ValidID(projectID) || !projects.ValidFolderID(projectID, o.FolderID))
	wrongHook := o.TaskHook != "" && (o.Manage || (o.TaskHook != "codex" && o.TaskHook != "claude"))
	if flags.NArg() != 0 || wrongFolder || wrongHook {
		return o, errors.New("usage: mcp [-api-port PORT] [-state-dir DIRECTORY] [-claude-project] [-folder-id ID] [-manage | -task-hook codex|claude]")
	}
	return o, nil
}
