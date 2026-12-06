package desktop

import (
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/dbwodlf3/Syncworking/internal/lan"
	"github.com/dbwodlf3/Syncworking/internal/projects"
)

// Keep this standalone signed announcement in releases that support the same
// two-digit approval exchange, even when they advertise additional protocols.
const directCapability = "direct-code-v2"
const legacyDirectCapability = "direct-v1"

var nearbyGroup = &net.UDPAddr{IP: net.IPv4(224, 0, 0, 251), Port: 5353}

type NearbyDevice struct {
	Name, ID     string
	CanInvite    bool
	LegacyDirect bool
}

type NearbyState struct {
	Self        NearbyDevice
	Devices     []NearbyDevice
	Conflicts   []string
	Listening   bool
	Error       string
	DirectReady bool
	Invitations []DirectInvitation
}

type nearbyPresence struct {
	name, address string
	expires       time.Time
	directAddress string
	directExpires time.Time
	legacyExpires time.Time
}

func (peer nearbyPresence) device(id string, now time.Time) NearbyDevice {
	direct := now.Before(peer.directExpires)
	return NearbyDevice{Name: peer.name, ID: id, CanInvite: direct, LegacyDirect: !direct && now.Before(peer.legacyExpires)}
}

type nearbyDiscovery struct {
	key         ed25519.PrivateKey
	self        NearbyDevice
	path        string
	namePath    string
	defaultName string
	mu          sync.Mutex
	known       map[string]map[string]string
	online      map[string]nearbyPresence
	count       int
	saveErr     error
	direct      *directInbox
}

func newNearbyDiscovery(root string) (*nearbyDiscovery, error) {
	path := filepath.Join(root, "nearby-key")
	seed, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		_, key, keyErr := ed25519.GenerateKey(nil)
		if keyErr != nil {
			return nil, keyErr
		}
		if err = writeNearbyFile(path, key.Seed()); err != nil {
			return nil, err
		}
		seed, err = os.ReadFile(path)
	}
	if err != nil {
		return nil, err
	}
	if len(seed) != ed25519.SeedSize {
		return nil, errors.New("저장된 주변 기기 식별 키를 읽을 수 없습니다")
	}
	key := ed25519.NewKeyFromSeed(seed)
	defaultName, _ := os.Hostname()
	if !validNearbyName(defaultName) {
		defaultName = "SyncWorking"
	}
	namePath := filepath.Join(root, "nearby-name")
	name := defaultName
	if saved, err := os.ReadFile(namePath); err == nil {
		if validNearbyName(string(saved)) {
			name = string(saved)
		}
	} else if !os.IsNotExist(err) {
		return nil, err
	}
	d := &nearbyDiscovery{
		key: key, self: NearbyDevice{Name: name, ID: nearbyID(key.Public().(ed25519.PublicKey))},
		namePath: namePath, defaultName: defaultName,
		path:  filepath.Join(root, "nearby-history.json"),
		known: make(map[string]map[string]string), online: make(map[string]nearbyPresence),
	}
	data, err := os.ReadFile(d.path)
	if err == nil {
		if err = json.Unmarshal(data, &d.known); err != nil {
			return nil, err
		}
	} else if !os.IsNotExist(err) {
		return nil, err
	}
	if d.known == nil {
		d.known = make(map[string]map[string]string)
	}
	d.remember(d.self)
	return d, nil
}

func validNearbyName(name string) bool {
	return len(name) <= 255 && projects.ValidLabel(name)
}

func (d *nearbyDiscovery) setName(input string) error {
	name := strings.TrimSpace(input)
	if name != "" && !validNearbyName(name) {
		return errors.New("표시 이름을 100자, UTF-8 255바이트 이내로 입력하세요")
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if err := writeNearbyFile(d.namePath, []byte(name)); err != nil {
		return err
	}
	if name == "" {
		name = d.defaultName
	}
	d.self.Name = name
	d.remember(d.self)
	return nil
}

func writeNearbyFile(path string, data []byte) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), ".nearby-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	_, err = tmp.Write(data)
	if err := errors.Join(err, tmp.Close()); err != nil {
		return err
	}
	if filepath.Base(path) == "nearby-key" {
		// Publish a complete key without replacing one created by another app instance.
		err := os.Link(tmp.Name(), path)
		if os.IsExist(err) {
			return nil
		}
		return err
	}
	return os.Rename(tmp.Name(), path)
}

