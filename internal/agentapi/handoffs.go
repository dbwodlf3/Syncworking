package agentapi

import "github.com/dbwodlf3/Syncworking/internal/handoff"

// HandoffFilter selects requests of a folder and a page of them.
type HandoffFilter struct {
	handoff.Filter
	ListPage
}

type HandoffList struct {
	handoff.List
	ListRange
}
