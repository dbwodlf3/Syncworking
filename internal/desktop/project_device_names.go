package desktop

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/dbwodlf3/Syncworking/internal/manifest"
	"github.com/dbwodlf3/Syncworking/internal/projects"
)

func (engine *syncEngine) localDeviceName() string {
	if engine.deviceName != nil {
		if name := engine.deviceName(); projects.ValidLabel(name) {
			return name
		}
	}
	if name, _ := os.Hostname(); projects.ValidLabel(name) {
		return name
	}
	return "PC"
}

// These labels are shared project metadata. Membership and actions still use
// the Syncthing device ID from the local configuration.
func (session *syncSession) peerDisplayName(id string) string {
	if session.project.ID == "" {
		return ""
	}
	return recordedDeviceName(session.manifestDir, id)
}

func recordedDeviceName(manifestDir, id string) string {
	if !deviceIDPattern.MatchString(id) {
		return ""
	}
	var name string
	ok, err := manifest.Read(filepath.Join(manifestDir, "device-name-"+id+".json"), &name)
	if err != nil || !ok || !projects.ValidLabel(name) {
		return ""
	}
	return name
}

// deviceNameByShortID accepts the first group of a device ID, which is all that
// Syncthing writes into the name of a conflict copy.
func deviceNameByShortID(manifestDir, short string) string {
	const prefix = "device-name-"
	names, _ := fs.Glob(os.DirFS(manifestDir), prefix+short+"-*.json")
	if short == "" || len(names) != 1 {
		return ""
	}
	return recordedDeviceName(manifestDir, strings.TrimSuffix(strings.TrimPrefix(names[0], prefix), ".json"))
}

func (engine *syncEngine) publishDeviceMetadata() error {
	engine.mu.Lock()
	defer engine.mu.Unlock()
	session := engine.active
	if session == nil || session.project.ID == "" || !deviceIDPattern.MatchString(session.deviceID) {
		return nil
	}
	nameFile := filepath.Join(session.manifestDir, "device-name-"+session.deviceID+".json")
	// Without discovery, as in a Linux agent, the tag matches no PC. By its address
	// alone the device could be taken for another one, such as the host of its WSL.
	var nearbyID string
	if session.nearby != nil {
		nearbyID = session.nearby.self.ID
	}
	nearbyErr := session.writeNearbyTag(session.deviceID, nearbyID)
	// An optional shell hint can be retried at refresh without stopping file sync.
	_ = session.publishSSHPort(engine.root)
	_ = session.publishSSHPairing()
	session.updateActivity(engine.activityIndexes)
	return errors.Join(manifest.Write(nameFile, engine.localDeviceName()), nearbyErr)
}
