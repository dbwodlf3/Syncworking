package desktop

import (
	"encoding/json"
	"encoding/xml"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// All test peers live on this PC. Even a short wildcard port probe can cause
// Windows to ask for network access for each new go-build test executable.
func init() {
	syncNetwork.host = "127.0.0.1"
	syncNetwork.checkProfile = checkTestSyncProfile
}

// A saved profile takes effect before the first API request. Fail closed if a
// fixture would start a LAN listener or use Syncthing's discovery defaults.
func checkTestSyncProfile(profile string, port int) error {
	data, err := os.ReadFile(filepath.Join(profile, "config.xml"))
	if err != nil {
		return err
	}
	var config struct {
		Listen []string `xml:"options>listenAddress"`
		Local  string   `xml:"options>localAnnounceEnabled"`
		Global string   `xml:"options>globalAnnounceEnabled"`
		Relays string   `xml:"options>relaysEnabled"`
		NAT    string   `xml:"options>natEnabled"`
	}
	if err := xml.Unmarshal(data, &config); err != nil {
		return err
	}
	want := fmt.Sprintf("tcp://127.0.0.1:%d", port)
	if !slices.Equal(config.Listen, []string{want}) || config.Local != "false" ||
		config.Global != "false" || config.Relays != "false" || config.NAT != "false" {
		return fmt.Errorf("test Syncthing must listen only on %s with discovery, relays and NAT disabled", want)
	}
	return nil
}

func TestSyncNetworkStaysOnLoopback(t *testing.T) {
	if syncNetwork.host != "127.0.0.1" || syncNetwork.checkProfile == nil {
		t.Fatal("test port probes and engine startup must stay on loopback")
	}
	const port = 22007
	engine := &syncEngine{syncPort: port}
	profile := t.TempDir()
	if _, err := engine.prepareProfile(profile, 50123); err != nil {
		t.Fatal(err)
	}
	if err := syncNetwork.checkProfile(profile, port); err != nil {
		t.Fatal(err)
	}

	// Exercise the startup PATCH without opening a socket or running Syncthing.
	var patched []string
	session := scriptedEngine(func(endpoint string, r *http.Request) any {
		switch endpoint {
		case "system/version":
			return map[string]string{"version": "v2.0.0"}
		case "config/options":
			var options struct{ ListenAddresses []string }
			if r.Method != http.MethodPatch || json.NewDecoder(r.Body).Decode(&options) != nil {
				t.Fatal("expected a listen address patch")
			}
			patched = options.ListenAddresses
		}
		return nil
	}).session()
	session.port, session.deviceID = port, testDeviceID("A")
	if _, err := session.waitUntilReady(); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(patched, []string{"tcp://127.0.0.1:22007"}) {
		t.Fatalf("listen addresses after startup: %v", patched)
	}
}

func TestSyncNetworkRejectsLANProfiles(t *testing.T) {
	profile := t.TempDir()
	config := fmt.Sprintf(xmlConfig, "tcp://127.0.0.1:22007")
	for _, unsafe := range []string{
		strings.Replace(config, "127.0.0.1", "0.0.0.0", 1),
		strings.Replace(config, "</options>", "<listenAddress>default</listenAddress></options>", 1),
		strings.Replace(config, "<localAnnounceEnabled>false</localAnnounceEnabled>", "", 1),
		strings.Replace(config, "<localAnnounceEnabled>false", "<localAnnounceEnabled>true", 1),
	} {
		putFixture(t, filepath.Join(profile, "config.xml"), unsafe)
		if err := checkTestSyncProfile(profile, 22007); err == nil {
			t.Error("accepted a profile with LAN listeners")
		}
	}
}
