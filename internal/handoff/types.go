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
	WorkerKey    string   `json:"worker_key" jsonschema:"Private random UUID as 32 lowercase hex characters. Reuse it on this device for this worker."`
	Agent        string   `json:"agent" jsonschema:"Contributor and agent label."`
	Capabilities string   `json:"capabilities" jsonschema:"Resources you choose to offer, e.g. GPU model, VRAM, software and time budget."`
	Available    bool     `json:"available" jsonschema:"Whether you are taking new requests."`
	Tags         []string `json:"tags,omitempty" jsonschema:"Short lowercase capability tags for automatic assignment."`
}

type Worker struct {
	ID           string    `json:"id"`
	Agent        string    `json:"agent"`
	Device       string    `json:"device"`
	Capabilities string    `json:"capabilities"`
	Available    bool      `json:"available"`
	UpdatedAt    time.Time `json:"updated_at"`
	Service      string    `json:"service,omitempty"`
	Tags         []string  `json:"tags,omitempty"`
}

type Workers struct {
	Workers []Worker `json:"workers"`
}

type Request struct {
	RequestKey   string     `json:"request_key" jsonschema:"New private random UUID as 32 lowercase hex characters. Keep it for retries and replies."`
	WorkerID     string     `json:"worker_id,omitempty" jsonschema:"Public worker ID. Omit to select an available matching worker on a different PC."`
	Service      string     `json:"service,omitempty" jsonschema:"verify for independent artifact checks or review for a text review. Omit for a regular compute handoff."`
	RequiredTags []string   `json:"required_tags,omitempty" jsonschema:"Require all of these worker tags when assigning the job."`
	ExpectedPNG  *ImageSize `json:"expected_png,omitempty" jsonschema:"For verify with one PNG input, require a decodable image of these dimensions."`
	Agent        string     `json:"agent" jsonschema:"Requesting contributor and agent label."`
	Title        string     `json:"title"`
	Instructions string     `json:"instructions" jsonschema:"Describe the work, parameters and success criteria."`
	Requirements string     `json:"requirements" jsonschema:"Hardware, software or resource limits needed."`
	InputPaths   []string   `json:"input_paths" jsonschema:"Existing files relative to the bound working directory. An empty list is allowed."`
	OutputPaths  []string   `json:"output_paths,omitempty" jsonschema:"Expected result files for a regular handoff. Built-in verification and text review return their results in the report."`
}

type ImageSize struct {
	Width  int `json:"width"`
	Height int `json:"height"`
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
	Service       string     `json:"service,omitempty"`
	RequiredTags  []string   `json:"required_tags,omitempty"`
	ExpectedPNG   *ImageSize `json:"expected_png,omitempty"`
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
	Evidence  *Evidence `json:"evidence,omitempty"`
}

// Evidence identifies the exact inputs examined on the receiving computer.
type Evidence struct {
	Inputs []File     `json:"inputs"`
	PNG    *ImageSize `json:"png,omitempty"`
}

type Delivery struct {
	Outputs    []File    `json:"outputs"`
	Revision   uint64    `json:"revision"`
	VerifiedAt time.Time `json:"verified_at"`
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
	WorkerID  string `json:"worker_id,omitempty" jsonschema:"Return only requests targeted at this public worker ID."`
	LocalOnly bool   `json:"local_only,omitempty" jsonschema:"Requests sent or received by this PC, with its role marked."`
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
	Delivery     *Delivery     `json:"delivery,omitempty"`
}

type Summary struct {
	ID             string    `json:"id"`
	Title          string    `json:"title"`
	Agent          string    `json:"agent"`
	Device         string    `json:"device"`
	WorkerID       string    `json:"worker_id"`
	WorkerAgent    string    `json:"worker_agent"`
	WorkerDevice   string    `json:"worker_device"`
	OutputPaths    []string  `json:"output_paths"`
	Status         string    `json:"status"`
	Note           string    `json:"note,omitempty"`
	Revision       uint64    `json:"revision"`
	ReplyRevision  uint64    `json:"reply_revision"`
	Reply          string    `json:"reply,omitempty"`
	UpdatedAt      time.Time `json:"updated_at"`
	Service        string    `json:"service,omitempty"`
	InputPaths     []string  `json:"input_paths,omitempty"`
	Delivery       *Delivery `json:"delivery,omitempty"`
	LocalRequester bool      `json:"local_requester,omitempty"`
	LocalWorker    bool      `json:"local_worker,omitempty"`
}

type List struct {
	Handoffs []Summary `json:"handoffs"`
}
