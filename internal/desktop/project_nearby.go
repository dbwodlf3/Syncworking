package desktop

import (
	"crypto/sha256"
	"encoding/hex"
	"path/filepath"
	"time"

	"github.com/dbwodlf3/Syncworking/internal/lan"
	"github.com/dbwodlf3/Syncworking/internal/manifest"
)

// A participant can identify its discovery key to this project without
// publishing a reusable, cross-project device identifier in shared metadata.
func projectNearbyTag(projectID, nearbyID string) string {
	hash := sha256.Sum256([]byte(projectID + "\x00" + nearbyID))
	return hex.EncodeToString(hash[:])
}

func (session *syncSession) writeNearbyTag(deviceID, nearbyID string) error {
	return manifest.Write(filepath.Join(session.manifestDir, "device-nearby-"+deviceID+".json"), projectNearbyTag(session.projectID, nearbyID))
}

func (session *syncSession) identifyPeers(peers []Peer, local []lan.Address) {
	connections := make(map[string]int)
	for _, peer := range peers {
		connections[peer.connectedIP]++
	}
	for i := range peers {
		peer := &peers[i]
		peer.DirectLAN = connections[peer.connectedIP] == 1 && lan.IsPeerIPv4(peer.connectedIP, local)
		if deviceIDPattern.MatchString(peer.ID) && deviceIDPattern.MatchString(session.deviceID) {
			p := sshPair{session.projectID, session.deviceID, peer.ID, session.manifestDir}
			var a sshHostApproval
			ok, err := manifest.Read(p.approvalPath(), &a)
			peer.SSHApproved = ok && err == nil && !a.Revoked && a.Self == session.deviceID
		}
		if peer.DirectLAN {
			peer.SSHPort = session.configuredSSHPort(peer.ID)
			if deviceIDPattern.MatchString(session.deviceID) && deviceIDPattern.MatchString(peer.ID) {
				p := sshPair{session.projectID, session.deviceID, peer.ID, session.manifestDir}
				if request, _ := p.pendingRequest(); request != nil {
					peer.SSHRequest, peer.signIn = true, request.id()
				}
			}
		}
	}
	discovery := session.nearby
	if discovery == nil || len(peers) == 0 {
		return
	}
	byTag := make(map[string]string)
	byAddress := make(map[string]string)
	now := time.Now()
	discovery.mu.Lock()
	for id, peer := range discovery.online {
		if !now.Before(peer.expires) {
			continue
		}
		byTag[projectNearbyTag(session.projectID, id)] = id
		if _, seen := byAddress[peer.address]; seen {
			byAddress[peer.address] = ""
		} else {
			byAddress[peer.address] = id
		}
	}
	discovery.mu.Unlock()
	if len(byTag) == 0 {
		return
	}
	for i := range peers {
		peer := &peers[i]
		if !deviceIDPattern.MatchString(peer.ID) {
			continue
		}
		var tag string
		exists, err := manifest.Read(filepath.Join(session.manifestDir, "device-nearby-"+peer.ID+".json"), &tag)
		if err != nil {
			continue
		}
		if exists {
			peer.NearbyID = byTag[tag]
			continue
		}
		// Keep legacy associations in this profile. Once seen together on a
		// unique live connection, the two IDs still match after an IP change.
		cache := filepath.Join(filepath.Dir(session.manifestDir), "nearby-peer-"+peer.ID+".json")
		cached, _ := manifest.Read(cache, &tag)
		if cached {
			peer.NearbyID = byTag[tag]
			if peer.NearbyID != "" {
				continue
			}
		}
		if peer.connectedIP != "" && connections[peer.connectedIP] == 1 {
			if id := byAddress[peer.connectedIP]; id != "" {
				peer.NearbyID = id
				// The live match is usable even when the optional cache is read-only.
				_ = manifest.Write(cache, projectNearbyTag(session.projectID, id))
			}
		}
	}
}
