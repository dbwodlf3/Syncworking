package desktop

import (
	"crypto/ed25519"
	"errors"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/dbwodlf3/Syncworking/internal/lan"
)

func TestNearbyKeyPreservesFirstIdentity(t *testing.T) {
	dir := t.TempDir()
	first, err := newNearbyDiscovery(dir)
	if err != nil {
		t.Fatal(err)
	}
	// Two processes can both see a missing key before either publishes one.
	if err := publishNearbyKey(filepath.Join(dir, "nearby-key"), make([]byte, ed25519.SeedSize)); err != nil {
		t.Fatal(err)
	}
	next, err := newNearbyDiscovery(dir)
	if err != nil {
		t.Fatal(err)
	}
	if next.self.ID != first.self.ID {
		t.Fatal("a second publisher replaced the existing discovery identity")
	}
}

func TestNearbyLegacyInviteIsVisibleButCannotInvite(t *testing.T) {
	receiver, err := newNearbyDiscovery(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	sender, err := newNearbyDiscovery(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().Truncate(time.Second)
	deliver := func(capability string) {
		lan.ReadPresence(sender.announcement(now, capability), func(fields []string) { receiver.acceptFrom(fields, now, "127.0.0.1") })
	}
	deliver("")
	deliver(legacyDirectCapability)
	deliver("")
	lan.ReadPresence(sender.announcement(now, legacyDirectCapability), func(fields []string) {
		fields[4] = directCapability
		receiver.acceptFrom(fields, now, "127.0.0.1")
	})
	devices := receiver.snapshot(now).Devices
	if len(devices) != 1 || devices[0].ID != sender.self.ID || !devices[0].LegacyDirect || devices[0].CanInvite {
		t.Fatalf("legacy device after plain and tampered announcements: %+v", devices)
	}
	deliver(directCapability)
	deliver(legacyDirectCapability)
	deliver("")
	devices = receiver.snapshot(now).Devices
	if len(devices) != 1 || !devices[0].CanInvite || devices[0].LegacyDirect {
		t.Fatalf("expected the signed current capability to take precedence: %+v", devices)
	}
}

func TestNearbyInvitationProtocolsExpireIndependently(t *testing.T) {
	receiver, err := newNearbyDiscovery(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	sender, err := newNearbyDiscovery(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	start := time.Now().Truncate(time.Second)
	publish := func(after time.Duration, capability, address string) {
		at := start.Add(after)
		lan.ReadPresence(sender.announcement(at, capability), func(fields []string) { receiver.acceptFrom(fields, at, address) })
	}
	publish(0, "direct-code-v2", "127.0.0.1") // Wire identifier advertised by v1.0.x releases.
	publish(5*time.Second, "", "127.0.0.2")
	publish(6*time.Second, "future-test-protocol", "127.0.0.3")
	publish(8*time.Second, legacyDirectCapability, "127.0.0.2")
	publish(10*time.Second, "", "127.0.0.2")
	peer, address := receiver.directPeer(sender.self.ID)
	if !peer.CanInvite || peer.LegacyDirect || address != "127.0.0.1:22256" {
		t.Fatalf("lost the compatible protocol or its address: %+v %s", peer, address)
	}
	check := func(at time.Time, direct, legacy bool) {
		t.Helper()
		devices := receiver.snapshot(at).Devices
		if len(devices) != 1 || devices[0].CanInvite != direct || devices[0].LegacyDirect != legacy {
			t.Fatalf("unexpected invitation capabilities at %v: %+v", at, devices)
		}
	}
	check(start.Add(10*time.Second), true, false)
	check(start.Add(lan.PresenceLifetime), false, true)
	check(start.Add(lan.PresenceLifetime+8*time.Second), false, false)
}

func TestNearbyDisplayName(t *testing.T) {
	root := t.TempDir()
	d, err := newNearbyDiscovery(root)
	if err != nil {
		t.Fatal(err)
	}
	original := d.self
	if err := d.setName("  작업실 노트북  "); err != nil {
		t.Fatal(err)
	}
	if err := d.setName(strings.Repeat("가", 86)); err == nil {
		t.Fatal("accepted a name longer than an mDNS TXT field")
	}
	reopened, err := newNearbyDiscovery(root)
	if err != nil {
		t.Fatal(err)
	}
	if reopened.self.Name != "작업실 노트북" || reopened.self.ID != original.ID {
		t.Fatalf("saved name or identity changed unexpectedly: %+v", reopened.self)
	}
	var announced string
	lan.ReadPresence(reopened.announce(time.Now()), func(fields []string) { announced = fields[0] })
	if announced != reopened.self.Name {
		t.Fatalf("announced name = %q", announced)
	}
	if err := reopened.setName(""); err != nil {
		t.Fatal(err)
	}
	reset, err := newNearbyDiscovery(root)
	if err != nil {
		t.Fatal(err)
	}
	if reset.self != original {
		t.Fatalf("did not restore the default name and identity: %+v", reset.self)
	}
}

// hear passes an announcement on, received at a given time on this PC's clock.
func hear(receiver *nearbyDiscovery, packet []byte, at time.Time) {
	lan.ReadPresence(packet, func(fields []string) { receiver.acceptFrom(fields, at, "192.0.2.7") })
}

func TestNearbyPresenceFollowsTheLocalClock(t *testing.T) {
	receiver, sender := testDiscovery(t), testDiscovery(t)
	now := time.Now().Truncate(time.Second)
	lan.ReadPresence(sender.announce(now), func(fields []string) {
		fields[0] = "변조된 이름"
		receiver.acceptFrom(fields, now, "192.0.2.7")
	})
	hear(receiver, receiver.announce(now), now)
	if got := receiver.snapshot(now); len(got.Devices) != 0 {
		t.Fatalf("accepted a tampered or local announcement: %+v", got.Devices)
	}
	visible := func(at time.Time) bool { return len(receiver.snapshot(at).Devices) == 1 }
	// Two PCs can disagree about the time of day.
	for _, difference := range []time.Duration{0, time.Hour, -time.Hour} {
		packet := sender.announce(now.Add(difference))
		hear(receiver, packet, now)
		if !visible(now.Add(lan.PresenceLifetime-time.Second)) || visible(now.Add(lan.PresenceLifetime)) {
			t.Fatalf("with a clock difference of %v the announcement does not count for %v", difference, lan.PresenceLifetime)
		}
		// Neither the same nor an older announcement keeps a PC visible.
		hear(receiver, packet, now.Add(10*time.Second))
		hear(receiver, sender.announce(now.Add(difference-time.Minute)), now.Add(10*time.Second))
		if visible(now.Add(lan.PresenceLifetime)) {
			t.Fatal("a repeated announcement extended the presence")
		}
		if got := receiver.address(sender.self.ID, now); got != "192.0.2.7" {
			t.Fatalf("address = %q", got)
		}
		now = now.Add(lan.PresenceLifetime) // The next clock starts after this one has left.
	}
}

func TestNearbyNameConflicts(t *testing.T) {
	d := testDesktop(t)
	root := t.TempDir()
	reopen := func() {
		t.Helper()
		var err error
		if d.nearby, err = newNearbyDiscovery(root); err != nil {
			t.Fatal(err)
		}
	}
	reopen()
	first, second := testDiscovery(t), testDiscovery(t)
	first.self.Name, second.self.Name = "작업실 PC", "작업실pc\u200b"
	now := time.Now()
	conflict := func(sender *nearbyDiscovery, at time.Time) bool {
		t.Helper()
		hear(d.nearby, sender.announce(at), at)
		for _, device := range d.nearby.snapshot(at).Devices {
			if device.ID == sender.self.ID {
				return device.NameConflict
			}
		}
		t.Fatal("device is not listed")
		return false
	}
	if conflict(first, now) {
		t.Fatal("a unique name is a conflict")
	}
	// The name stays reserved while its device is offline, also after a restart.
	if err := d.nearby.saveHistory(now); err != nil {
		t.Fatal(err)
	}
	reopen()
	later := now.Add(24 * time.Hour)
	if !conflict(second, later) || d.Nearby().Error != "" {
		t.Fatal("a second device with the name of an offline one is not marked")
	}
	if err := d.ConfirmNearbyDevice(second.self.ID); err != nil || conflict(second, later.Add(time.Second)) {
		t.Fatal("a confirmed device is still marked", err)
	}
	reopen()
	if conflict(second, later.Add(2*time.Second)) || !conflict(first, later.Add(2*time.Second)) {
		t.Fatal("the confirmation did not survive a restart, or covered both devices")
	}
	d.nearby.self.Name, second.self.Name = "회의실 PC", "회의실 pc"
	if !conflict(second, later.Add(3*time.Second)) {
		t.Fatal("a confirmed device took over the name of this PC")
	}
	if conflict(first, later.Add(4*time.Second)) {
		t.Fatal("a name that nobody else uses any more is still a conflict")
	}
	third := testDiscovery(t)
	third.self.Name = first.self.Name
	if conflict(third, later.Add(nameMemory+48*time.Hour)) {
		t.Fatal("a device that left long ago still reserves its name")
	}
	if err := d.ConfirmNearbyDevice("unknown"); err == nil {
		t.Fatal("confirmed an unknown device")
	}
}

func TestNearbyHistoryLimits(t *testing.T) {
	root := t.TempDir()
	putFixture(t, filepath.Join(root, "nearby-history.json"), `{"studio":{"abc":"Studio"}}`)
	var d *nearbyDiscovery
	for _, damaged := range []string{`{"abc":`, `{"abc":{"Name":"Studio","Confirmed":true},"def":false}`} {
		putFixture(t, filepath.Join(root, "nearby-devices.json"), damaged)
		var err error
		d, err = newNearbyDiscovery(root)
		if err != nil {
			t.Fatal("damaged history prevents discovery", err)
		}
		if len(d.known) != 0 {
			t.Fatal("loaded a partial set of confirmations from damaged history")
		}
	}
	if _, err := os.Stat(filepath.Join(root, "nearby-history.json")); !os.IsNotExist(err) {
		t.Fatal("the unlimited history of earlier versions is still there", err)
	}
	now := time.Now()
	// Many new names do not push out one that is known. A person can still confirm
	// one that found no room.
	for i := range maxKnownDevices + 10 {
		d.remember(strconv.Itoa(i), "PC", now.Add(time.Duration(i-400)*time.Hour))
	}
	d.online["265"] = nearbyPresence{name: "Studio", expires: now.Add(time.Minute)}
	d.online["266"] = nearbyPresence{name: "studio", expires: now.Add(time.Minute)}
	marked := func() (ids []string) {
		for _, device := range d.snapshot(now).Devices {
			if device.NameConflict {
				ids = append(ids, device.ID)
			}
		}
		return ids
	}
	if ids := marked(); !slices.Equal(ids, []string{"265", "266"}) || !d.nameConflict("266", "studio") {
		t.Fatal("two new devices with the same name are not marked", ids)
	}
	if err := errors.Join(d.confirm("1", now), d.confirm("265", now)); err != nil {
		t.Fatal(err)
	}
	if ids := marked(); !slices.Equal(ids, []string{"266"}) {
		t.Fatal("marked after the first one was confirmed:", ids)
	}
	if err := d.confirm("264", now); err == nil {
		t.Fatal("confirmed a device that is not there")
	}
	reopened, err := newNearbyDiscovery(root)
	if err != nil {
		t.Fatal(err)
	}
	if len(reopened.known) != maxKnownDevices || !reopened.known["1"].Confirmed || reopened.known["2"].Name != "PC" || reopened.known["264"].Name != "" ||
		reopened.known["265"].Name != "Studio" || !reopened.known["265"].Confirmed {
		t.Fatalf("kept %d devices", len(reopened.known))
	}
	if reopened.remember("new", "Laptop", now.Add(2*nameMemory)); reopened.known["new"].Name != "Laptop" || len(reopened.known) != 3 {
		t.Fatalf("old names leave no room, there are %d devices", len(reopened.known))
	}
	if err := os.Remove(d.historyPath); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(d.historyPath, 0700); err != nil {
		t.Fatal(err)
	}
	d.remember("2", "Laptop", now)
	if err := d.saveHistory(now); err == nil || d.snapshot(now).Error == "" {
		t.Fatal("a failed save is not reported")
	}
	if err := os.Remove(d.historyPath); err != nil {
		t.Fatal(err)
	}
	if err := d.saveHistory(now); err != nil || d.snapshot(now).Error != "" {
		t.Fatal("the next save did not clear the failure", err)
	}
}

func TestDiscoverySurvivesOtherMulticastTraffic(t *testing.T) {
	receiver, sender := testDiscovery(t), testDiscovery(t)
	conn, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	source, err := net.DialUDP("udp4", nil, conn.LocalAddr().(*net.UDPAddr))
	if err != nil {
		t.Fatal(err)
	}
	defer source.Close()
	group := nearbyGroup
	defer func() { nearbyGroup = group }()
	nearbyGroup = &net.UDPAddr{IP: group.IP, Port: source.LocalAddr().(*net.UDPAddr).Port}
	stopped := make(chan struct{})
	go func() {
		receiver.listen(conn)
		close(stopped)
	}()
	defer func() {
		conn.Close()
		<-stopped
	}()
	// Windows fails to read a datagram that does not fit into the buffer.
	if _, err := source.Write(make([]byte, 9000)); err != nil {
		t.Fatal(err)
	}
	if _, err := source.Write(sender.announce(time.Now())); err != nil {
		t.Fatal(err)
	}
	awaitPeerFor(t, 5*time.Second, "an announcement after a large datagram", func() bool {
		return len(receiver.snapshot(time.Now()).Devices) == 1
	})
}

func TestInboxOpensOnceItsPortIsFree(t *testing.T) {
	d := testDiscovery(t)
	other, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	address := other.Addr().String()
	if err := d.openInbox(address); err == nil || d.direct.Load() != nil {
		t.Fatal("opened a port that another program holds")
	}
	other.Close()
	if err := d.openInbox(address); err != nil {
		t.Fatal(err)
	}
	inbox := d.direct.Load()
	defer inbox.server.Close()
	if err := d.openInbox(address); err != nil || d.direct.Load() != inbox {
		t.Fatal("opened the inbox twice", err)
	}
}
