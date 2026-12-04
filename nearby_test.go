package main

import (
	"strings"
	"testing"
	"time"
)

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
	readNearbyPacket(reopened.announce(time.Now()), func(fields []string) { announced = fields[0] })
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
		readNearbyPacket(packet, func(fields []string) { receiver.accept(fields, at) })
	}
	readNearbyPacket(packet, func(fields []string) {
		fields[0] = "변조된 이름"
		receiver.accept(fields, now)
	})
	deliver(packet, now.Add(nearbyLifetime))
	deliver(receiver.announce(now), now)
	if got := receiver.snapshot(now); len(got.Devices) != 0 {
		t.Fatalf("accepted tampered, expired, or local presence: %+v", got.Devices)
	}
	deliver(packet, now)
	if got := receiver.snapshot(now); len(got.Devices) != 1 || got.Devices[0] != sender.self || len(got.Conflicts) != 0 {
		t.Fatalf("unexpected verified presence: %+v", got)
	}
	later := now.Add(nearbyLifetime)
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
	readNearbyPacket(second.announce(later), func(fields []string) { reopened.accept(fields, later) })
	got := reopened.snapshot(later)
	if len(got.Devices) != 1 || got.Devices[0] != second.self ||
		len(got.Conflicts) != 1 || got.Conflicts[0] != sender.self.Name || got.Error != "" {
		t.Fatalf("expected a collision against the remembered offline device: %+v", got)
	}
}
