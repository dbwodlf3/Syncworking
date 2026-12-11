package desktop

import (
	"errors"
	"os"
	"path/filepath"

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
	if session.project.ID == "" || !deviceIDPattern.MatchString(id) {
		return ""
	}
	var name string
	ok, err := manifest.Read(filepath.Join(session.manifestDir, "device-name-"+id+".json"), &name)
	if err != nil || !ok || !projects.ValidLabel(name) {
		return ""
	}
	return name
}

func (engine *syncEngine) publishDeviceMetadata() error {
	engine.mu.Lock()
	defer engine.mu.Unlock()
	session := engine.active
	if session == nil || session.project.ID == "" || !deviceIDPattern.MatchString(session.deviceID) {
		return nil
	}
	nameFile := filepath.Join(session.manifestDir, "device-name-"+session.deviceID+".json")
	var nearbyErr error
	if session.nearby != nil {
		nearbyErr = session.writeNearbyTag(session.deviceID, session.nearby.self.ID)
	}
	// An optional shell hint can be retried at refresh without stopping file sync.
	_ = session.publishSSHPort(engine.root)
	_ = session.publishSSHPairing()
	return errors.Join(manifest.Write(nameFile, engine.localDeviceName()), nearbyErr, session.publishActivity())
}
