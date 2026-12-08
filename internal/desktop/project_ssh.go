package desktop

import (
	"path/filepath"
	"strconv"

	"github.com/dbwodlf3/Syncworking/internal/manifest"
)

// This is the port observed at local setup. Reachability is checked from the
// requesting device. No address, account, credential or command is published.
const sshHostPortFile = "ssh-host-port.json"

type sshPortRecord struct {
	Port uint16 `json:"port"`
	deviceSignature
}

func (r sshPortRecord) signingBytes(projectID, deviceID string) []byte {
	return []byte("Syncworking SSH port v1\x00" + projectID + "\x00" + deviceID + "\x00" + strconv.Itoa(int(r.Port)))
}

func (s *syncSession) configuredSSHPort(deviceID string) uint16 {
	if s.projectID == "" || !deviceIDPattern.MatchString(deviceID) {
		return 0
	}
	var record sshPortRecord
	ok, err := manifest.Read(filepath.Join(s.manifestDir, "ssh-port-"+deviceID+".json"), &record)
	if err != nil || !ok || record.Port == 0 || !record.verify(deviceID, record.signingBytes(s.projectID, deviceID)) {
		return 0
	}
	return record.Port
}

func (s *syncSession) publishSSHPort(root string) error {
	var port uint16
	ok, err := manifest.Read(filepath.Join(root, sshHostPortFile), &port)
	if err != nil || !ok || port == 0 || s.configuredSSHPort(s.deviceID) == port {
		return err
	}
	record := sshPortRecord{Port: port}
	if err := record.sign(filepath.Dir(s.manifestDir), s.deviceID, record.signingBytes(s.projectID, s.deviceID)); err != nil {
		return err
	}
	return manifest.Write(filepath.Join(s.manifestDir, "ssh-port-"+s.deviceID+".json"), record)
}
