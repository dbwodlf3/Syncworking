package desktop

import (
	"context"
	"crypto/tls"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/dbwodlf3/Syncworking/internal/agentapi"
	"github.com/dbwodlf3/Syncworking/internal/peerrun"
)

// An agent runs a command on the other PC with the tools of its connector.
func TestPeerRunThroughMCP(t *testing.T) {
	pcs := testRunPCs(t)
	putFixture(t, filepath.Join(pcs.lent.path, "scene.txt"), "scene of the lender")
	session := mcpSession(t, pcs.borrower, pcs.ws.folder.Path, "-folder-id", pcs.ws.folder.ID)
	tools, err := session.ListTools(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	found := 0
	for _, tool := range tools.Tools {
		switch tool.Name {
		case "check_resources", "run_on_peer", "get_peer_run", "stop_peer_run":
			found++
			if len(tool.Description) > 2000 {
				t.Errorf("the description of %s has %d bytes, and clients cut off long ones", tool.Name, len(tool.Description))
			}
		}
	}
	if found != 4 || !strings.Contains(session.InitializeResult().Instructions, "run_on_peer") {
		t.Fatalf("%d of 4 tools", found)
	}

	var resources agentapi.Resources
	if mcpCall(t, session, "check_resources", struct{}{}, &resources); len(resources.OtherPCs) != 1 || resources.OtherPCs[0].Commands != agentapi.CommandsNeedApproval || resources.Advice == "" {
		t.Fatalf("%+v", resources)
	}
	release, reached := make(chan struct{}), make(chan struct{})
	pcs.answer = func(context.Context, string) consent { <-release; return granted }
	// The window opens when that call is over. Claude Code then waits for the
	// end of the command, and the user still has to hear of it.
	dial := pcs.borrower.borrowed.dial
	pcs.borrower.borrowed.dial = func(peer secretPeer) (*tls.Conn, error) { <-reached; return dial(peer) }
	in := command("type scene.txt& exit 3")
	in.SkipSync, in.WaitSeconds = true, new(0)
	var run agentapi.PeerRun
	if mcpCall(t, session, "run_on_peer", in, &run); run.Status != agentapi.RunSendingFiles {
		t.Fatalf("%+v", run)
	}
	claude := mcpSession(t, pcs.borrower, pcs.ws.folder.Path, "-claude-project", "-folder-id", pcs.ws.folder.ID)
	time.AfterFunc(200*time.Millisecond, func() { close(reached) })
	if mcpCall(t, claude, "get_peer_run", agentapi.GetPeerRun{RunID: run.RunID, WaitSeconds: new(1500)}, &run); run.Status != agentapi.RunNeedsApproval || !strings.Contains(run.Message, "Tell the user") {
		t.Fatalf("%+v", run)
	}
	start := time.Now()
	if mcpCall(t, claude, "get_peer_run", agentapi.GetPeerRun{RunID: run.RunID, WaitSeconds: new(1)}, &run); run.Status != agentapi.RunNeedsApproval || time.Since(start) < time.Second {
		t.Fatalf("%+v after %v", run, time.Since(start))
	}
	close(release)
	if mcpCall(t, session, "get_peer_run", agentapi.GetPeerRun{RunID: run.RunID}, &run); run.Status != agentapi.RunExited || *run.ExitCode != 3 || run.Output != "scene of the lender" {
		t.Fatalf("%+v", run)
	}
	rejectedTool(t, session, "get_peer_run", agentapi.GetPeerRun{RunID: run.RunID, WaitSeconds: new(51)})
	rejectedTool(t, session, "get_peer_run", agentapi.GetPeerRun{RunID: "unknown"})
	rejectedTool(t, session, "get_peer_run", map[string]any{"run_id": run.RunID, "detach": true})
	rejectedTool(t, session, "run_on_peer", map[string]any{"command": " "})

	in = agentapi.StartPeerRun{Command: "ping -n 60 127.0.0.1 >nul", Shell: peerrun.Cmd, SkipSync: true, WaitSeconds: new(0)}
	if mcpCall(t, session, "run_on_peer", in, &run); run.Device != "Workstation" {
		t.Fatalf("%+v", run)
	}
	await(t, "start of the command", func() bool {
		mcpCall(t, session, "get_peer_run", agentapi.GetPeerRun{RunID: run.RunID, WaitSeconds: new(0)}, &run)
		return run.Status == agentapi.RunRunning
	})
	if mcpCall(t, session, "stop_peer_run", agentapi.StopPeerRun{RunID: run.RunID}, &run); run.Status != agentapi.RunStopped {
		t.Fatalf("%+v", run)
	}
	await(t, "end of the command", func() bool { return !pcs.lender.peerRunsActive() })
}