func nearbyID(public ed25519.PublicKey) string {
	hash := sha256.Sum256(public)
	return hex.EncodeToString(hash[:])
}

func (d *nearbyDiscovery) remember(device NearbyDevice) {
	name := strings.ToLower(strings.TrimSpace(device.Name))
	if d.known[name] == nil {
		d.known[name] = make(map[string]string)
	}
	if d.known[name][device.ID] == device.Name && d.saveErr == nil {
		return
	}
	d.known[name][device.ID] = device.Name
	data, err := json.Marshal(d.known)
	if err == nil {
		err = writeNearbyFile(d.path, data)
	}
	d.saveErr = err
}

func (d *nearbyDiscovery) snapshot(now time.Time) NearbyState {
	d.mu.Lock()
	defer d.mu.Unlock()
	result := NearbyState{Self: d.self, Listening: d.count > 0}
	if d.saveErr != nil {
		result.Error = "주변 기기 이름 기록을 저장할 수 없습니다."
	}
	for id, device := range d.online {
		if now.Before(device.expires) {
			result.Devices = append(result.Devices, device.device(id, now))
		} else {
			delete(d.online, id)
		}
	}
	for _, devices := range d.known {
		if len(devices) < 2 {
			continue
		}
		name := ""
		for _, variant := range devices {
			if name == "" || variant < name {
				name = variant
			}
		}
		result.Conflicts = append(result.Conflicts, name)
	}
	sort.Strings(result.Conflicts)
	sort.Slice(result.Devices, func(i, j int) bool {
		a, b := result.Devices[i], result.Devices[j]
		if a.Name == b.Name {
			return a.ID < b.ID
		}
		return a.Name < b.Name
	})
	return result
}

func (d *nearbyDiscovery) announce(now time.Time) []byte {
	return d.announcement(now, "")
}

func (d *nearbyDiscovery) announcement(now time.Time, capability string) []byte {
	d.mu.Lock()
	name := d.self.Name
	d.mu.Unlock()
	stamp := now.UTC().Format(time.RFC3339)
	public := d.key.Public().(ed25519.PublicKey)
	message := nearbyMessage(name, stamp, capability)
	signature := ed25519.Sign(d.key, message)
	fields := []string{name, stamp, base64.RawStdEncoding.EncodeToString(public), base64.RawStdEncoding.EncodeToString(signature)}
	if capability != "" {
		fields = append(fields, capability)
	}
	return lan.EncodePresence(fields...)
}

func nearbyMessage(name, stamp, capability string) []byte {
	message := "SyncWorking LAN presence v1\n" + stamp + "\n" + name
	if capability != "" {
		message += "\n" + capability
	}
	return []byte(message)
}

func (d *nearbyDiscovery) accept(fields []string, now time.Time) {
	d.acceptFrom(fields, now, "")
}

