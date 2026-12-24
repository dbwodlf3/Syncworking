//go:build !windows

package desktop

import (
	"net/http"

	"github.com/dbwodlf3/Syncworking/internal/projects"
)

type (
	lending   struct{}
	borrowing struct{}
)

func (d *Desktop) peerCommands(projects.Catalog) map[string]map[string]PeerCommands { return nil }
func (d *Desktop) registerRunInbox(*http.ServeMux)                                  {}
func (d *Desktop) registerPeerRunAPI(*http.ServeMux)                                {}
func (d *Desktop) supportsPeerRuns() bool                                           { return false }
func (d *Desktop) peerRunsActive() bool                                             { return false }
func (d *Desktop) shortageHint(*taskWorkspace, []string) string                     { return "" }
func (d *Desktop) holdRunDecisions() func()                                         { return func() {} }
func (d *Desktop) withdrawRuns(projects.Entry, string) error                        { return nil }
func forgetRunDecisions(string) error                                               { return nil }
