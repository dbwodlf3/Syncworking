package agentapi

import (
	"time"

	"github.com/dbwodlf3/Syncworking/internal/handoff"
	"github.com/dbwodlf3/Syncworking/internal/hostload"
)

// The desktop and the folder MCP use the same public summary. In particular
// there are no writer IDs, private keys, local paths or full job instructions.
type Cluster struct {
	Policies         []SessionPolicy `json:"session_policies,omitempty" jsonschema:"Local delegation settings for the selected folders. Off until enabled here."`
	Sessions         []ClusterWork   `json:"sessions,omitempty" jsonschema:"Session links including recent outcomes. Follow session.root_id and parent_id to reconstruct delegation."`
	CheckedAt        time.Time       `json:"checked_at"`
	ConnectionsKnown bool            `json:"connections_known" jsonschema:"False if live connectivity could not be checked. Never infer readiness from a saved report."`
	Counts           ClusterCounts   `json:"counts" jsonschema:"All matching work and offers, including work outside this page."`
	Workers          []ClusterWorker `json:"workers"`
	Work             []ClusterWork   `json:"work"`
	ListRange
}

type SessionPolicy struct {
	FolderID string `json:"folder_id"`
	Auto     bool   `json:"auto"`
	Limit    int    `json:"max_sessions"`
	Helpers  bool   `json:"helpers"`
}

type ClusterCounts struct {
	ReadyAccounts int `json:"ready_accounts,omitempty"`
	Tasks         int `json:"tasks"`
	Handoffs      int `json:"handoffs"`
	NeedsAction   int `json:"needs_action"`
	ReadyAgents   int `json:"ready_agents"`
	ReadyServices int `json:"ready_services"`
}

type ClusterWorker struct {
	Seat         *handoff.SessionSeat `json:"seat,omitempty"`
	ID           string               `json:"id" jsonschema:"Public worker_id for this folder. Use the ID rather than a display name."`
	FolderID     string               `json:"folder_id"`
	Device       string               `json:"device"`
	DeviceID     string               `json:"device_id,omitempty"`
	Agent        string               `json:"agent"`
	Profile      handoff.AgentProfile `json:"profile,omitzero"`
	Service      string               `json:"service,omitempty" jsonschema:"Omitted for an interactive agent. Review uses another model."`
	Capabilities string               `json:"capabilities"`
	Tags         []string             `json:"tags,omitempty"`
	Local        bool                 `json:"local"`
	Readiness    string               `json:"readiness" jsonschema:"ready, local, busy, disconnected, unknown, unavailable or stale. Only ready is a candidate for a new remote request."`
	PendingJobs  int                  `json:"pending_jobs"`
	Resources    *hostload.Snapshot   `json:"resources,omitempty"`
	ShortOf      []string             `json:"short_of,omitempty" jsonschema:"cpu, memory or both. A ready agent can accept messages even if the PC has little room for a heavy job."`
	UpdatedAt    time.Time            `json:"updated_at"`
}

type ClusterWork struct {
	CanKeepSolo   bool                 `json:"can_keep_solo,omitempty"`
	Session       *handoff.SessionLink `json:"session,omitempty"`
	Decision      string               `json:"decision,omitempty"`
	Output        string               `json:"output,omitempty"`
	Delivered     bool                 `json:"delivered,omitempty"`
	ID            string               `json:"id"`
	FolderID      string               `json:"folder_id,omitempty"`
	Kind          string               `json:"kind" jsonschema:"task or handoff"`
	Title         string               `json:"title"`
	Agent         string               `json:"agent"`
	Profile       handoff.AgentProfile `json:"profile,omitzero"`
	Device        string               `json:"device"`
	Local         bool                 `json:"local" jsonschema:"This PC started the task or requested the handoff."`
	WorkerID      string               `json:"worker_id,omitempty"`
	WorkerAgent   string               `json:"worker_agent,omitempty"`
	WorkerProfile handoff.AgentProfile `json:"worker_profile,omitzero"`
	WorkerDevice  string               `json:"worker_device,omitempty"`
	LocalWorker   bool                 `json:"local_worker,omitempty"`
	Service       string               `json:"service,omitempty"`
	State         string               `json:"state"`
	Code          string               `json:"code,omitempty"`
	Params        map[string]string    `json:"params,omitempty"`
	Action        string               `json:"action,omitempty" jsonschema:"Next step on this PC, if any. Check ownership before acting."`
	Replied       bool                 `json:"replied,omitempty"`
	Provisional   bool                 `json:"provisional,omitempty"`
	Note          string               `json:"note,omitempty"`
	NextStep      string               `json:"next_step,omitempty"`
	Revision      uint64               `json:"revision"`
	ReplyRevision uint64               `json:"reply_revision,omitempty"`
	UpdatedAt     time.Time            `json:"updated_at"`
}
