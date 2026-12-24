package desktop

import (
	"maps"
	"net/http"
	"testing"
)

func TestConnectedDevicesTellWhatTheyHaveNotReceived(t *testing.T) {
	d := testDesktop(t)
	self, studio, notebook := testDeviceID("A"), testDeviceID("B"), testDeviceID("C")
	entry := joinedEntry(t, studio)
	expect := func(when string, want map[string]int) {
		t.Helper()
		if got, err := d.UnreceivedChanges(entry.ID); err != nil || !maps.Equal(got, want) {
			t.Fatalf("%s: %v, want %v, %v", when, got, want, err)
		}
	}
	expect("stopped project", map[string]int{})
	_, engine := openMember(t, d, entry, self, studio, notebook)
	engine.setFolders(http.StatusOK, 2)
	engine.connect(studio)
	expect("one device is away", map[string]int{studio: 2 * len(entry.Project.Folders)})
	engine.setFolders(http.StatusOK, 0)
	expect("everything arrived", map[string]int{studio: 0})
	// Its file list is not here yet, so nobody can say what it lacks.
	engine.refuse(studio)
	expect("device without a file list", map[string]int{})
}

func TestPCThatJoinedAgainCountsOnce(t *testing.T) {
	peers := []Peer{
		{ID: "old", NearbyID: "studio"}, {ID: "new", NearbyID: "studio", Connected: true},
		{ID: "away", NearbyID: "office"}, {ID: "unknown"}, {ID: "unknown and here", Connected: true},
	}
	markReplaced(peers)
	for _, peer := range peers {
		if peer.Replaced != (peer.ID == "old") {
			t.Errorf("%s: replaced = %t", peer.ID, peer.Replaced)
		}
	}
	if got, want := countDevices(peers), (DeviceCount{Connected: 2, Total: 4}); got != want {
		t.Errorf("devices: %+v, want %+v", got, want)
	}
}

func TestProjectListCountsConnectedDevices(t *testing.T) {
	d := testDesktop(t)
	self, studio, notebook := testDeviceID("A"), testDeviceID("B"), testDeviceID("C")
	entry := joinedEntry(t, studio)
	_, engine := openMember(t, d, entry, self, studio, notebook)
	engine.connect(studio)
	if _, err := d.Status(entry.ID); err != nil {
		t.Fatal(err)
	}
	list, err := d.Projects()
	if want := (DeviceCount{Connected: 1, Total: 2}); err != nil || list.Devices[entry.ID] != want {
		t.Fatalf("devices: %+v, want %+v, %v", list.Devices, want, err)
	}
	d.StopProject(entry.ID)
	if list, err = d.Projects(); err != nil || len(list.Devices) != 0 {
		t.Fatalf("a stopped project still counts devices: %+v, %v", list.Devices, err)
	}
}
