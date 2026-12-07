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
	addFolderTool[handoff.Empty, handoff.Workers](s, c, "handoffs", handoff.ListWorkersTool, "Discover agents offering resources in this shared folder. Availability and timestamps are last advertised.", true)
	addFolderTool[handoff.Request, handoff.Job](s, c, "handoffs", handoff.RequestHandoffTool, "Request a compute job, independent file verification, or a text review. Omit worker_id for automatic assignment to a matching peer. Verify and review run on the receiving PC and publish evidence.", false)
	addFolderTool[handoff.Filter, handoff.List](s, c, "handoffs", handoff.ListHandoffsTool, "Check the folder's requests, progress, issues, replies and completions. Filter by your worker ID to see your inbox.", true)
	addFolderTool[handoff.Lookup, handoff.Detail](s, c, "handoffs", handoff.GetHandoffTool, "Read the specification and latest reports. Optionally verify local input or output delivery. Returned paths are relative to the shared folder root.", true)
	addFolderTool[handoff.Progress, handoff.Report](s, c, "handoffs", handoff.ReportHandoffTool, "Accept with working after inputs arrive. Report progress, an issue, or decline. Complete after writing all promised output files.", false)
	addFolderTool[handoff.Reply, handoff.Job](s, c, "handoffs", handoff.ReplyHandoffTool, "Answer the worker's question or clarify your own open request. Use its separate reply revision.", false)
}
