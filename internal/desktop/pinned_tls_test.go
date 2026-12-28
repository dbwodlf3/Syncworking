package desktop

import (
	"encoding/pem"
	"encoding/xml"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"golang.org/x/crypto/bcrypt"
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

// The engine takes the control key and nothing else.
func TestControlAsksForALogin(t *testing.T) {
	const before = `<configuration version="52">
    <folder id="gui" path="C:\Projects\Team &amp; more"><user>not this one</user></folder>
    <!-- <gui></gui> -->
    `
	const after = `
    <ldap></ldap>
    <options><listenAddress>tcp://0.0.0.0:22007</listenAddress></options>
</configuration>
`
	const released = `<gui enabled="true" tls="true" sendBasicAuthPrompt="false">
        <address>127.0.0.1:50123</address>
        <metricsWithoutAuth>false</metricsWithoutAuth>
        <apikey>earlier-key</apikey>
        <theme>default</theme>
    </gui>`
	const own = `<gui enabled="true" tls="true"><user>somebody</user><password>$2a$10$own</password></gui>`
	const ldap = `<gui enabled="true" tls="true"><authMode>ldap</authMode></gui>`
	earlier := strings.Repeat("ab", 32) // The first version wrote no line end.
	engine := &syncEngine{syncPort: 22001}
	for _, tc := range []struct {
		name, saved string
		changes     bool
	}{
		{name: "new profile", changes: true},
		{"earlier version", before + released + after, true},
		{"only a name", before + strings.Replace(own, "$2a$10$own", "", 1) + after, true},
		{"no section", before + after, true},
		{"own login", before + own + after, false},
		{"own login through LDAP", before + ldap + after, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			profile := t.TempDir()
			file := filepath.Join(profile, "config.xml")
			if tc.saved != "" {
				putFixture(t, file, tc.saved)
				putFixture(t, filepath.Join(profile, "control-key"), earlier)
			}
			key, err := engine.prepareProfile(profile, 50456)
			if err != nil {
				t.Fatal(err)
			}
			if (key != earlier) != tc.changes {
				t.Errorf("the key %s does not follow the login", key)
			}
			prepared, err := os.ReadFile(file)
			if err != nil {
				t.Fatal(err)
			}
			if !tc.changes {
				if string(prepared) != tc.saved {
					t.Fatalf("changed a profile that asks for a login:\n%s", prepared)
				}
				return
			}
			var config struct {
				GUI []struct {
					TLS      bool   `xml:"tls,attr"`
					Address  string `xml:"address"`
					User     string `xml:"user"`
					Password string `xml:"password"`
					Key      string `xml:"apikey"`
				} `xml:"gui"`
				Listen string `xml:"options>listenAddress"`
			}
			if err := xml.Unmarshal(prepared, &config); err != nil || len(config.GUI) != 1 || config.Listen == "" {
				t.Fatalf("%v:\n%s", err, prepared)
			}
			control := config.GUI[0]
			if _, err := bcrypt.Cost([]byte(control.Password)); err != nil || control.User == "" || control.Key != key || !control.TLS || control.Address != "127.0.0.1:50456" {
				t.Errorf("%+v, %v", control, err)
			}
			others, section, _ := strings.Cut(string(prepared), "<gui enabled")
			_, rest, _ := strings.Cut(section, "</gui>")
			if tc.saved != "" && others+rest != before+after {
				t.Errorf("changed other settings:\n%s", prepared)
			}
			if again, err := engine.prepareProfile(profile, 50789); err != nil || again != key {
				t.Fatal(again, err)
			}
			if later, err := os.ReadFile(file); err != nil || string(later) != string(prepared) {
				t.Errorf("changed the login at the next start: %v\n%s", err, later)
			}
		})
	}
	profile := t.TempDir()
	file := filepath.Join(profile, "config.xml")
	putFixture(t, file, before)
	if _, err := engine.prepareProfile(profile, 50456); err == nil {
		t.Error("started an engine whose settings it cannot read")
	}
	if kept, err := os.ReadFile(file); err != nil || string(kept) != before {
		t.Errorf("overwrote damaged settings: %v\n%s", err, kept)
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
	for _, writer := range []string{"the app", "the engine"} { // The engine has saved the settings after its first start.
		data, err := os.ReadFile(config)
		if err != nil {
			t.Fatal(err)
		}
		legacy := strings.Replace(string(data), `tls="true"`, `tls="false"`, 1)
		before, login, found := strings.Cut(legacy, "<user>")
		_, after, _ := strings.Cut(login, "</password>")
		if !found || after == "" {
			t.Fatalf("no login in the settings by %s", writer)
		}
		putFixture(t, config, before+after)
		status, err := app.startEngine(id, id, "host", binary, nil)
		if err != nil {
			t.Fatal(err)
		}
		session := app.engine.active
		if !status.Running || !strings.HasPrefix(session.url, "https://") || session.key == key {
			t.Fatalf("settings by %s: failed to reconnect with a new key over HTTPS", writer)
		}
		if err := session.api(http.MethodGet, "system/ping", nil, nil); err != nil {
			t.Errorf("settings by %s: %v", writer, err)
		}
		var options struct{ ListenAddresses []string }
		if err := session.api(http.MethodGet, "config/options", nil, &options); err != nil {
			t.Fatal(err)
		}
		if len(options.ListenAddresses) != 1 || options.ListenAddresses[0] != syncListenAddress(session.port) {
			t.Errorf("settings by %s: unexpected test listeners %v", writer, options.ListenAddresses)
		}
		checkStranger(t, session, "")
		checkStranger(t, session, key)
		app.engine.stop()
		key = session.key
	}
}

// checkStranger expects that the engine refuses whoever does not have its key.
func checkStranger(t *testing.T, session *syncSession, key string) {
	t.Helper()
	send := func(method, path, body string, cookies []*http.Cookie) *http.Response {
		request, err := http.NewRequest(method, session.url+path, strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		request.Header.Set("X-API-Key", key)
		for _, cookie := range cookies {
			request.AddCookie(cookie)
			request.Header.Set("X-"+cookie.Name, cookie.Value)
		}
		response, err := session.client.Do(request)
		if err != nil {
			t.Fatal(err)
		}
		_ = response.Body.Close()
		return response
	}
	page := send(http.MethodGet, "/", "", nil)
	if page.StatusCode != http.StatusOK || len(page.Cookies()) == 0 {
		t.Fatalf("the page of the engine: %s, %v", page.Status, page.Cookies())
	}
	for _, request := range [][3]string{
		{http.MethodGet, "/rest/config"}, {http.MethodGet, "/rest/system/status"}, {http.MethodPost, "/rest/system/shutdown"},
		{http.MethodPost, "/rest/noauth/auth/password", `{"username":"syncworking","password":"syncworking"}`},
	} {
		if response := send(request[0], request[1], request[2], page.Cookies()); response.StatusCode != http.StatusForbidden {
			t.Errorf("%s answers a stranger: %s", request[1], response.Status)
		}
	}
}