func (d *nearbyDiscovery) acceptFrom(fields []string, now time.Time, address string) {
	if (len(fields) != 4 && len(fields) != 5) || !projects.ValidLabel(fields[0]) {
		return
	}
	capability := ""
	if len(fields) == 5 {
		capability = fields[4]
		if capability != directCapability && capability != legacyDirectCapability {
			return
		}
	}
	name, stamp := fields[0], fields[1]
	sent, err := time.Parse(time.RFC3339, stamp)
	if err != nil || sent.After(now.Add(lan.PresenceLifetime)) || !now.Before(sent.Add(lan.PresenceLifetime)) {
		return
	}
	public, err := base64.RawStdEncoding.DecodeString(fields[2])
	if err != nil || len(public) != ed25519.PublicKeySize {
		return
	}
	id := nearbyID(public)
	signature, err := base64.RawStdEncoding.DecodeString(fields[3])
	message := nearbyMessage(name, stamp, capability)
	if id == d.self.ID || err != nil || !ed25519.Verify(public, message, signature) {
		return
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	peer := d.online[id]
	expires := sent.Add(lan.PresenceLifetime)
	if expires.After(peer.expires) {
		peer.name, peer.address, peer.expires = name, address, expires
		d.remember(NearbyDevice{Name: name, ID: id})
	}
	// Each protocol is announced separately. A plain heartbeat can keep a PC
	// visible, but only a signed direct announcement refreshes its invite address.
	switch capability {
	case directCapability:
		if expires.After(peer.directExpires) {
			peer.directAddress, peer.directExpires = address, expires
		}
	case legacyDirectCapability:
		if expires.After(peer.legacyExpires) {
			peer.legacyExpires = expires
		}
	}
	d.online[id] = peer
}

type nearbySocket struct {
	addresses string
	conn      *net.UDPConn
}

func (d *nearbyDiscovery) run(done <-chan struct{}) {
	sockets := make(map[int]nearbySocket)
	var readers sync.WaitGroup
	defer func() {
		for _, socket := range sockets {
			socket.conn.Close()
		}
		readers.Wait()
	}()
	ticker := time.NewTicker(5 * time.Second)
	defer ticker.Stop()
	for {
		if interfaces, err := net.Interfaces(); err == nil {
			available := make(map[int]bool)
			for _, iface := range interfaces {
				if iface.Flags&(net.FlagUp|net.FlagMulticast|net.FlagLoopback) != net.FlagUp|net.FlagMulticast {
					continue
				}
				var addresses []string
				if addrs, err := iface.Addrs(); err == nil {
					for _, addr := range addrs {
						if ip, _, err := net.ParseCIDR(addr.String()); err == nil && ip.To4() != nil {
							addresses = append(addresses, ip.String())
						}
					}
				}
				if len(addresses) == 0 {
					continue
				}
				sort.Strings(addresses)
				address := strings.Join(addresses, ",")
				available[iface.Index] = true
				if socket, ok := sockets[iface.Index]; ok {
					if socket.addresses == address {
						continue
					}
					socket.conn.Close()
					delete(sockets, iface.Index)
				}
				conn, err := net.ListenMulticastUDP("udp4", &iface, nearbyGroup)
				if err != nil {
					continue
				}
				sockets[iface.Index] = nearbySocket{addresses: address, conn: conn}
				readers.Go(func() { d.listen(conn) })
			}
			for index, socket := range sockets {
				if !available[index] {
					socket.conn.Close()
					delete(sockets, index)
				}
			}
		}
		d.mu.Lock()
		d.count = len(sockets)
		d.mu.Unlock()
		now := time.Now()
		packet := d.announce(now)
		var direct []byte
		if d.direct != nil {
			direct = d.announcement(now, directCapability)
		}
		for _, socket := range sockets {
			if direct != nil {
				socket.conn.WriteToUDP(direct, nearbyGroup)
			}
			socket.conn.WriteToUDP(packet, nearbyGroup)
		}
		select {
		case <-done:
			return
		case <-ticker.C:
		}
	}
}

func (d *nearbyDiscovery) listen(conn *net.UDPConn) {
	data := make([]byte, 1500)
	for {
		n, source, err := conn.ReadFromUDP(data)
		if err != nil {
			return
		}
		if source.Port == nearbyGroup.Port {
			lan.ReadPresence(data[:n], func(fields []string) { d.acceptFrom(fields, time.Now(), source.IP.String()) })
		}
	}
}

func (d *Desktop) Nearby() NearbyState {
	if d.nearby == nil {
		return NearbyState{Error: d.nearbyError}
	}
	state := d.nearby.snapshot(time.Now())
	if inbox := d.nearby.direct; inbox != nil {
		state.DirectReady = true
		state.Invitations = inbox.list()
	}
	return state
}

func (d *Desktop) SetNearbyName(name string) error {
	if d.nearby == nil {
		return errors.New("주변 기기 설정을 사용할 수 없습니다")
	}
	return d.nearby.setName(name)
}
