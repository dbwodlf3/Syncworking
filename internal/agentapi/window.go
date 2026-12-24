package agentapi

import "errors"

// ErrEarlierVersion means that the running app does not know ShowWindow. Versions
// up to v1.0.13 cannot be asked for their window.
var ErrEarlierVersion = errors.New("an earlier version of Syncworking is still running")

// ShowWindow carries a second desktop launch to the app that is already running.
type ShowWindow struct {
	Setup []string `json:"setup,omitempty"`
	// Windows launched it when its user signed in. The window stays as it is, and
	// the projects that ran before go on.
	Login bool `json:"login,omitempty"`
}
