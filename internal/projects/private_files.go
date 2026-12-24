package projects

import (
	"path"
	"slices"
	"strings"
)

// IsPrivateName identifies a single path component reserved for local
// credentials, tool state, or sync metadata, regardless of the peer's OS.
func IsPrivateName(name string) bool {
	name = strings.ToLower(name)
	// The sync rules reserve each private name and its editor backups.
	base, _, _ := strings.Cut(name, "~")
	if slices.Contains(privateNames, base) {
		return true
	}
	for _, pattern := range privateFilePatterns {
		if matches, _ := path.Match(pattern, name); matches {
			return true
		}
		if backup, _ := path.Match(pattern+"~*", name); backup {
			return true
		}
	}
	return false
}

// The protected rules in stignore.template name the same files.
var privateNames = []string{
	".git", ".stfolder", ".stversions", ".stignore", ".agents", ".codex", ".claude", ".claude.json", ".mcp.json",
	".aws", ".ssh", ".gnupg", ".docker", ".kube", ".npmrc", ".pypirc",
	"secrets", ".env", ".envrc", ".netrc", "_netrc", ".git-credentials",
	"credentials.json", "export_credentials.cfg", "agent-api-token", "agent-api-management-token",
	"control-key", "nearby-key", "receiver-secret", "task-hooks", "task-writer.json", "agent-connections", "agent-api-port",
	"id_rsa", "id_dsa", "id_ecdsa", "id_ed25519", ".htpasswd",
}

var privateFilePatterns = []string{
	".env.*", "*.env", "*.key", "*.pem", "*.ppk", "*.p12", "*.pfx", "*.jks", "*.keystore", "*.kdbx",
	"*.htpasswd", "*.local", "*.local.*", "client_secret*.json", "*service-account*.json", ".claude.json.*",
}
