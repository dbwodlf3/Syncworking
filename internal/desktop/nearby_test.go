package desktop

import (
	"crypto/ed25519"
	"path/filepath"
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
		lan.ReadPresence(sender.announcement(now, capability), func(fields []string) { receiver.accept(fields, now) })
	}
	deliver("")
	deliver(legacyDirectCapability)
	deliver("")
	lan.ReadPresence(sender.announcement(now, legacyDirectCapability), func(fields []string) {
		fields[4] = directCapability
		receiver.accept(fields, now)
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
	start := time.Now().Truncate(time.Second).Add(-10 * time.Second)
	publish := func(stamp time.Time, capability, address string) {
		lan.ReadPresence(sender.announcement(stamp, capability), func(fields []string) {
			receiver.acceptFrom(fields, start.Add(10*time.Second), address)
		})
	}
	// The newer heartbeat arrives before the compatible protocol advertisement.
	publish(start.Add(5*time.Second), "", "127.0.0.2")
	publish(start, "direct-code-v2", "127.0.0.1") // Wire identifier advertised by v1.0.x releases.
	publish(start.Add(6*time.Second), "future-test-protocol", "127.0.0.3")
	publish(start.Add(8*time.Second), legacyDirectCapability, "127.0.0.2")
	publish(start.Add(10*time.Second), "", "127.0.0.2")
	peer, address := receiver.directPeer(sender.self.ID)
	if !peer.CanInvite || peer.LegacyDirect || address != "127.0.0.1" {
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

func TestNearbySignedPresenceAndHistory(t *testing.T) {
	root := t.TempDir()
	receiver, err := newNearbyDiscovery(root)
	if err != nil {
		t.Fatal(err)
	}
	sender, err := newNearbyDiscovery(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	sender.self.Name = "작업실 PC"
	now := time.Now().Truncate(time.Second)
	packet := sender.announce(now)
	deliver := func(packet []byte, at time.Time) {
		lan.ReadPresence(packet, func(fields []string) { receiver.accept(fields, at) })
	}
	lan.ReadPresence(packet, func(fields []string) {
		fields[0] = "변조된 이름"
		receiver.accept(fields, now)
	})
	deliver(packet, now.Add(lan.PresenceLifetime))
	deliver(receiver.announce(now), now)
	if got := receiver.snapshot(now); len(got.Devices) != 0 {
		t.Fatalf("accepted tampered, expired, or local presence: %+v", got.Devices)
	}
	deliver(packet, now)
	if got := receiver.snapshot(now); len(got.Devices) != 1 || got.Devices[0] != sender.self || len(got.Conflicts) != 0 {
		t.Fatalf("unexpected verified presence: %+v", got)
	}
	later := now.Add(lan.PresenceLifetime)
	deliver(packet, later)
	if got := receiver.snapshot(later); len(got.Devices) != 0 {
		t.Fatalf("stale presence was extended: %+v", got.Devices)
	}

	reopened, err := newNearbyDiscovery(root)
	if err != nil {
		t.Fatal(err)
	}
	if reopened.self != receiver.self {
		t.Fatal("local identity changed after restart")
	}
	second, err := newNearbyDiscovery(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	second.self.Name = "작업실 pc"
	lan.ReadPresence(second.announce(later), func(fields []string) { reopened.accept(fields, later) })
	got := reopened.snapshot(later)
	if len(got.Devices) != 1 || got.Devices[0] != second.self ||
		len(got.Conflicts) != 1 || got.Conflicts[0] != sender.self.Name || got.Error != "" {
		t.Fatalf("expected a collision against the remembered offline device: %+v", got)
	}
}
