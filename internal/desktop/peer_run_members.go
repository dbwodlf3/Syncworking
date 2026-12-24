package desktop

import "time"

// PeerCommands is what a project device may run on this PC and runs now.
type PeerCommands struct {
	Name       string        `json:"name"`                 // What the device was called at that time.
	Permission string        `json:"permission,omitempty"` // "allowed", "denied" or nothing.
	Running    []PeerCommand `json:"running,omitempty"`
}

type PeerCommand struct {
	ID      int       `json:"id"`
	Command string    `json:"command"`
	Started time.Time `json:"started"`
}
