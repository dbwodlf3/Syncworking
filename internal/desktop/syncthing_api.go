package desktop

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"regexp"
	"strconv"
	"strings"

	"github.com/dbwodlf3/Syncworking/internal/lan"
	"github.com/dbwodlf3/Syncworking/internal/projects"
)

var deviceIDPattern = regexp.MustCompile("^" + projects.DeviceIDFormat + "$")

type SyncStatus struct {
	Running   bool           `json:"running"`
	DeviceID  string         `json:"deviceId"`
	Addresses []string       `json:"addresses"`
	LAN       []lan.Address  `json:"lan"`
	Peers     []Peer         `json:"peers"`
	Folders   []FolderStatus `json:"folders"`
	Remaining int            `json:"remaining"`
	Error     string         `json:"error"`
}

type FolderStatus struct {
	Name      string
	State     string
	Remaining int
}

type Peer struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	DisplayName string `json:"displayName,omitempty"`
	Address     string `json:"address"`
	Connected   bool   `json:"connected"`
	NearbyID    string `json:"nearbyId,omitempty"`
	DirectLAN   bool   `json:"directLan,omitempty"`
	SSHPort     uint16 `json:"sshPort,omitempty"`
	SSHRequest  bool   `json:"sshRequest,omitempty"`
	SSHApproved bool   `json:"sshApproved,omitempty"`
	connectedIP string
}

func (session *syncSession) api(method, endpoint string, data, output any) error {
	if session.client == nil {
		return errors.New("Syncthing 제어 연결이 없습니다")
	}
	var body io.Reader
	if data != nil {
		payload, err := json.Marshal(data)
		if err != nil {
			return err
		}
		body = bytes.NewReader(payload)
	}
	req, err := http.NewRequest(method, session.url+"/rest/"+endpoint, body)
	if err != nil {
		return err
	}
	if session.key != "" && req.URL.Scheme != "https" {
		return errors.New("Syncthing 제어 키를 보내려면 HTTPS 연결이 필요합니다")
	}
	req.Header.Set("X-API-Key", session.key)
	req.Header.Set("Content-Type", "application/json")
	response, err := session.client.Do(req)
	if err != nil {
		return err
	}
	defer response.Body.Close()
	if response.StatusCode/100 != 2 {
		message, _ := io.ReadAll(io.LimitReader(response.Body, 256))
		return fmt.Errorf("Syncthing API %d: %s", response.StatusCode, strings.TrimSpace(string(message)))
	}
	if output == nil {
		return nil
	}
	return json.NewDecoder(response.Body).Decode(output)
}

func (engine *syncEngine) status() (SyncStatus, error) {
	engine.mu.Lock()
	defer engine.mu.Unlock()
	if engine.active == nil {
		return SyncStatus{}, nil
	}
	select {
	case <-engine.active.done:
		var result SyncStatus
		if engine.active.exitError != nil {
			result.Error = "Syncthing 프로세스가 종료됐습니다"
		}
		engine.active = nil
		return result, nil
	default:
		return engine.active.status()
	}
}

func (session *syncSession) status() (SyncStatus, error) {
	result := SyncStatus{Running: true, DeviceID: session.deviceID, LAN: lan.Addresses()}
	var err error
	if result.Peers, err = session.peers(result.LAN); err != nil {
		return SyncStatus{}, err
	}
	for _, expected := range session.project.Folders {
		var stats struct {
			State          string
			NeedTotalItems int
		}
		if err := session.api(http.MethodGet, "db/status?folder="+expected.ID, nil, &stats); err != nil {
			return SyncStatus{}, err
		}
		result.Folders = append(result.Folders, FolderStatus{Name: expected.Name, State: stats.State, Remaining: stats.NeedTotalItems})
		result.Remaining += stats.NeedTotalItems
	}
	for _, address := range result.LAN {
		result.Addresses = append(result.Addresses, net.JoinHostPort(address.IP, strconv.Itoa(session.port)))
	}
	return result, nil
}

func (engine *syncEngine) connectedPeers() ([]Peer, error) {
	engine.mu.Lock()
	defer engine.mu.Unlock()
	if engine.active == nil {
		return nil, nil
	}
	select {
	case <-engine.active.done:
		return nil, nil
	default:
		return engine.active.peers(lan.Addresses())
	}
}

func (engine *syncEngine) connectedWorkerDevices(projectID, manifestDir string) (map[string]bool, error) {
	engine.mu.Lock()
	defer engine.mu.Unlock()
	s := engine.active
	if s == nil || s.projectID != projectID || s.manifestDir != manifestDir {
		return nil, nil
	}
	select {
	case <-s.done:
		return nil, nil
	default:
	}
	peers, err := s.peers(lan.Addresses())
	if err != nil {
		return nil, err
	}
	connected := make(map[string]bool)
	for _, p := range peers {
		if p.Connected {
			connected[p.ID] = true
		}
	}
	return connected, nil
}

