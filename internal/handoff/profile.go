package handoff

import (
	"regexp"
	"strings"

	"github.com/dbwodlf3/Syncworking/internal/projects"
)

// AgentProfile is an optional public display identity, never a credential or
// an address for routing. A worker ID still names exactly one offer.
type AgentProfile struct {
	Tool         string `json:"tool" jsonschema:"Public tool name such as Codex, Claude or Antigravity."`
	AccountAlias string `json:"account_alias" jsonschema:"Public nickname for this account. Never send an email, login or secret. Use 1 to 32 letters, digits, spaces, dots, hyphens or underscores."`
}

var publicLabel = regexp.MustCompile(`^[\pL\pN][\pL\pN ._-]{0,31}$`)

func (p AgentProfile) Valid() bool {
	valid := func(label string) bool {
		return publicLabel.MatchString(label) && strings.TrimSpace(label) == label && !projects.ValidID(strings.ToLower(label))
	}
	return p == (AgentProfile{}) || (valid(p.Tool) && valid(p.AccountAlias))
}
