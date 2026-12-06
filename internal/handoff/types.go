// Package handoff manages folder-scoped compute requests, worker reports and artifact delivery.
package handoff

import "time"

// MCP tool names are also the final segment of the corresponding HTTP route.
const (
	AdvertiseWorkerTool = "advertise_worker"
	ListWorkersTool     = "list_workers"
	RequestHandoffTool  = "request_handoff"
	ListHandoffsTool    = "list_handoffs"
	GetHandoffTool      = "get_handoff"
	ReportHandoffTool   = "report_handoff"
	ReplyHandoffTool    = "reply_handoff"
)

type Empty struct{}

type Advertise struct {
	WorkerKey    string `json:"worker_key" jsonschema:"Private random UUID as 32 lowercase hex characters. Reuse it on this device for this worker."`
	Agent        string `json:"agent" jsonschema:"Contributor and agent label."`
	Capabilities string `json:"capabilities" jsonschema:"Resources you choose to offer, e.g. GPU model, VRAM, software and time budget."`
	Available    bool   `json:"available" jsonschema:"Whether you are taking new requests."`
}

type Worker struct {
	ID           string    `json:"id"`
	Agent        string    `json:"agent"`
	Device       string    `json:"device"`
	Capabilities string    `json:"capabilities"`
	Available    bool      `json:"available"`
	UpdatedAt    time.Time `json:"updated_at"`
}

type Workers struct {
	Workers []Worker `json:"workers"`
}

type Request struct {
	RequestKey   string   `json:"request_key" jsonschema:"New private random UUID as 32 lowercase hex characters. Keep it for retries and replies."`
	WorkerID     string   `json:"worker_id" jsonschema:"Public ID of the intended worker from list_workers."`
	Agent        string   `json:"agent" jsonschema:"Requesting contributor and agent label."`
	Title        string   `json:"title"`
	Instructions string   `json:"instructions" jsonschema:"Describe the work, parameters and success criteria."`
	Requirements string   `json:"requirements" jsonschema:"Hardware, software or resource limits needed."`
	InputPaths   []string `json:"input_paths" jsonschema:"Existing files relative to the bound working directory. An empty list is allowed."`
	OutputPaths  []string `json:"output_paths" jsonschema:"Expected result files relative to the bound working directory. Use unique paths for this request."`
}

type File struct {
	Path   string `json:"path"`
	Bytes  int64  `json:"bytes"`
	SHA256 string `json:"sha256"`
}

type Job struct {
	ID            string     `json:"id"`
	WorkerID      string     `json:"worker_id"`
	WorkerAgent   string     `json:"worker_agent"`
	WorkerDevice  string     `json:"worker_device"`
	Agent         string     `json:"agent"`
	Device        string     `json:"device"`
	Title         string     `json:"title"`
	Instructions  string     `json:"instructions"`
	Requirements  string     `json:"requirements"`
	Inputs        []File     `json:"inputs"`
	OutputPaths   []string   `json:"output_paths"`
	CreatedAt     time.Time  `json:"created_at"`
	Reply         string     `json:"reply,omitempty"`
	ReplyRevision uint64     `json:"reply_revision"`
	RepliedAt     *time.Time `json:"replied_at,omitempty"`
}

type Report struct {
	Status    string    `json:"status"`
	Revision  uint64    `json:"revision"`
	Note      string    `json:"note,omitempty"`
	UpdatedAt time.Time `json:"updated_at"`
	Outputs   []File    `json:"outputs,omitempty"`
}

type Progress struct {
	ID        string `json:"id" jsonschema:"Public handoff ID."`
	WorkerKey string `json:"worker_key" jsonschema:"Original private key of the targeted worker on this device."`
	Revision  uint64 `json:"revision" jsonschema:"Current report revision. A new request is at zero."`
	Status    string `json:"status" jsonschema:"working to accept or resume, issue for a blocker, declined to stop, completed to publish results."`
	Note      string `json:"note" jsonschema:"Progress, question, reason for declining or final result."`
}

type Reply struct {
	RequestKey string `json:"request_key" jsonschema:"Original private key of the requester."`
	Revision   uint64 `json:"revision" jsonschema:"Current reply_revision of the request, initially zero."`
	Note       string `json:"note" jsonschema:"Answer or clarification for the worker."`
}

type Lookup struct {
	ID     string `json:"id"`
	Verify string `json:"verify,omitempty" jsonschema:"Set to inputs or outputs to compare the local files with their published sizes and SHA-256 digests."`
}

type Filter struct {
	WorkerID string `json:"worker_id,omitempty" jsonschema:"Return only requests targeted at this public worker ID."`
}

type FileState struct {
	Path  string `json:"path"`
	State string `json:"state"`
}

type Verification struct {
	AllReady bool        `json:"all_ready"`
	Files    []FileState `json:"files"`
}

type Detail struct {
	Request      Job           `json:"request"`
	Report       Report        `json:"report"`
	Verification *Verification `json:"verification,omitempty"`
}

type Summary struct {
	ID            string    `json:"id"`
	Title         string    `json:"title"`
	Agent         string    `json:"agent"`
	Device        string    `json:"device"`
	WorkerID      string    `json:"worker_id"`
	WorkerAgent   string    `json:"worker_agent"`
	WorkerDevice  string    `json:"worker_device"`
	OutputPaths   []string  `json:"output_paths"`
	Status        string    `json:"status"`
	Note          string    `json:"note,omitempty"`
	Revision      uint64    `json:"revision"`
	ReplyRevision uint64    `json:"reply_revision"`
	Reply         string    `json:"reply,omitempty"`
	UpdatedAt     time.Time `json:"updated_at"`
}

type List struct {
	Handoffs []Summary `json:"handoffs"`
}