func (session *syncSession) peers(local []lan.Address) ([]Peer, error) {
	var links struct {
		Connections map[string]struct {
			Connected bool
			Type      string
			Address   string
		}
	}
	var devices []struct {
		DeviceID  string
		Name      string
		Addresses []string
	}
	if err := session.api(http.MethodGet, "system/connections", nil, &links); err != nil {
		return nil, err
	}
	if err := session.api(http.MethodGet, "config/devices", nil, &devices); err != nil {
		return nil, err
	}
	var peers []Peer
	for _, device := range devices {
		if device.DeviceID == session.deviceID {
			continue
		}
		link := links.Connections[device.DeviceID]
		peer := Peer{ID: device.DeviceID, Name: device.Name, DisplayName: session.peerDisplayName(device.DeviceID), Connected: link.Connected}
		if link.Connected && (link.Type == "tcp-client" || link.Type == "tcp-server") {
			if endpoint, err := netip.ParseAddrPort(link.Address); err == nil {
				peer.connectedIP = endpoint.Addr().Unmap().String()
			}
		}
		if len(device.Addresses) > 0 {
			peer.Address = device.Addresses[0]
		}
		peers = append(peers, peer)
	}
	session.identifyPeers(peers, local)
	return peers, nil
}

func (engine *syncEngine) pair(id, address string) (SyncStatus, error) {
	return engine.pairFor(nil, id, address)
}

func (engine *syncEngine) pairFor(expected *syncSession, id, address string) (SyncStatus, error) {
	engine.mu.Lock()
	defer engine.mu.Unlock()
	session := engine.active
	if session == nil || (expected != nil && session != expected) {
		return SyncStatus{}, errors.New("먼저 동기화를 시작하세요")
	}
	id = strings.ToUpper(strings.TrimSpace(id))
	if !deviceIDPattern.MatchString(id) {
		return SyncStatus{}, errors.New("상대 장치의 Device ID를 확인하세요")
	}
	endpoint, err := peerEndpoint(address, session.port)
	if err != nil {
		return SyncStatus{}, err
	}
	if session.deviceID == id {
		return SyncStatus{}, errors.New("다른 장치의 Device ID를 입력하세요")
	}

	var devices []map[string]any
	if err := session.api(http.MethodGet, "config/devices", nil, &devices); err != nil {
		return SyncStatus{}, err
	}
	var device map[string]any
	for _, candidate := range devices {
		if candidate["deviceID"] == id {
			device = candidate
			break
		}
	}
	if device == nil {
		if err := session.api(http.MethodGet, "config/defaults/device", nil, &device); err != nil {
			return SyncStatus{}, err
		}
	}
	device["deviceID"] = id
	device["addresses"] = []string{endpoint}

	updates, err := session.foldersWithPeer(id)
	if err != nil {
		return SyncStatus{}, err
	}
	if err := session.api(http.MethodPost, "config/devices", device, nil); err != nil {
		return SyncStatus{}, err
	}
	if err := session.api(http.MethodPut, "config/folders", updates, nil); err != nil {
		return SyncStatus{}, err
	}
	return session.status()
}

func peerEndpoint(address string, defaultPort int) (string, error) {
	address = strings.TrimPrefix(strings.TrimSpace(address), "tcp://")
	host, port, err := net.SplitHostPort(address)
	if err != nil {
		host, port = address, strconv.Itoa(defaultPort)
	}
	ip := net.ParseIP(host)
	portNumber, portErr := strconv.Atoi(port)
	if ip == nil || ip.To4() == nil || portErr != nil || portNumber < 1 || portNumber > 65535 {
		return "", errors.New("상대 PC의 IPv4 주소와 포트를 확인하세요")
	}
	return "tcp://" + net.JoinHostPort(host, port), nil
}

func (session *syncSession) foldersWithPeer(id string) ([]map[string]json.RawMessage, error) {
	folders, err := session.readFolders()
	if err != nil {
		return nil, err
	}
	if len(folders) == 0 {
		return nil, errors.New("공유할 프로젝트 폴더가 없습니다")
	}
	updates := make([]map[string]json.RawMessage, 0, len(folders))
	for _, folder := range folders {
		var members []map[string]any
		if err := json.Unmarshal(folder["devices"], &members); err != nil {
			return nil, err
		}
		found := false
		for _, member := range members {
			if password, _ := member["encryptionPassword"].(string); password != "" {
				return nil, errors.New("프로젝트 폴더가 별도 저장 암호화를 사용합니다")
			}
			member["encryptionPassword"] = ""
			found = found || member["deviceID"] == id
		}
		if !found {
			members = append(members, map[string]any{"deviceID": id, "encryptionPassword": ""})
		}
		folder["devices"], err = json.Marshal(members)
		if err != nil {
			return nil, err
		}
		updates = append(updates, folder)
	}
	return updates, nil
}

func (engine *syncEngine) revoke(id string) error {
	engine.mu.Lock()
	defer engine.mu.Unlock()
	session := engine.active
	if session == nil || !deviceIDPattern.MatchString(id) {
		return errors.New("접근을 해제할 기기를 확인하세요")
	}
	if id == session.deviceID {
		return errors.New("이 PC의 접근 권한은 해제할 수 없습니다")
	}
	return session.api(http.MethodDelete, "config/devices/"+id, nil, nil)
}
