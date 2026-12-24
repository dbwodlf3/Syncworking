package agentapi

import (
	"time"

	"github.com/dbwodlf3/Syncworking/internal/hostload"
)

// StartPeerRun asks another PC of the project to run a command.
type StartPeerRun struct {
	Command        string             `json:"command" jsonschema:"Command line for shell. The folder has another path on that PC, so use relative paths."`
	Device         string             `json:"device,omitempty" jsonschema:"Name or device_id of a PC from check_resources. Omit to use the one with the most to spare among those that allow commands from this PC."`
	Shell          string             `json:"shell,omitempty" jsonschema:"powershell (Windows PowerShell 5.1, the default, without && and ||), cmd (a single line) or bash (Git for Windows). powershell does not wait for programs with windows, such as Unity.exe or an installer, so start those with cmd. powershell and cmd read batch files as UTF-8. One in an older encoding needs cmd and, for example, chcp 949 >nul& build.bat."`
	Directory      string             `json:"dir,omitempty" jsonschema:"Where to run it, relative to this connection's working directory, which is the default. A Codex connection starts in the root of the shared folder, so pass your subdirectory."`
	TimeoutSeconds int                `json:"timeout_seconds,omitempty" jsonschema:"End the command after this time. Default 1800, at most 21600."`
	IfReady        bool               `json:"if_ready,omitempty" jsonschema:"Do not start if that PC is short of CPU or memory itself."`
	MinResources   *hostload.Minimums `json:"min_resources,omitempty" jsonschema:"Do not start if that PC has less than this free."`
	SkipSync       bool               `json:"skip_sync,omitempty" jsonschema:"Do not wait until your saved files are there and until the files that it has written are here."`
	WaitSeconds    *int               `json:"wait_seconds,omitempty" jsonschema:"Return after at most this time, 0 to 50. Default 45. The command goes on."`
}

type GetPeerRun struct {
	RunID       string `json:"run_id" jsonschema:"From run_on_peer or check_resources."`
	Offset      *int64 `json:"offset,omitempty" jsonschema:"Read the output from this byte, such as the last next_offset. Omit for its end."`
	WaitSeconds *int   `json:"wait_seconds,omitempty" jsonschema:"Wait at most this long for the command to end. Default 45. Zero returns at once."`
}

type StopPeerRun struct {
	RunID string `json:"run_id" jsonschema:"From run_on_peer or check_resources."`
}

// States of a run that goes on.
const (
	RunNeedsApproval  = "waiting_for_approval"
	RunSendingFiles   = "sending_files"
	RunRunning        = "running"
	RunReceivingFiles = "receiving_files"
)

// Ends of a run.
const (
	RunExited   = "exited"
	RunTimedOut = "timed_out"
	RunStopped  = "stopped"
	RunRefused  = "refused"
	RunLost     = "lost"
)

// PeerRun is a command on another PC.
type PeerRun struct {
	RunID     string `json:"run_id"`
	Device    string `json:"device"`
	DeviceID  string `json:"device_id"`
	Directory string `json:"dir" jsonschema:"In the shared folder."`
	Status    string `json:"status" jsonschema:"waiting_for_approval, sending_files, running or receiving_files while it goes on. Then exited, timed_out, stopped, refused or lost."`
	Message   string `json:"message,omitempty"`
	ExitCode  *int   `json:"exit_code,omitempty" jsonschema:"Only there once the command has ended by itself."`

	Output      string `json:"output" jsonschema:"Its stdout and stderr in the order they came. When output_start is not 0, earlier text is left out."`
	OutputStart int64  `json:"output_start"`
	NextOffset  int64  `json:"next_offset"`
	OutputSize  int64  `json:"output_size"`

	Seconds        float64 `json:"seconds"`
	CPUSeconds     float64 `json:"cpu_seconds,omitempty"`
	PeakMemoryMiB  uint64  `json:"peak_memory_mib,omitempty"`
	MemoryLimitMiB uint64  `json:"memory_limit_mib,omitempty"`
}

func (r PeerRun) Active() bool {
	switch r.Status {
	case RunNeedsApproval, RunSendingFiles, RunRunning, RunReceivingFiles:
		return true
	}
	return false
}

// PeerRunSummary helps an agent to find a run whose ID it has lost.
type PeerRunSummary struct {
	RunID     string    `json:"run_id"`
	Device    string    `json:"device"`
	Directory string    `json:"dir"`
	Command   string    `json:"command"`
	Status    string    `json:"status"`
	ExitCode  *int      `json:"exit_code,omitempty"`
	StartedAt time.Time `json:"started_at"`
}

// What a command from this PC meets on another.
const (
	CommandsAllowed      = "allowed"
	CommandsNeedApproval = "needs_approval"
	CommandsUnavailable  = "unavailable"
)

// PCResources is what a PC has to spare.
type PCResources struct {
	Device    string             `json:"device,omitempty"`
	DeviceID  string             `json:"device_id,omitempty"`
	Commands  string             `json:"commands,omitempty" jsonschema:"allowed, needs_approval (its user is asked at the first command) or unavailable."`
	Problem   string             `json:"problem,omitempty"`
	Load      *hostload.Snapshot `json:"load,omitempty"`
	ShortOf   []string           `json:"short_of,omitempty" jsonschema:"cpu, memory or both."`
	MemoryMiB uint64             `json:"command_memory_mib,omitempty" jsonschema:"What a command could use there now."`
	Running   int                `json:"running_commands,omitempty" jsonschema:"Those that it runs for other PCs now."`
}

type Resources struct {
	Advice   string           `json:"advice"`
	ThisPC   PCResources      `json:"this_pc"`
	OtherPCs []PCResources    `json:"other_pcs" jsonschema:"The best one for a command comes first."`
	Runs     []PeerRunSummary `json:"runs,omitempty" jsonschema:"Commands that this folder has started on other PCs, the latest first."`
}
