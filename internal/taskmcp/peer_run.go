package taskmcp

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/dbwodlf3/Syncworking/internal/agentapi"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

const peerRunInstructions = "Before a build, a test suite or another heavy command, call check_resources. If this PC is short of CPU or memory, or the user names another PC, use run_on_peer."

const (
	checkResourcesDescription = "See whether this PC is short of CPU or memory, and what the other PCs of this project have to spare right now. Call it before a build, a full test suite or another heavy command. A PC that has joined the project sees only the Manager's PC. The result also lists the commands that this folder has started on other PCs."

	runOnPeerDescription = "Run a command on another PC of this project, in its synced copy of this folder, with the CPU and memory of that PC. For builds, test suites and other heavy commands. Keep small commands and Git here. " +
		"Your saved files are there before it starts, and files that it writes come back here. A file that a program is still writing arrives after it has been closed. What .stignore in the root of the folder lists on either PC is not synced, such as .git, .env files, keys, node_modules, .venv, caches, logs, *.tmp, /build and /outputs. That PC needs its own dependencies then, and results in those places do not come back. " +
		"Do not change files that the command reads or writes until it has ended, because its version would replace yours. It gets no keyboard input, its ports are on that PC, and programs that it leaves in the background end with it. Do not install software there unless the user asks for it. " +
		"The first command from this PC opens a window there that only a person can answer. If this call times out, use check_resources to see whether the command still runs before you start it again."

	getPeerRunDescription = "Wait for a command from run_on_peer to end, and read its state and output. While it runs, you get only the latest lines. Use this instead of wait_for_work, which does not know these commands."

	stopPeerRunDescription = "End a command from run_on_peer and everything that it has started."
)

func (peer *connection) addPeerRunTools(server *mcp.Server) {
	addFolderTool[struct{}, agentapi.Resources](server, peer, "run", "check_resources", checkResourcesDescription, &readsPeer)
	addFolderTool[agentapi.StartPeerRun, agentapi.PeerRun](server, peer, "run", "run_on_peer", runOnPeerDescription, &acts)
	description := getPeerRunDescription
	if peer.longestWait() > shortWait {
		description += " wait_seconds can be up to 1500 here, so a single call can wait for a long build."
	} else {
		description += " wait_seconds can be up to 50."
	}
	mcp.AddTool(server, &mcp.Tool{Name: "get_peer_run", Description: description, Annotations: &readsPeer}, peer.getPeerRun)
	addFolderTool[agentapi.StopPeerRun, agentapi.PeerRun](server, peer, "run", "stop_peer_run", stopPeerRunDescription, &acts)
}

// shortWait keeps a call below the minute after which Codex gives up on it.
const shortWait = 50 * time.Second

// longestWait is longer for Claude Code. It moves a long call to the background
// and gives up on one without an answer after 30 minutes.
func (c *connection) longestWait() time.Duration {
	if c.clientName == "claude" {
		return 25 * time.Minute
	}
	return shortWait
}

// getPeerRun waits with several short requests, because the local API answers
// each within a minute.
func (peer *connection) getPeerRun(ctx context.Context, _ *mcp.CallToolRequest, in agentapi.GetPeerRun) (*mcp.CallToolResult, agentapi.PeerRun, error) {
	seconds := 45
	if in.WaitSeconds != nil {
		seconds = *in.WaitSeconds
	}
	if seconds < 0 || seconds > int(peer.longestWait()/time.Second) {
		return nil, agentapi.PeerRun{}, errors.New("wait_seconds is out of range; see the description of this tool")
	}
	wait := time.Duration(seconds) * time.Second
	for end := time.Now().Add(wait); ; {
		seconds := int(min(max(time.Until(end), 0), shortWait).Round(time.Second).Seconds())
		in.WaitSeconds = &seconds
		asked := time.Now()
		var run agentapi.PeerRun
		if err := peer.request(ctx, http.MethodPost, "/run/get_peer_run", "", "", in, &run); err != nil {
			return nil, run, err
		}
		// An early answer has something for the user, such as an open question.
		if !run.Active() || time.Since(asked) < time.Duration(seconds)*time.Second || time.Until(end) < time.Second {
			return nil, run, nil
		}
	}
}
