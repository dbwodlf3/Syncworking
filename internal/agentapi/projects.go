// Package agentapi defines project request bodies shared by HTTP and MCP.
package agentapi

import (
	"time"

	"github.com/dbwodlf3/Syncworking/internal/hostload"
)

type CreateSpace struct {
	Name string `json:"name" jsonschema:"Unique name for a project space on this computer."`
}

type CreateProject struct {
	Name        string   `json:"name" jsonschema:"Project name, unique in the chosen space."`
	SpaceID     string   `json:"space_id,omitempty" jsonschema:"Local space ID from list_projects. Defaults to default."`
	FolderPaths []string `json:"folder_paths,omitempty" jsonschema:"Absolute paths of existing local directories to share."`
	FolderNames []string `json:"folder_names,omitempty" jsonschema:"Names of new folders to create under this project's managed storage. Supply 1 to 12 folders in total."`
}

type InviteCode struct {
	Host string `json:"host" jsonschema:"Reachable IPv4 address of this Manager, from the project's sync.lan addresses."`
}

type Join struct {
	Code    string `json:"code" jsonschema:"Connection code supplied by the Manager."`
	SpaceID string `json:"space_id,omitempty" jsonschema:"Local space for the joined project. Defaults to default."`
}

type InviteDevice struct {
	PeerID string `json:"peer_id" jsonschema:"Nearby discovery ID of the target PC from list_nearby_devices."`
}

type PeerSSH struct {
	DeviceID string `json:"device_id" jsonschema:"ID of the intended direct LAN device from get_project or list_peer_desktops."`
}

type PeerSecret struct {
	DeviceID string `json:"device_id" jsonschema:"Direct LAN device ID from get_project or list_peer_desktops."`
	Name     string `json:"name" jsonschema:"Environment variable name only. Never supply the secret value."`
	FolderID string `json:"folder_id,omitempty" jsonschema:"Required for project tools. Omit for the bound folder connector."`
}

type SecretReceipt struct {
	Status string `json:"status"`
}

type PeerSSHStatus struct {
	Address           string            `json:"address"`
	Port              uint16            `json:"port"`
	PortSource        string            `json:"port_source"`
	Status            string            `json:"status"`
	Login             string            `json:"login"`
	PairingAdvertised bool              `json:"pairing_advertised"`
	SSHArgv           []string          `json:"ssh_argv,omitempty"`
	Folders           map[string]string `json:"folders,omitempty"`
}

type PeerGitStatus struct {
	DeviceID string `json:"device_id" jsonschema:"Direct LAN device ID."`
	FolderID string `json:"folder_id,omitempty" jsonschema:"Project folder ID. The folder connector uses its bound folder."`
}

type GitStatusResult struct {
	ExitCode  int    `json:"exit_code"`
	Output    string `json:"output"`
	Truncated bool   `json:"truncated,omitempty"`
}

type PeerDesktop struct {
	DeviceID      string             `json:"device_id" jsonschema:"Exact sync.peers[].id of the intended device with directLan=true in get_project."`
	ReadyFolderID string             `json:"ready_folder_id,omitempty" jsonschema:"For a proposed spare PC, recheck its current offer in this project folder before opening a new viewer."`
	MinResources  *hostload.Minimums `json:"min_resources,omitempty" jsonschema:"CPU and RAM minimums from discovery. Supply ready_folder_id for this check."`
}

type FolderPeerDesktop struct {
	DeviceID     string             `json:"device_id" jsonschema:"The intended PC's device_id from list_peer_desktops or list_workers."`
	IfReady      bool               `json:"if_ready,omitempty" jsonschema:"Recheck idle worker capacity when selecting a spare PC. Omit to use a specifically requested desktop."`
	MinResources *hostload.Minimums `json:"min_resources,omitempty" jsonschema:"CPU and RAM minimums used when choosing the PC."`
}

type DesktopPeer struct {
	DeviceID string `json:"device_id"`
	Name     string `json:"name"`
}

type DesktopPeers struct {
	Peers []DesktopPeer `json:"peers"`
}

type PeerDesktopWindow struct {
	Viewer  string `json:"viewer"`
	PID     int    `json:"pid"`
	Reused  bool   `json:"reused"`
	Pairing bool   `json:"pairing,omitempty"`
}

type InvitationResponse struct {
	InvitationID string `json:"invitation_id" jsonschema:"ID from the local nearby invitation inbox."`
	Decision     string `json:"decision" jsonschema:"accept or decline."`
}

type Admission struct {
	DeviceID     string `json:"device_id" jsonschema:"Exact Syncthing device ID of the pending request in get_project."`
	Decision     string `json:"decision" jsonschema:"approve or decline."`
	ApprovalCode string `json:"approval_code,omitempty" jsonschema:"Two digits from the invited PC when the pending request requires a code."`
}

type Versions struct {
	Before string `json:"before" jsonschema:"Version ID in the before field of file history. It is not the file's SHA-256."`
	After  string `json:"after" jsonschema:"Version ID in the after field of file history. It is not the file's SHA-256."`
}

type ConflictPair struct {
	Original string `json:"original" jsonschema:"Original path exactly as listed by this connection."`
	Copy     string `json:"copy" jsonschema:"Copy path listed alongside this original."`

	OriginalMissing bool `json:"original_missing,omitempty" jsonschema:"There is no file at the original path, for example because its deletion won over an edit. The copy can hold the only version, so ask the user before you delete it."`
}

type FileComparison struct {
	Mode  string       `json:"mode"`
	Hunks [][]DiffLine `json:"hunks"`

	// These tell the two versions of a conflict apart.
	OriginalSavedAt time.Time `json:"original_saved_at,omitzero"`
	CopySavedAt     time.Time `json:"copy_saved_at,omitzero"`
	ReplacedBy      string    `json:"replaced_by,omitempty" jsonschema:"The PC whose version took the original path when the copy was made. The device ID in the name of the copy is its own."`
}

type DiffLine struct {
	OriginalLine int    `json:"original_line"`
	CopyLine     int    `json:"copy_line"`
	Kind         string `json:"kind"`
	Text         string `json:"text"`
}
