package taskmcp

import (
	"github.com/dbwodlf3/Syncworking/internal/agentapi"
	"github.com/dbwodlf3/Syncworking/internal/handoff"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func (c *connection) addHandoffTools(s *mcp.Server) {
	mcp.AddTool(s, &mcp.Tool{Name: handoff.AdvertiseWorkerTool, Description: "Offer this agent's hardware and software in the current share, or set available=false to stop taking new requests. The offer is renewed while this connection is open and withdrawn when it closes.", Annotations: &reports}, c.advertise)
	addFolderTool[handoff.WorkerFilter, handoff.Workers](s, c, "handoffs", handoff.ListWorkersTool, "Find a PC for request_handoff or open_app_session. A plain command needs no worker: use run_on_peer when it is offered. For work driven by this chat, set ready_remote_only=true and no_remote_ai=true. Select a connected PC by device, service, tags and available resources. The verify service works on every receiver. A batch program offers compute.<profile> and an app offers app.<profile>. An empty filter also lists local, busy, manual and older offers.", &reads)
	addFolderTool[handoff.OpenApp, handoff.AppState](s, c, "handoffs", handoff.OpenAppTool, "Open a session on a different PC offering an app.<profile>. Retain the private session_key. Read get_app_session until the ready receipt arrives. Call stop_app_session when finished.", &acts)
	addFolderTool[handoff.AppScript, handoff.AppState](s, c, "handoffs", handoff.RunAppTool, "Submit a script to the open app. Write one advertised command per line, for example samples(32) then render() on the next line. Supply the sequence of the last receipt as after.", &acts)
	addFolderTool[handoff.AppLookup, handoff.AppState](s, c, "handoffs", handoff.GetAppTool, "Read a session's current state, step log, error line and output files. Use verify=true before consuming local results. Each step's receipt remains available by sequence.", &reads)
	addFolderTool[handoff.AppStop, handoff.AppState](s, c, "handoffs", handoff.StopAppTool, "Ask the receiver to interrupt active work and release the app. Poll get_app_session for acknowledgement.", &acts)
	addFolderTool[handoff.Request, handoff.Job](s, c, "handoffs", handoff.RequestHandoffTool, "Request a project job on another PC. For a build, a test suite or another command, use run_on_peer when it is offered. For compute.* services, supply the advertised input base names and omit output_paths. The built-in compute.wasi runs a portable test, build tool or data transform supplied by this chat. Provide a WASI Preview 1 task.wasm and an inputs.zip mounted read-only at /project. Optional top-level args.json is a string array and stdin.bin supplies stdin. Check run.json exit_code and stderr, and use result.bin for stdout after verified delivery.", &acts)
	addFolderTool[agentapi.HandoffFilter, agentapi.HandoffList](s, c, "handoffs", handoff.ListHandoffsTool, "Check the folder's requests, progress, issues, replies and completions. Open requests come first, then the newest. Filter by your worker ID to see your inbox. state tells failed, timed-out, interrupted, cancelled and declined jobs apart, and shows jobs that only wait for files to sync.", &reads)
	addFolderTool[handoff.Lookup, handoff.Detail](s, c, "handoffs", handoff.GetHandoffTool, "Read the specification and latest reports. The result of a verify or review job is in the report. For a job with output files, use verify=outputs before consuming them. Returned paths are relative to the shared folder root.", &reads)
	addFolderTool[handoff.Progress, handoff.Report](s, c, "handoffs", handoff.ReportHandoffTool, "Accept with working after inputs arrive. Report progress, an issue, or decline. Complete after writing all promised output files.", &reports)
	addFolderTool[handoff.Reply, handoff.Job](s, c, "handoffs", handoff.ReplyHandoffTool, "Answer the worker's question or clarify your own open request. Use its separate reply revision.", &reports)
	addFolderTool[handoff.CancelRequest, handoff.Job](s, c, "handoffs", handoff.CancelHandoffTool, "Withdraw your own open request, for example after its input files changed. A program that already runs for it is ended. Use stop_app_session for an app session.", &acts)
}
