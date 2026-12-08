// Package taskmcp exposes the local Syncworking agent API over MCP stdio.
package taskmcp

import (
	"context"
	"errors"
	"flag"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/dbwodlf3/Syncworking/internal/agentapi"
	"github.com/dbwodlf3/Syncworking/internal/projects"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// Run is called before GUI, device discovery or headless enrollment starts.
func Run(ctx context.Context, args []string, version string) error {
	flags := flag.NewFlagSet("mcp", flag.ContinueOnError)
	portFlag := flags.String("api-port", "", "override this instance's API port on 127.0.0.1")
	folderID := flags.String("folder-id", "", "require the originally registered folder")
	state := flags.String("state-dir", "", "local directory containing the agent-api-token file")
	claudeProject := flags.Bool("claude-project", false, "use the project root supplied by Claude Code")
	manage := flags.Bool("manage", false, "inspect and manage this computer's Syncworking projects from any directory")
	hook := flags.String("task-hook", "", "handle a Codex or Claude Code task lifecycle hook (codex or claude)")
	if err := flags.Parse(args); err != nil {
		return err
	}
	projectID, _, _ := strings.Cut(*folderID, "-")
	if flags.NArg() != 0 || (*folderID != "" && (*manage || !projects.ValidID(projectID) || !projects.ValidFolderID(projectID, *folderID))) || (*hook != "" && (*manage || (*hook != "codex" && *hook != "claude"))) {
		return errors.New("usage: mcp [-api-port PORT] [-state-dir DIRECTORY] [-claude-project] [-folder-id ID] [-manage | -task-hook codex|claude]")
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
	var port int
	var err error
	if *portFlag != "" {
		port, err = strconv.Atoi(*portFlag)
	} else {
		port, err = agentapi.Port(*state)
	}
	if err != nil || port < 1 || port > 65535 {
		return errors.New("a valid local agent API port is required")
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
	c := newConnection(port, token, config)
	c.expectedFolder = *folderID
	c.clientName = "codex"
	if *claudeProject {
		c.clientName = "claude"
	}
	defer c.client.CloseIdleConnections()
	if *hook != "" {
		c.clientName, c.contact = *hook, "hook"
		return c.taskHook(ctx, *state, *hook, os.Stdin, os.Stdout)
	}
	if version == "" {
		version = "dev"
	}
	if *manage {
		var caps struct {
			CanManage       *bool `json:"can_manage_projects"`
			OpenPeerDesktop bool  `json:"can_open_peer_desktop"`
		}
		if err := c.do(ctx, "GET", "/projects", nil, "", nil, &caps); err != nil {
			return err
		}
		if caps.CanManage == nil {
			return errors.New("update the running Syncworking instance to a version with the project API")
		}
		return c.projectServer(version, *caps.CanManage, caps.OpenPeerDesktop).Run(ctx, &mcp.StdioTransport{})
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
	server := c.server(version)
	if c.expectedFolder != "" && c.folderPeerDesktop {
		// The installed folder connector may launch the local paired viewer.
		// Its reporting tools continue to use the task credential.
		if token, err := agentapi.ReadToken(*state, agentapi.ManagementTokenFile); err == nil {
			viewer := *c
			viewer.token = token
			addFolderTool[agentapi.PeerSSH, agentapi.PeerSSHStatus](server, &viewer, "ssh", "check_peer_ssh",
				"Check the SSH response from the selected direct LAN device in list_peer_desktops before using native SSH. Returns the live address, port, port source and status.", true)
			addFolderTool[struct{}, agentapi.DesktopPeers](server, &viewer, "desktop", "list_peer_desktops",
				"Find the named PC for desktop work. Lists approved devices on a live direct LAN connection in this project, including PCs with no worker offer or AI session.", true)
			addFolderTool[agentapi.FolderPeerDesktop, agentapi.PeerDesktopWindow](server, &viewer, "desktop", "open_peer_desktop",
				"Open or reuse the paired Moonlight desktop for the PC selected in list_peer_desktops. Omit if_ready for a specifically requested PC. Use if_ready=true for a spare PC chosen from list_workers. Operate its apps with your local computer-use tool using the returned pid.", false)
		}
	}
	return server.Run(ctx, &mcp.StdioTransport{})
}
