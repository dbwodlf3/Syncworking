// Package handoff manages folder-scoped compute requests, worker reports and artifact delivery.
package handoff

import (
	"time"

	"github.com/dbwodlf3/Syncworking/internal/hostload"
)

// MCP tool names are also the final segment of the corresponding HTTP route.
const (
	AdvertiseWorkerTool = "advertise_worker"
	ListWorkersTool     = "list_workers"
	RequestHandoffTool  = "request_handoff"
	ListHandoffsTool    = "list_handoffs"
	GetHandoffTool      = "get_handoff"
	ReportHandoffTool   = "report_handoff"
	ReplyHandoffTool    = "reply_handoff"
	CancelHandoffTool   = "cancel_handoff"
)

type Empty struct{}

type Advertise struct {
	Profile      AgentProfile `json:"profile,omitzero"`
	WorkerKey    string       `json:"worker_key" jsonschema:"Private random UUID as 32 lowercase hex characters. Reuse it on this device for this worker."`
	Agent        string       `json:"agent" jsonschema:"Contributor and agent label."`
	Capabilities string       `json:"capabilities" jsonschema:"Resources you choose to offer, e.g. GPU model, VRAM, software and time budget."`
	Available    bool         `json:"available" jsonschema:"Whether you are taking new requests. You learn of them from wait_for_work, so keep calling it, or withdraw the offer before you end your turn."`
	Tags         []string     `json:"tags,omitempty" jsonschema:"Short lowercase capability tags for automatic assignment."`
}

type Worker struct {
	Seat          *SessionSeat       `json:"seat,omitempty"`
	Profile       AgentProfile       `json:"profile,omitzero"`
	ID            string             `json:"id"`
	Agent         string             `json:"agent"`
	Device        string             `json:"device"`
	DeviceID      string             `json:"device_id,omitempty" jsonschema:"Project sync device ID reported by the offering PC."`
	Capabilities  string             `json:"capabilities"`
	Available     bool               `json:"available"`
	UpdatedAt     time.Time          `json:"updated_at"`
	Service       string             `json:"service,omitempty"`
	Tags          []string           `json:"tags,omitempty"`
	Files         *ProgramFiles      `json:"files,omitempty"`
	App           *AppOffer          `json:"app,omitempty"`
	ExecutionSlot string             `json:"execution_slot,omitempty" jsonschema:"idle or busy as last reported by the receiving Syncworking scheduler."`
	Resources     *hostload.Snapshot `json:"resources,omitempty" jsonschema:"Latest host CPU idle percentage, logical CPUs, and available and total memory when measurable."`
}

type WorkerFilter struct {
	ReadyRemoteOnly bool              `json:"ready_remote_only,omitempty" jsonschema:"Show only fresh offers on other PCs with a free execution slot or a manual offer and no known pending jobs on that PC in this folder."`
	NoRemoteAI      bool              `json:"no_remote_ai,omitempty" jsonschema:"Only show services executed by Syncworking itself or an installed program, without another AI session or model call."`
	MinResources    *ResourceMinimums `json:"min_resources,omitempty" jsonschema:"Also require a connected ready PC with measurements meeting these minimums."`
}

type ResourceMinimums = hostload.Minimums

type WorkerStatus struct {
	Worker
	fresh       bool
	Local       bool `json:"local" jsonschema:"This offer belongs to the requesting installation."`
	PendingJobs int  `json:"pending_jobs" jsonschema:"Known jobs in the current folder that this PC runs or will start by itself."`
}

type Workers struct {
	Workers []WorkerStatus `json:"workers"`
}

type Request struct {
	// Managed sessions are created only by the folder coordinator. Raw
	// request_handoff arguments cannot supply a parent or an output location.
	managed      *SessionLink
	resultName   string
	Profile      AgentProfile      `json:"profile,omitzero"`
	RequestKey   string            `json:"request_key" jsonschema:"New private random UUID as 32 lowercase hex characters. Keep it for retries and replies."`
	WorkerID     string            `json:"worker_id,omitempty" jsonschema:"Public worker ID. Omit to select an available matching worker on a different PC."`
	IfReady      bool              `json:"if_ready,omitempty" jsonschema:"Recheck that the remote offer is still ready before creating a new request. Retrying an existing key returns the original job."`
	MinResources *ResourceMinimums `json:"min_resources,omitempty" jsonschema:"Recheck the same CPU and RAM minimums used for discovery. Implies if_ready."`
	Service      string            `json:"service,omitempty" jsonschema:"Use the advertised compute.<profile> for a registered program, verify for artifact checks, or review for text review. Omit for an interactive handoff."`
	RequiredTags []string          `json:"required_tags,omitempty" jsonschema:"Require all of these worker tags when assigning the job."`
	ExpectedPNG  *ImageSize        `json:"expected_png,omitempty" jsonschema:"For verify with one PNG input, require a decodable image of these dimensions."`
	Agent        string            `json:"agent" jsonschema:"Requesting contributor and agent label."`
	Title        string            `json:"title"`
	Instructions string            `json:"instructions" jsonschema:"Describe the work, parameters and success criteria."`
	Requirements string            `json:"requirements" jsonschema:"Hardware, software or resource limits needed."`
	InputPaths   []string          `json:"input_paths" jsonschema:"Existing files relative to the bound working directory. For a registered program, match its advertised list of base names, including an empty list."`
	OutputPaths  []string          `json:"output_paths,omitempty" jsonschema:"Expected result files for an interactive handoff. List an input here as well if the worker is to change it. A compute profile assigns its own result paths in the returned job."`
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
	Session       *SessionLink `json:"session,omitempty"`
	Profile       AgentProfile `json:"profile,omitzero"`
	WorkerProfile AgentProfile `json:"worker_profile,omitzero"`
	ID            string       `json:"id"`
	WorkerID      string       `json:"worker_id"`
	WorkerAgent   string       `json:"worker_agent"`
	WorkerDevice  string       `json:"worker_device"`
	Agent         string       `json:"agent"`
	Device        string       `json:"device"`
	Title         string       `json:"title"`
	Instructions  string       `json:"instructions"`
	Requirements  string       `json:"requirements"`
	Inputs        []File       `json:"inputs"`
	OutputPaths   []string     `json:"output_paths"`
	CreatedAt     time.Time    `json:"created_at"`
	Service       string       `json:"service,omitempty"`
	RequiredTags  []string     `json:"required_tags,omitempty"`
	ExpectedPNG   *ImageSize   `json:"expected_png,omitempty"`
	Reply         string       `json:"reply,omitempty"`
	ReplyRevision uint64       `json:"reply_revision"`
	RepliedAt     *time.Time   `json:"replied_at,omitempty"`
	// An app session is stopped by its own signed record instead. Its signature
	// covers this struct, so the field stays empty there.
	CancelledAt *time.Time  `json:"cancelled_at,omitempty"`
	App         *AppControl `json:"app,omitempty"`
}

