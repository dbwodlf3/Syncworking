package taskmcp

import (
	"context"
	"net/http"

	"github.com/dbwodlf3/Syncworking/internal/handoff"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func addFolderTool[In, Out any](s *mcp.Server, c *connection, group, name, description string, readOnly bool) {
	tool := &mcp.Tool{Name: name, Description: description, Annotations: &mcp.ToolAnnotations{ReadOnlyHint: readOnly}}
	mcp.AddTool(s, tool, func(ctx context.Context, _ *mcp.CallToolRequest, in In) (*mcp.CallToolResult, Out, error) {
		var out Out
		err := c.request(ctx, http.MethodPost, c.folderPath+"/"+group+"/"+name, "", "", in, &out)
		return nil, out, err
	})
}

func (c *connection) addHandoffTools(s *mcp.Server) {
	addFolderTool[handoff.Advertise, handoff.Worker](s, c, "handoffs", handoff.AdvertiseWorkerTool, "Offer this agent's hardware and software in the current share, or set available=false to stop taking new requests.", false)
	addFolderTool[handoff.WorkerFilter, handoff.Workers](s, c, "handoffs", handoff.ListWorkersTool, "For work driven by this chat, set ready_remote_only=true and no_remote_ai=true. Select a connected PC by device, service, tags and available resources. The verify service works on every receiver. A batch program offers compute.<profile> and an app offers app.<profile>. An empty filter also lists local, busy, manual and older offers.", true)
	addFolderTool[handoff.OpenApp, handoff.AppState](s, c, "handoffs", handoff.OpenAppTool, "Open a session on a different PC offering an app.<profile>. Retain the private session_key. Read get_app_session until the ready receipt arrives.", false)
	addFolderTool[handoff.AppScript, handoff.AppState](s, c, "handoffs", handoff.RunAppTool, "Submit a script to the open app. Write one advertised command per line, for example samples(32) then render() on the next line. Supply the sequence of the last receipt as after.", false)
	addFolderTool[handoff.AppLookup, handoff.AppState](s, c, "handoffs", handoff.GetAppTool, "Read a session's current state, step log, error line and output files. Use verify=true before consuming local results. Each step's receipt remains available by sequence.", true)
	addFolderTool[handoff.AppStop, handoff.AppState](s, c, "handoffs", handoff.StopAppTool, "Ask the receiver to interrupt active work and release the app. Poll get_app_session for acknowledgement.", false)
	addFolderTool[handoff.Request, handoff.Job](s, c, "handoffs", handoff.RequestHandoffTool, "Request a project job on another PC. For compute.* services, supply the advertised input base names and omit output_paths. The built-in compute.wasi runs a portable test, build tool or data transform supplied by this chat. Provide a WASI Preview 1 task.wasm and an inputs.zip mounted read-only at /project. Optional top-level args.json is a string array and stdin.bin supplies stdin. Check run.json exit_code and stderr, and use result.bin for stdout after verified delivery.", false)
	addFolderTool[handoff.Filter, handoff.List](s, c, "handoffs", handoff.ListHandoffsTool, "Check the folder's requests, progress, issues, replies and completions. Filter by your worker ID to see your inbox.", true)
	addFolderTool[handoff.Lookup, handoff.Detail](s, c, "handoffs", handoff.GetHandoffTool, "Read the specification and latest reports. Optionally verify local input or output delivery. Returned paths are relative to the shared folder root.", true)
	addFolderTool[handoff.Progress, handoff.Report](s, c, "handoffs", handoff.ReportHandoffTool, "Accept with working after inputs arrive. Report progress, an issue, or decline. Complete after writing all promised output files.", false)
	addFolderTool[handoff.Reply, handoff.Job](s, c, "handoffs", handoff.ReplyHandoffTool, "Answer the worker's question or clarify your own open request. Use its separate reply revision.", false)
}
