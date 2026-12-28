package agentapi

import (
	"time"

	"github.com/dbwodlf3/Syncworking/internal/conflicts"
)

type CheckSync struct {
	Paths []string `json:"paths,omitempty" jsonschema:"Up to 20 files relative to the bound working directory."`
}

// FolderSync is what this PC knows about the sync of a shared folder.
type FolderSync struct {
	State     string     `json:"state" jsonschema:"idle, scanning, syncing, error, missing, unrecognized if its directory may not be the shared one, or stopped while sync is off."`
	Problem   string     `json:"problem,omitempty"`
	Remaining int        `json:"remaining" jsonschema:"Items that this PC has yet to receive."`
	OtherPCs  []PeerSync `json:"other_pcs"`
	Files     []FileSync `json:"files,omitempty"`

	ScanStats *conflicts.ScanStats `json:"scan_stats,omitempty" jsonschema:"Cached local conflict scans at the registered root, returned without paths even while sync is stopped. Excludes engine scans and transfers."`
}

type PeerSync struct {
	Device    string `json:"device"`
	Connected bool   `json:"connected"`
	Remaining *int   `json:"remaining,omitempty" jsonschema:"Items that it has yet to receive, as of its last contact with this PC."`
}

type FileSync struct {
	Path    string    `json:"path"`
	State   string    `json:"state" jsonschema:"shared, unread, arriving, deleted, not_shared, directory or unknown."`
	Reason  string    `json:"reason,omitempty"`
	SavedBy string    `json:"saved_by,omitempty" jsonschema:"The PC that saved the latest version."`
	SavedAt time.Time `json:"saved_at,omitzero"`
	On      []string  `json:"on,omitzero" jsonschema:"Other connected PCs that have the latest version."`
}
