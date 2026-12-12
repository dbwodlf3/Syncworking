package taskmcp

import (
	"github.com/dbwodlf3/Syncworking/internal/agentapi"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// Only an installed connector pinned to its original folder can register peer tools.
// Its reporting calls keep using the task credential on the original connection.
func (c *connection) peerConnection(stateDirectory string) *connection {
	if c.expectedFolder == "" || (!c.folderPeerDesktop && !c.folderPeerSSH && !c.folderPeerSecret) {
		return nil
	}
	token, err := agentapi.ReadToken(stateDirectory, agentapi.ManagementTokenFile)
	if err != nil {
		return nil
	}
	peer := *c
	peer.token = token
	return &peer
}

const sendSecretDescription = "Send one existing environment variable by name to a Windows PC on the same project LAN. Requires a separate human confirmation in SyncWorking on both PCs. Never request the value or approve either dialog yourself. Saves an encrypted local copy without changing the recipient's environment."

func (peer *connection) addPeerTools(server *mcp.Server) {
	addFolderTool[agentapi.PeerSSH, agentapi.PeerSSHStatus](server, peer, "ssh", "check_peer_ssh",
		"Check the named PC's SSH service and login. Only login=authenticated includes verified native ssh_argv and this folder's path. No remote screen or worker is required.", true)
	if peer.folderPeerSecret {
		addFolderTool[agentapi.PeerSecret, agentapi.SecretReceipt](server, peer, "secrets", "send_peer_secret", sendSecretDescription, false)
	}
	if peer.folderPeerSSH {
		addFolderTool[agentapi.PeerSSH, map[string]string](server, peer, "ssh", "request_peer_ssh",
			"Request first-time SSH pairing for the named direct LAN PC. The receiving user reviews the public key inside Syncworking. Retry check_peer_ssh after approval.", false)
		addFolderTool[agentapi.PeerSSH, agentapi.GitStatusResult](server, peer, "ssh", "get_peer_git_status",
			"Run git status over paired native SSH in this folder on the named PC and return its exit code and output. No worker, remote AI or screen is needed.", true)
	}
	addFolderTool[struct{}, agentapi.DesktopPeers](server, peer, "desktop", "list_peer_desktops",
		"Find the named PC for desktop work. Lists approved devices on a live direct LAN connection in this project, including PCs with no worker offer or AI session.", true)
	if peer.folderPeerDesktop {
		addFolderTool[agentapi.FolderPeerDesktop, agentapi.PeerDesktopWindow](server, peer, "desktop", "open_peer_desktop",
			"Open or reuse the paired Moonlight desktop for the PC selected in list_peer_desktops. Omit if_ready for a specifically requested PC. Use if_ready=true for a spare PC chosen from list_workers. Operate its apps with your local computer-use tool using the returned pid.", false)
	}
}
