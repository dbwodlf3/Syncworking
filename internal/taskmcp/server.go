// Package taskmcp exposes the local Syncworking agent API over MCP stdio.
package taskmcp

import (
	"context"
	"errors"
	"flag"
	"os"
	"path/filepath"

	"github.com/dbwodlf3/Syncworking/internal/agentapi"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// Run is called before GUI, device discovery or headless enrollment starts.
func Run(ctx context.Context, args []string, version string) error {
	flags := flag.NewFlagSet("mcp", flag.ContinueOnError)
	port := flags.Int("api-port", 22255, "Syncworking API port on 127.0.0.1")
	state := flags.String("state-dir", "", "local directory containing the agent-api-token file")
	claudeProject := flags.Bool("claude-project", false, "use the project root supplied by Claude Code")
	manage := flags.Bool("manage", false, "inspect and manage this computer's Syncworking projects from any directory")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.NArg() != 0 || *port < 1 || *port > 65535 {
		return errors.New("usage: mcp [-api-port PORT] [-state-dir DIRECTORY] [-claude-project] [-manage]")
	}
	if *state == "" {
		config, err := os.UserConfigDir()
		if err != nil {
			return err
		}
		*state = filepath.Join(config, "Syncworking")
	}
	if !filepath.IsAbs(*state) {
		return errors.New("the state directory must be absolute")
	}
	config, err := agentapi.ClientTLS(*state)
	if err != nil {
		return errors.New("cannot load the local API certificate; start the updated Syncworking instance and check the state directory")
	}
	filename := agentapi.TaskTokenFile
	if *manage {
		filename = agentapi.ManagementTokenFile
	}
	token, err := agentapi.ReadToken(*state, filename)
	if errors.Is(err, os.ErrNotExist) {
		return errors.New("could not find the local agent API token; start Syncworking and check its state directory")
	}
	if err != nil {
		return err
	}
	c := newConnection(*port, token, config)
	defer c.client.CloseIdleConnections()
	if version == "" {
		version = "dev"
	}
	if *manage {
		var caps struct {
			CanManage *bool `json:"can_manage_projects"`
		}
		if err := c.do(ctx, "GET", "/projects", nil, "", nil, &caps); err != nil {
			return err
		}
		if caps.CanManage == nil {
			return errors.New("update the running Syncworking instance to a version with the project API")
		}
		return c.projectServer(version, *caps.CanManage).Run(ctx, &mcp.StdioTransport{})
	}
	if *claudeProject {
		c.workspace = os.Getenv("CLAUDE_PROJECT_DIR")
		if !filepath.IsAbs(c.workspace) {
			return errors.New("Claude Code must supply an absolute CLAUDE_PROJECT_DIR")
		}
	} else if c.workspace, err = os.Getwd(); err != nil {
		return err
	}
	if err := c.bind(ctx); err != nil {
		return err
	}
	return c.server(version).Run(ctx, &mcp.StdioTransport{})
}
