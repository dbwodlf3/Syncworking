package agentapi

import (
	"crypto/rand"
	"crypto/x509"
	"encoding/pem"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestIdentitySurvivesAClockCorrection(t *testing.T) {
	for name, clock := range map[string]time.Time{"hours ahead": time.Now().Add(9 * time.Hour), "years ahead": time.Now().AddDate(2, 0, 0)} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			identity, err := newLocalIdentity(clock)
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(dir, "agent-api-identity.pem"), identity, 0600); err != nil {
				t.Fatal(err)
			}
			server, err := ServerTLS(dir)
			if err != nil {
				t.Fatal(err)
			}
			client, err := ClientTLS(dir)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := server.Certificates[0].Leaf.Verify(x509.VerifyOptions{DNSName: "127.0.0.1", Roots: client.RootCAs}); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestClientTrustsOnlyItsLocalIdentity(t *testing.T) {
	dir := t.TempDir()
	server, err := ServerTLS(dir)
	if err != nil {
		t.Fatal(err)
	}
	client, err := ClientTLS(dir)
	if err != nil {
		t.Fatal(err)
	}
	options := x509.VerifyOptions{DNSName: "127.0.0.1", Roots: client.RootCAs}
	if _, err := server.Certificates[0].Leaf.Verify(options); err != nil {
		t.Fatal(err)
	}
	other, err := ServerTLS(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := other.Certificates[0].Leaf.Verify(options); err == nil {
		t.Fatal("trusted a different installation")
	}
	restarted, err := ServerTLS(dir)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := restarted.Certificates[0].Leaf.Verify(options); err != nil {
		t.Fatal("lost trust on restart", err)
	}
	pin := filepath.Join(dir, CertificateFile)
	public, err := os.ReadFile(pin)
	if err != nil {
		t.Fatal(err)
	}
	extra := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: other.Certificates[0].Certificate[0]})
	certificate := func(isCA bool, host string) []byte {
		t.Helper()
		leaf := *server.Certificates[0].Leaf
		leaf.IsCA = isCA
		leaf.IPAddresses = []net.IP{net.ParseIP(host)}
		der, err := x509.CreateCertificate(rand.Reader, &leaf, &leaf, leaf.PublicKey, server.Certificates[0].PrivateKey)
		if err != nil {
			t.Fatal(err)
		}
		return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	}
	for name, contents := range map[string][]byte{
		"extra certificate": append(public, extra...),
		"authority":         certificate(true, "127.0.0.1"),
		"other host":        certificate(false, "192.0.2.1"),
	} {
		t.Run(name, func(t *testing.T) {
			if err := os.WriteFile(pin, contents, 0600); err != nil {
				t.Fatal(err)
			}
			if _, err := ClientTLS(dir); err == nil {
				t.Fatal("accepted invalid local API trust configuration")
			}
		})
	}
}
