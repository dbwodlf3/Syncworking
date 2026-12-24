package desktop

import (
	"encoding/pem"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
)

func TestSyncthingControlAuthenticatesProfile(t *testing.T) {
	var requests atomic.Int32
	const key = "local-test-key"
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		if r.Header.Get("X-API-Key") != key {
			t.Error("missing test credential")
		}
		if r.URL.Path == "/rest/redirect" {
			http.Redirect(w, r, "/rest/unexpected", http.StatusTemporaryRedirect)
		}
	}))
	defer server.Close()
	dir := t.TempDir()
	client := syncthingClient(dir)
	defer client.CloseIdleConnections()
	s := &syncSession{key: key, url: server.URL, client: client}
	pin := func(der []byte) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, "https-cert.pem"), pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), 0600); err != nil {
			t.Fatal(err)
		}
	}
	checkRejected := func() {
		t.Helper()
		before := requests.Load()
		if err := s.api(http.MethodGet, "system/ping", nil, nil); err == nil || requests.Load() != before {
			t.Fatal("sent an API request without authenticating the profile", err)
		}
	}
	checkRejected()
	s.url = strings.Replace(server.URL, "https:", "http:", 1)
	checkRejected()
	s.url = server.URL
	other, _, err := createCertificate()
	if err != nil {
		t.Fatal(err)
	}
	pin(other.Certificate[0])
	checkRejected()
	pin(server.Certificate().Raw)
	if err := s.api(http.MethodGet, "system/ping", nil, nil); err != nil || requests.Load() != 1 {
		t.Fatal("valid profile certificate", err)
	}
	if err := s.api(http.MethodGet, "redirect", nil, nil); err == nil || requests.Load() != 2 {
		t.Fatal("followed a redirect", err)
	}
	client.CloseIdleConnections()
	pin(other.Certificate[0])
	checkRejected()
	pin(server.Certificate().Raw)
	if err := s.api(http.MethodGet, "system/ping", nil, nil); err != nil || requests.Load() != 3 {
		t.Fatal("could not reconnect with the current profile certificate", err)
	}
}

func TestLegacySyncthingControl(t *testing.T) {
	binary := os.Getenv("SYNCWORKING_TEST_SYNCTHING")
	if binary == "" {
		t.Skip("set SYNCWORKING_TEST_SYNCTHING to test an existing profile")
	}
	app := testApp(t, "host", &Desktop{library: t.TempDir()})
	const id = "abababababababababababababababab"
	profile := projectProfilePath(app.engine.root, "host", id)
	port, err := freePort("127.0.0.1", 0)
	if err != nil {
		t.Fatal(err)
	}
	key, err := app.engine.prepareProfile(profile, port)
	if err != nil {
		t.Fatal(err)
	}
	config := filepath.Join(profile, "config.xml")
	data, err := os.ReadFile(config)
	if err != nil {
		t.Fatal(err)
	}
	legacy := strings.Replace(string(data), `tls="true"`, `tls="false"`, 1)
	if err := os.WriteFile(config, []byte(legacy), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(profile, "control-key"), []byte(key), 0600); err != nil {
		t.Fatal(err)
	}
	status, err := app.startEngine(id, id, "host", binary, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !status.Running || !strings.HasPrefix(app.engine.active.url, "https://") || app.engine.active.key != key {
		t.Fatal("existing profile failed to reconnect with its original key over HTTPS")
	}
}
