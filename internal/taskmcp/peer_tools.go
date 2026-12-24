package taskmcp

import (
	"github.com/dbwodlf3/Syncworking/internal/agentapi"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

const sendSecretDescription = "Send one existing environment variable by name to a Windows PC on the same project LAN. Requires a separate human confirmation in Syncworking on both PCs. Never request the value or approve either dialog yourself. Saves an encrypted local copy without changing the recipient's environment."

const requestSSHDescription = "Ask the named direct LAN PC for SSH pairing, for the first time or after its login was revoked or rejected. With status=requested its user has to approve in Syncworking. Call check_peer_ssh after that. Another status is the login state of an approval that still holds."

// Only an installed connector pinned to its original folder offers peer tools.
// They use the management credential, and its reports keep the task credential.
func (c *connection) hasPeerTools(folder *folderBinding) bool {
	return c.expectedFolder != "" && folder != nil && (folder.PeerDesktop || folder.PeerSSH || folder.PeerSecret || folder.PeerRun)
}

func (c *connection) addPeerTools(server *mcp.Server, folder *folderBinding) {
	if !c.hasPeerTools(folder) {
		return
	}
	peer := &connection{
		api:       &localAPI{state: c.api.state, port: c.api.port, tokenFile: agentapi.ManagementTokenFile},
		workspace: c.workspace, expectedFolder: c.expectedFolder, clientName: c.clientName, folder: folder,
	}
	if folder.PeerRun {
		peer.addPeerRunTools(server)
	}
	addFolderTool[agentapi.PeerSSH, agentapi.PeerSSHStatus](server, peer, "ssh", "check_peer_ssh",
		"Check the named PC's SSH service and login. Only login=authenticated includes verified native ssh_argv and this folder's path. No remote screen or worker is required.", &readsPeer)
	if folder.PeerSecret {
		addFolderTool[agentapi.PeerSecret, agentapi.SecretReceipt](server, peer, "secrets", "send_peer_secret", sendSecretDescription, &acts)
	}
	if folder.PeerSSH {
		addFolderTool[agentapi.PeerSSH, map[string]string](server, peer, "ssh", "request_peer_ssh",
			requestSSHDescription, &acts)
		addFolderTool[agentapi.PeerSSH, agentapi.GitStatusResult](server, peer, "ssh", "get_peer_git_status",
			"Run git status over paired native SSH in this folder on the named PC and return its exit code and output. No worker, remote AI or screen is needed.", &readsPeer)
	}
	addFolderTool[struct{}, agentapi.DesktopPeers](server, peer, "desktop", "list_peer_desktops",
		"Find the named PC for desktop work. Lists approved devices on a live direct LAN connection in this project, including PCs with no worker offer or AI session.", &reads)
	if folder.PeerDesktop {
		addFolderTool[agentapi.FolderPeerDesktop, agentapi.PeerDesktopWindow](server, peer, "desktop", "open_peer_desktop",
			"Open or reuse the paired Moonlight desktop for the PC selected in list_peer_desktops. Omit if_ready for a specifically requested PC. Use if_ready=true for a spare PC chosen from list_workers. Operate its apps with your local computer-use tool using the returned pid.", &acts)
	}
}
