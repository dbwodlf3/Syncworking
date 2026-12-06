package taskmcp

import (
	"context"
	"net/http"

	"github.com/dbwodlf3/Syncworking/internal/handoff"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func addHandoffTool[In, Out any](s *mcp.Server, c *connection, name, description string, readOnly bool) {
	tool := &mcp.Tool{Name: name, Description: description, Annotations: &mcp.ToolAnnotations{ReadOnlyHint: readOnly}}
	mcp.AddTool(s, tool, func(ctx context.Context, _ *mcp.CallToolRequest, in In) (*mcp.CallToolResult, Out, error) {
		var out Out
		err := c.request(ctx, http.MethodPost, c.folderPath+"/handoffs/"+name, "", "", in, &out)
		return nil, out, err
	})
}

func (c *connection) addHandoffTools(s *mcp.Server) {
	addHandoffTool[handoff.Advertise, handoff.Worker](s, c, handoff.AdvertiseWorkerTool, "Offer this agent's hardware and software in the current share, or set available=false to stop taking new requests.", false)
	addHandoffTool[handoff.Empty, handoff.Workers](s, c, handoff.ListWorkersTool, "Discover agents offering resources in this shared folder. Availability and timestamps are last advertised.", true)
	addHandoffTool[handoff.Request, handoff.Job](s, c, handoff.RequestHandoffTool, "Ask one advertised worker to do a bounded job. Describe success criteria and declare inputs and expected outputs. Input files are hashed locally.", false)
	addHandoffTool[handoff.Filter, handoff.List](s, c, handoff.ListHandoffsTool, "Check the folder's requests, progress, issues, replies and completions. Filter by your worker ID to see your inbox.", true)
	addHandoffTool[handoff.Lookup, handoff.Detail](s, c, handoff.GetHandoffTool, "Read the specification and latest reports. Optionally verify local input or output delivery. Returned paths are relative to the shared folder root.", true)
	addHandoffTool[handoff.Progress, handoff.Report](s, c, handoff.ReportHandoffTool, "Accept with working after inputs arrive. Report progress, an issue, or decline. Complete after writing all promised output files.", false)
	addHandoffTool[handoff.Reply, handoff.Job](s, c, handoff.ReplyHandoffTool, "Answer the worker's question or clarify your own open request. Use its separate reply revision.", false)
}
