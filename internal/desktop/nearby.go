package desktop

import (
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"log"
	"maps"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/dbwodlf3/Syncworking/internal/atomicfile"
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
	NameConflict bool // Another device uses or used this name and nobody has confirmed this one.
}

type NearbyState struct {
	Self        NearbyDevice
	Devices     []NearbyDevice
	Listening   bool
	Error       string
	DirectReady bool
	Invitations []DirectInvitation
}

// nearbyPresence orders the announcements of each kind by the sender's clock.
// This PC's clock decides how long they count.
type nearbyPresence struct {
	name, address             string
	sent, expires             time.Time
	inbox                     string // The address and port that accept direct invitations.
	directSent, directExpires time.Time
	legacySent, legacyExpires time.Time
}

func (peer nearbyPresence) device(id string, now time.Time) NearbyDevice {
	direct := now.Before(peer.directExpires)
	return NearbyDevice{Name: peer.name, ID: id, CanInvite: direct, LegacyDirect: !direct && now.Before(peer.legacyExpires)}
}

type nearbyDiscovery struct {
	key         ed25519.PrivateKey
	self        NearbyDevice
	namePath    string
	defaultName string
	historyPath string
	saving      sync.Mutex // Keeps the versions of the history in order.
	mu          sync.Mutex
	known       map[string]knownDevice
	unsaved     bool
	saveErr     error
	online      map[string]nearbyPresence
	count       int
	direct      atomic.Pointer[directInbox] // Set as soon as its port is free.
}

func newNearbyDiscovery(root string) (*nearbyDiscovery, error) {
	path := filepath.Join(root, "nearby-key")
	seed, err := atomicfile.ReadRegular(path, ed25519.SeedSize)
	if os.IsNotExist(err) {
		_, key, keyErr := ed25519.GenerateKey(nil)
		if keyErr != nil {
			return nil, keyErr
		}
		if err = publishNearbyKey(path, key.Seed()); err != nil {
			return nil, err
		}
		seed, err = atomicfile.ReadRegular(path, ed25519.SeedSize)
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
		defaultName = "Syncworking"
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
		historyPath: filepath.Join(root, "nearby-devices.json"),
		online:      make(map[string]nearbyPresence),
	}
	// Versions up to v1.0.13 kept every name forever in another format.
	_ = os.Remove(filepath.Join(root, "nearby-history.json"))
	d.loadHistory()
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
	if err := atomicfile.Replace(d.namePath, filepath.Dir(d.namePath), []byte(name)); err != nil {
		return err
	}
	if name == "" {
		name = d.defaultName
	}
	d.self.Name = name
	return nil
}

// Publish a complete identity without replacing one created by another instance.
func publishNearbyKey(path string, seed []byte) error {
	err := atomicfile.Create(path, seed)
	if errors.Is(err, os.ErrExist) {
		return nil
	}
	return err
}

func nearbyID(public ed25519.PublicKey) string {
	hash := sha256.Sum256(public)
	return hex.EncodeToString(hash[:])
}

func (d *nearbyDiscovery) snapshot(now time.Time) NearbyState {
	d.mu.Lock()
	defer d.mu.Unlock()
	result := NearbyState{Self: d.self, Listening: d.count > 0}
	if d.saveErr != nil {
		result.Error = d.saveErr.Error()
	}
	names := d.usedNames(now)
	for id, presence := range d.online {
		if now.Before(presence.expires) {
			device := presence.device(id, now)
			device.NameConflict = d.sharesName(id, device.Name, names)
			result.Devices = append(result.Devices, device)
		}
	}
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
	if err != nil {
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
	if !now.Before(peer.expires) {
		// Start over, because a PC that returns can have its clock set back.
		peer = nearbyPresence{}
	}
	// An announcement counts once, when it is newer than the last one. Two
	// PCs need not agree about the time.
	expires := now.Add(lan.PresenceLifetime)
	if sent.After(peer.sent) {
		peer.name, peer.address, peer.sent, peer.expires = name, address, sent, expires
		d.remember(id, name, now)
	}
	// Each protocol is announced separately. A plain heartbeat can keep a PC
	// visible, but only a signed direct announcement refreshes its invite address.
	switch capability {
	case directCapability:
		if sent.After(peer.directSent) {
			peer.inbox, peer.directSent, peer.directExpires = net.JoinHostPort(address, strconv.Itoa(directInvitePort)), sent, expires
		}
	case legacyDirectCapability:
		if sent.After(peer.legacySent) {
			peer.legacySent, peer.legacyExpires = sent, expires
		}
	}
	d.online[id] = peer
}

type nearbySocket struct {
	addresses string
	conn      *net.UDPConn
}

// openInbox listens for direct invitations. Another program or another user of
// this PC can hold the port for a while, so run tries again.
func (d *nearbyDiscovery) openInbox(address string, register ...func(*http.ServeMux)) error {
	if d.direct.Load() != nil {
		return nil
	}
	inbox, err := listenDirectInbox(d, address, register...)
	if err == nil {
		d.direct.Store(inbox)
	}
	return err
}

func (d *nearbyDiscovery) run(done <-chan struct{}, register ...func(*http.ServeMux)) {
	sockets := make(map[int]nearbySocket)
	var readers sync.WaitGroup
	defer func() {
		for _, socket := range sockets {
			socket.conn.Close()
		}
		readers.Wait()
	}()
	inboxFailed := false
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
		err := d.openInbox(net.JoinHostPort("0.0.0.0", strconv.Itoa(directInvitePort)), register...)
		if err != nil && !inboxFailed {
			log.Printf("direct invitations: %v", err)
		}
		inboxFailed = err != nil
		now := time.Now()
		d.mu.Lock()
		d.count = len(sockets)
		maps.DeleteFunc(d.online, func(_ string, peer nearbyPresence) bool { return !now.Before(peer.expires) })
		d.mu.Unlock()
		_ = d.saveHistory(now) // The nearby list shows a failure.
		packet := d.announce(now)
		var direct []byte
		if d.direct.Load() != nil {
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
	// Every mDNS program of the LAN uses this port. Windows reports an error
	// for a datagram that exceeds the buffer.
	data := make([]byte, 64<<10)
	for {
		n, source, err := conn.ReadFromUDP(data)
		if errors.Is(err, net.ErrClosed) {
			return
		}
		if err != nil {
			time.Sleep(time.Second)
			continue
		}
		if source.Port == nearbyGroup.Port {
			lan.ReadPresence(data[:n], func(fields []string) { d.acceptFrom(fields, time.Now(), source.IP.String()) })
		}
	}
}

// address returns where a device last announced itself, or an empty string once
// that announcement has expired.
func (d *nearbyDiscovery) address(id string, now time.Time) string {
	d.mu.Lock()
	defer d.mu.Unlock()
	if peer := d.online[id]; now.Before(peer.expires) {
		return peer.address
	}
	return ""
}

func (d *Desktop) Nearby() NearbyState {
	if d.nearby == nil {
		return NearbyState{Error: d.nearbyError}
	}
	state := d.nearby.snapshot(time.Now())
	if inbox := d.nearby.direct.Load(); inbox != nil {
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
