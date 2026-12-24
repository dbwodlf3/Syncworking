package desktop

import (
	"bytes"
	"crypto"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/base32"
	"encoding/json"
	"encoding/pem"
	"errors"
	"os"
	"path/filepath"
	"strings"
)

type activityBatch struct {
	ProjectContributor
	deviceSignature
}

type deviceSignature struct {
	Certificate []byte `json:",omitempty"`
	Signature   []byte `json:",omitempty"`
}

// Limit the number of decoded objects as well as the bytes read from a peer.
func (b *activityBatch) UnmarshalJSON(data []byte) error {
	var wire struct {
		DeviceID, Name         string
		Files                  json.RawMessage
		Certificate, Signature []byte
	}
	if err := json.Unmarshal(data, &wire); err != nil {
		return err
	}
	reader := json.NewDecoder(bytes.NewReader(wire.Files))
	if token, err := reader.Token(); err != nil || token != json.Delim('[') {
		return errors.New("invalid activity file list")
	}
	*b = activityBatch{ProjectContributor: ProjectContributor{DeviceID: wire.DeviceID, Name: wire.Name}, deviceSignature: deviceSignature{wire.Certificate, wire.Signature}}
	for reader.More() {
		if len(b.Files) == activityBatchSize {
			return errors.New("activity batch exceeds record limit")
		}
		var f ActivityFile
		if err := reader.Decode(&f); err != nil {
			return err
		}
		b.Files = append(b.Files, f)
	}
	_, err := reader.Token()
	return err
}

// A Syncthing device ID encodes the SHA-256 fingerprint of its DER
// certificate, with a base32 check digit after each 13 fingerprint digits.
func activityDeviceID(cert []byte) string {
	const alphabet = "ABCDEFGHIJKLMNOPQRSTUVWXYZ234567"
	hash := sha256.Sum256(cert)
	digits := base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(hash[:])
	var groups []string
	for start := 0; start < len(digits); start += 13 {
		block := digits[start : start+13]
		sum := 0
		for i := range block {
			value := strings.IndexByte(alphabet, block[i]) * (1 + i%2)
			sum += value/32 + value%32
		}
		groups = append(groups, block[:7], block[7:]+string(alphabet[(32-sum%32)%32]))
	}
	return strings.Join(groups, "-")
}

// profileDeviceID lets the page tell what came from this PC while its engine is
// stopped. A project that never ran has no ID yet.
func profileDeviceID(profile string) string {
	data, _ := os.ReadFile(filepath.Join(profile, "cert.pem"))
	block, _ := pem.Decode(data)
	if block == nil {
		return ""
	}
	return activityDeviceID(block.Bytes)
}

func (b *activityBatch) signingBytes(project, filename string) ([]byte, error) {
	return json.Marshal(struct {
		Domain, Project, Filename string
		Batch                     ProjectContributor
	}{"Syncworking file activity v1", project, filename, b.ProjectContributor})
}

func activitySigningAlgorithm(key any) (crypto.Hash, x509.SignatureAlgorithm) {
	switch key.(type) {
	case *ecdsa.PublicKey:
		return crypto.SHA256, x509.ECDSAWithSHA256
	case *rsa.PublicKey:
		return crypto.SHA256, x509.SHA256WithRSA
	case ed25519.PublicKey:
		return 0, x509.PureEd25519
	default:
		return 0, x509.UnknownSignatureAlgorithm
	}
}

func (b *activityBatch) sign(profile, project, filename string) error {
	data, err := b.signingBytes(project, filename)
	if err != nil {
		return err
	}
	return b.deviceSignature.sign(profile, b.DeviceID, data)
}

func (s *deviceSignature) sign(profile, deviceID string, data []byte) error {
	identity, err := tls.LoadX509KeyPair(filepath.Join(profile, "cert.pem"), filepath.Join(profile, "key.pem"))
	if err != nil {
		return err
	}
	key, ok := identity.PrivateKey.(crypto.Signer)
	if !ok || activityDeviceID(identity.Certificate[0]) != deviceID {
		return errors.New("signer does not match the Syncthing device")
	}
	hash, algorithm := activitySigningAlgorithm(key.Public())
	if algorithm == x509.UnknownSignatureAlgorithm {
		return errors.New("unsupported device signing key")
	}
	if hash != 0 {
		sum := sha256.Sum256(data)
		data = sum[:]
	}
	s.Certificate = identity.Certificate[0]
	s.Signature, err = key.Sign(rand.Reader, data, hash)
	return err
}

// Legacy batches are explicitly unverified. An invalid signed batch is
// rejected. Historical verification binds a signature to a device fingerprint
// and does not depend on today's TLS certificate validity period.
func (b *activityBatch) verify(project, filename string) (verified, acceptable bool) {
	if b.Signature == nil && b.Certificate == nil {
		return false, true
	}
	data, err := b.signingBytes(project, filename)
	valid := err == nil && b.deviceSignature.verify(b.DeviceID, data)
	return valid, valid
}

func (s deviceSignature) verify(deviceID string, data []byte) bool {
	if len(s.Certificate) == 0 || len(s.Certificate) > 16<<10 || len(s.Signature) == 0 || len(s.Signature) > 1024 || activityDeviceID(s.Certificate) != deviceID {
		return false
	}
	cert, err := x509.ParseCertificate(s.Certificate)
	if err != nil {
		return false
	}
	_, algorithm := activitySigningAlgorithm(cert.PublicKey)
	return algorithm != x509.UnknownSignatureAlgorithm && cert.CheckSignature(algorithm, data, s.Signature) == nil
}