type Report struct {
	Status   string `json:"status"`
	Revision uint64 `json:"revision"`
	Note     string `json:"note,omitempty"`
	// Set by Syncworking's own services. The part before the dot is the state:
	// waiting, working, issue, completed, declined, failed, timed-out,
	// interrupted, cancelled or closed.
	Code      string            `json:"code,omitempty" jsonschema:"Precise state of an automatic service, for example failed.exit or waiting.inputs."`
	Params    map[string]string `json:"params,omitempty"`
	UpdatedAt time.Time         `json:"updated_at"`
	Outputs   []File            `json:"outputs,omitempty"`
	Evidence  *Evidence         `json:"evidence,omitempty"`
	// Zero means the receiver saw no reply. Older reports omit this field.
	ObservedReplyRevision *uint64 `json:"observed_reply_revision,omitempty"`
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
	// An automatic worker may spend minutes on the request before reporting
	// an issue. A reply received in the meantime still needs to be processed.
	observedReply *uint64
	code          string
	params        map[string]string
}

// CancelRequest withdraws the caller's own request, whoever should run it.
type CancelRequest struct {
	RequestKey string `json:"request_key" jsonschema:"Original private key of the requester."`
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
	State        string        `json:"state,omitempty" jsonschema:"The same as in list_handoffs. A program that ran and failed has the state failed and the status declined."`
	Verification *Verification `json:"verification,omitempty"`
	Delivery     *Delivery     `json:"delivery,omitempty"`
}

type Summary struct {
	Session            *SessionLink `json:"session,omitempty"`
	owner, workerOwner string
	inputs             []File
	createdAt          time.Time
	unconfirmed, due   bool
	unread             bool

	Profile        AgentProfile      `json:"profile,omitzero"`
	WorkerProfile  AgentProfile      `json:"worker_profile,omitzero"`
	ID             string            `json:"id"`
	Title          string            `json:"title"`
	Agent          string            `json:"agent"`
	Device         string            `json:"device"`
	WorkerID       string            `json:"worker_id"`
	WorkerAgent    string            `json:"worker_agent"`
	WorkerDevice   string            `json:"worker_device"`
	OutputPaths    []string          `json:"output_paths"`
	Status         string            `json:"status"`
	State          string            `json:"state" jsonschema:"requested, waiting for files to arrive, working, issue, completed, declined, failed, timed-out, interrupted, cancelled or closed."`
	Code           string            `json:"code,omitempty"`
	Params         map[string]string `json:"params,omitempty"`
	Note           string            `json:"note,omitempty"`
	Revision       uint64            `json:"revision"`
	ReplyRevision  uint64            `json:"reply_revision"`
	Reply          string            `json:"reply,omitempty"`
	Replied        bool              `json:"replied,omitempty" jsonschema:"The requester answered after the last report."`
	UpdatedAt      time.Time         `json:"updated_at"`
	Service        string            `json:"service,omitempty"`
	InputPaths     []string          `json:"input_paths,omitempty"`
	InputsChanged  bool              `json:"inputs_changed,omitempty" jsonschema:"The worker waits for a version of the inputs that this PC no longer has. Cancel and send a new request."`
	Delivery       *Delivery         `json:"delivery,omitempty"`
	LocalRequester bool              `json:"local_requester,omitempty"`
	LocalWorker    bool              `json:"local_worker,omitempty"`
	AppStopping    bool              `json:"app_stopping,omitempty"`
	AppStep        *AppStepSummary   `json:"app_step,omitempty"`
	StopFolder     string            `json:"stop_folder,omitempty"`
	FolderID       string            `json:"folder_id,omitempty"`
	CanCancel      bool              `json:"can_cancel,omitempty"`
}

type List struct {
	Handoffs []Summary `json:"handoffs"`
}
