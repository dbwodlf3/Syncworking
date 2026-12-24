package agentapi

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"errors"
	"math/big"
	"net"
	"os"
	"path/filepath"
	"time"

	"github.com/dbwodlf3/Syncworking/internal/atomicfile"
)

const CertificateFile = "agent-api-cert.pem"
const maxIdentityBytes = 64 << 10

// The private identity lives with the installation's credentials. Only the
// public certificate is needed by HTTP clients to authenticate this instance.
func ServerTLS(dir string) (*tls.Config, error) {
	path := filepath.Join(dir, "agent-api-identity.pem")
	data, err := atomicfile.ReadRegular(path, maxIdentityBytes)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	var identity tls.Certificate
	if err == nil {
		identity, err = tls.X509KeyPair(data, data)
		if err != nil {
			return nil, err
		}
		if identity.Leaf == nil {
			identity.Leaf, err = x509.ParseCertificate(identity.Certificate[0])
			if err != nil {
				return nil, err
			}
		}
	}
	if identity.Leaf == nil || time.Now().Before(identity.Leaf.NotBefore) || time.Until(identity.Leaf.NotAfter) < 24*time.Hour {
		cert, err := newLocalIdentity(time.Now())
		if err != nil {
			return nil, err
		}
		identity, err = tls.X509KeyPair(cert, cert)
		if err != nil {
			return nil, err
		}
		if err := atomicfile.Replace(path, dir, cert); err != nil {
			return nil, err
		}
	}
	public := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: identity.Certificate[0]})
	pin := filepath.Join(dir, CertificateFile)
	if previous, err := atomicfile.ReadRegular(pin, maxIdentityBytes); err != nil || !bytes.Equal(previous, public) {
		if err := atomicfile.Replace(pin, dir, public); err != nil {
			return nil, err
		}
	}
	return &tls.Config{Certificates: []tls.Certificate{identity}, MinVersion: tls.VersionTLS13}, nil
}

func newLocalIdentity(now time.Time) ([]byte, error) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, err
	}
	serial, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 128))
	if err != nil {
		return nil, err
	}
	// Clients trust this one certificate, not its dates. Allow for a clock that
	// is corrected after the first start.
	template := &x509.Certificate{
		SerialNumber: serial, Subject: pkix.Name{CommonName: "Syncworking local API"},
		NotBefore: now.AddDate(-1, 0, 0), NotAfter: now.AddDate(5, 0, 0),
		KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		IPAddresses: []net.IP{net.IPv4(127, 0, 0, 1)}, BasicConstraintsValid: true,
	}
	der, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	if err != nil {
		return nil, err
	}
	priv, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		return nil, err
	}
	return append(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}),
		pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: priv})...), nil
}

func ClientTLS(dir string) (*tls.Config, error) {
	data, err := atomicfile.ReadRegular(filepath.Join(dir, CertificateFile), maxIdentityBytes)
	if err != nil {
		return nil, err
	}
	data = bytes.TrimSpace(data)
	block, rest := pem.Decode(data)
	if block == nil || block.Type != "CERTIFICATE" || len(rest) != 0 ||
		!bytes.HasPrefix(data, []byte("-----BEGIN CERTIFICATE-----")) || bytes.Count(data, []byte("-----BEGIN ")) != 1 {
		return nil, errors.New("expected one local API certificate")
	}
	cert, err := x509.ParseCertificate(block.Bytes)
	if err != nil || !cert.BasicConstraintsValid || cert.IsCA || cert.VerifyHostname("127.0.0.1") != nil {
		return nil, errors.New("invalid local API certificate")
	}
	roots := x509.NewCertPool()
	roots.AddCert(cert)
	return &tls.Config{RootCAs: roots, MinVersion: tls.VersionTLS13}, nil
}
