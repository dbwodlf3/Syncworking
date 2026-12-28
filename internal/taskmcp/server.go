// Package taskmcp exposes the local Syncworking agent API over MCP stdio.
package taskmcp

import (
	"context"
	"errors"
	"flag"
	"os"
	"path/filepath"
	"sync"

	"github.com/dbwodlf3/Syncworking/internal/agentapi"
	"github.com/dbwodlf3/Syncworking/internal/handoff"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// Run is called before GUI, device discovery or headless enrollment starts.
func Run(ctx context.Context, args []string, version string) error {
	options, err := agentapi.ParseLaunch(args, os.Stderr)
	if errors.Is(err, flag.ErrHelp) {
		return nil
	}
	if err != nil {
		return err
	}
	filename := agentapi.TaskTokenFile
	if options.Manage {
		filename = agentapi.ManagementTokenFile
	}
	api, err := newLocalAPI(options.StateDir, options.Port, filename)
	if err != nil {
		return err
	}
	defer api.close()
	if version == "" {
		version = "dev"
	}
	if options.Manage {
		return runProjectServer(ctx, api, version)
	}
	c := &connection{api: api, expectedFolder: options.FolderID, clientName: "codex"}
	// Only intentionally public labels are read. Never inspect provider logins.
	c.profile = handoff.AgentProfile{Tool: os.Getenv("SYNCWORKING_AGENT_TOOL"), AccountAlias: os.Getenv("SYNCWORKING_ACCOUNT_ALIAS")}
	if !c.profile.Valid() {
		return errors.New("set both SYNCWORKING_AGENT_TOOL and SYNCWORKING_ACCOUNT_ALIAS to short public labels, or leave both unset")
	}
	if options.TaskHook != "" {
		c.clientName, c.contact = options.TaskHook, "hook"
		return c.taskHook(ctx, os.Stdin, os.Stdout)
	}
	if options.ClaudeProject {
		c.clientName, c.workspace = "claude", os.Getenv("CLAUDE_PROJECT_DIR")
		if !filepath.IsAbs(c.workspace) {
			return errors.New("Claude Code must supply an absolute CLAUDE_PROJECT_DIR")
		}
	} else if c.workspace, err = os.Getwd(); err != nil {
		return err
	}
	folder, err := c.bind(ctx)
	if err != nil && !errors.Is(err, errNotRunning) {
		return err
	}
	return c.serve(ctx, c.server(version, folder), &mcp.StdioTransport{})
}

// offerWhenRunning completes the tools of a server that started before the
// app. The SDK tells the client that its list has changed.
func offerWhenRunning(server *mcp.Server, offer func(context.Context) error) {
	var mu sync.Mutex
	offered := false
	server.AddReceivingMiddleware(func(next mcp.MethodHandler) mcp.MethodHandler {
		return func(ctx context.Context, method string, req mcp.Request) (mcp.Result, error) {
			if method == "tools/list" || method == "tools/call" {
				mu.Lock()
				if !offered {
					offered = offer(ctx) == nil
				}
				mu.Unlock()
			}
			return next(ctx, method, req)
		}
	})
}
