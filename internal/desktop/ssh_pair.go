package desktop

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/dbwodlf3/Syncworking/internal/atomicfile"
	"github.com/dbwodlf3/Syncworking/internal/manifest"
	"golang.org/x/crypto/nacl/box"
	"golang.org/x/crypto/ssh"
)

// Only signed requests and encrypted replies are placed in the shared manifest.
// A profile and its private keys live in the requesting PC's private project state.
type sshPair struct {
	project, self, peer, manifest string
}

func (p sshPair) localDir() string {
	return filepath.Join(filepath.Dir(p.manifest), "ssh", p.peer)
}

type sshPairRequest struct {
	PublicKey string   `json:"publicKey"`
	ReplyTo   [32]byte `json:"replyTo"`
	Existing  bool     `json:"existing,omitempty"`
	Hints     []string `json:"hints,omitempty"`
}

type sshPairProfile struct {
	Identity   string
	Request    sshPairRequest
	Secret     [32]byte
	Identities map[string]string `json:",omitempty"`
}

type sshPairGrant struct {
	Registration string
	Request      string
	User         string
	HostKey      string
	Port         uint16
	Folders      map[string]string
	IdentityHint string `json:",omitempty"`
	Revoked      bool   `json:",omitempty"`
}

type sshPairMessage struct {
	Data []byte
	deviceSignature
}

func (p sshPair) messagePath(kind, from, to string) string {
	return filepath.Join(p.manifest, "ssh-"+kind+"-"+from+"-"+to+".json")
}

func (p sshPair) signedData(kind, from, to string, payload []byte) []byte {
	return append([]byte("Syncworking SSH pairing v1\x00"+p.project+"\x00"+kind+"\x00"+from+"\x00"+to+"\x00"), payload...)
}

func (p sshPair) publish(kind string, data []byte) error {
	path := p.messagePath(kind, p.self, p.peer)
	var previous sshPairMessage
	signed := p.signedData(kind, p.self, p.peer, data)
	if ok, err := manifest.Read(path, &previous); ok && err == nil && bytes.Equal(data, previous.Data) && previous.verify(p.self, signed) {
		return nil
	}
	message := sshPairMessage{Data: data}
	err := message.sign(filepath.Dir(p.manifest), p.self, signed)
	if err != nil {
		return err
	}
	body, err := json.Marshal(message)
	if err != nil {
		return err
	}
	if len(body) > manifest.MaxRecordBytes {
		return errors.New("SSH 연결 정보가 프로젝트 동기화 크기 제한을 초과했습니다")
	}
	return manifest.WriteBytes(path, body)
}

func (p sshPair) incoming(kind string) ([]byte, error) {
	var message sshPairMessage
	ok, err := manifest.Read(p.messagePath(kind, p.peer, p.self), &message)
	if !ok || err != nil {
		return nil, err
	}
	if !message.verify(p.peer, p.signedData(kind, p.peer, p.self, message.Data)) {
		return nil, errors.New("상대 기기의 SSH 페어링 서명을 확인할 수 없습니다")
	}
	return message.Data, nil
}

func publicSSHKey(data []byte) (string, error) {
	key, _, options, rest, err := ssh.ParseAuthorizedKey(data)
	if err != nil || len(options) != 0 || len(bytes.TrimSpace(rest)) != 0 {
		return "", errors.New("OpenSSH 공개키 파일 한 개를 선택하세요")
	}
	switch key.Type() {
	case ssh.KeyAlgoED25519, ssh.KeyAlgoRSA, ssh.KeyAlgoECDSA256, ssh.KeyAlgoECDSA384, ssh.KeyAlgoECDSA521:
		return strings.TrimSpace(string(ssh.MarshalAuthorizedKey(key))), nil
	}
	return "", errors.New("지원하지 않는 SSH 공개키 형식입니다")
}

func (r sshPairRequest) id() string {
	b, _ := json.Marshal(r)
	hash := sha256.Sum256(b)
	return base64.RawURLEncoding.EncodeToString(hash[:])
}

func (p sshPair) incomingRequest() (*sshPairRequest, error) {
	data, err := p.incoming("request")
	if data == nil || err != nil {
		return nil, err
	}
	var r sshPairRequest
	if json.Unmarshal(data, &r) != nil || r.ReplyTo == [32]byte{} || len(r.Hints) > 32 {
		return nil, errors.New("SSH 페어링 요청이 올바르지 않습니다")
	}
	key, err := publicSSHKey([]byte(r.PublicKey))
	if err != nil || key != r.PublicKey {
		return nil, errors.New("SSH 페어링 공개키가 올바르지 않습니다")
	}
	for _, hint := range r.Hints {
		if b, err := base64.StdEncoding.DecodeString(hint); err != nil || len(b) != sha256.Size {
			return nil, errors.New("SSH 키 식별자가 올바르지 않습니다")
		}
	}
	return &r, nil
}

func (p sshPair) profile() (*sshPairProfile, error) {
	var profile sshPairProfile
	ok, err := manifest.Read(filepath.Join(p.localDir(), "profile.json"), &profile)
	if !ok || err != nil {
		return nil, err
	}
	return &profile, nil
}

func (p sshPair) request(identity string, renew bool, candidates map[string]string) error {
	dir := p.localDir()
	// A damaged profile counts as missing, because only a new request replaces it.
	stored, found, err := manifest.ReadIntact[sshPairProfile](filepath.Join(dir, "profile.json"))
	if err != nil {
		return err
	}
	profile := &stored
	if !found || renew {
		if err := os.MkdirAll(dir, 0700); err != nil {
			return err
		}
		if identity == "" && found {
			if _, err := sshIdentityFile(profile.Identity+".pub", nil); err == nil {
				identity = profile.Identity // The person chose this key and still has it.
			}
		}
		var public string
		chosen := identity != ""
		if chosen {
			var data []byte
			data, err = atomicfile.ReadRegular(identity+".pub", 8192)
			if err == nil {
				public, err = publicSSHKey(data)
			}
		} else {
			identity = filepath.Join(dir, "identity")
			public, err = dedicatedSSHKey(identity)
		}
		if err != nil {
			return err
		}
		reply, secret, err := box.GenerateKey(rand.Reader)
		if err != nil {
			return err
		}
		r := sshPairRequest{PublicKey: public, ReplyTo: *reply, Existing: chosen}
		identities := map[string]string{}
		if !r.Existing {
			for fingerprint, path := range candidates {
				hint := r.keyHint(fingerprint)
				r.Hints = append(r.Hints, hint)
				identities[hint] = path
			}
			slices.Sort(r.Hints)
		}
		profile = &sshPairProfile{Identity: identity, Request: r, Secret: *secret, Identities: identities}
		if err := atomicfile.WriteJSON(filepath.Join(dir, "profile.json"), profile); err != nil {
			return err
		}
	}
	data, err := json.Marshal(profile.Request)
	if err != nil {
		return err
	}
	return p.publish("request", data)
}

// The recipient can match an existing authorized key without learning local
// filenames or a reusable fingerprint inventory. Each request has a fresh salt.
func (r sshPairRequest) keyHint(fingerprint string) string {
	hash := sha256.New()
	hash.Write(r.ReplyTo[:])
	hash.Write([]byte(fingerprint))
	return base64.StdEncoding.EncodeToString(hash.Sum(nil))
}

func dedicatedSSHKey(name string) (string, error) {
	private, err := atomicfile.ReadRegular(name, 8192)
	if errors.Is(err, os.ErrNotExist) {
		_, key, err := ed25519.GenerateKey(rand.Reader)
		if err != nil {
			return "", err
		}
		block, err := ssh.MarshalPrivateKey(key, "Syncworking")
		if err != nil {
			return "", err
		}
		private = pem.EncodeToMemory(block)
		if err := atomicfile.CreatePrivate(name, private); errors.Is(err, os.ErrExist) {
			private, err = atomicfile.ReadRegular(name, 8192)
			if err != nil {
				return "", err
			}
		} else if err != nil {
			return "", err
		}
	} else if err != nil {
		return "", err
	}
	signer, err := ssh.ParsePrivateKey(private)
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(string(ssh.MarshalAuthorizedKey(signer.PublicKey()))), nil
}

func (p sshPair) grant(r sshPairRequest, g sshPairGrant) error {
	g.Request = r.id()
	data, err := json.Marshal(g)
	if err != nil {
		return err
	}
	ciphertext, err := box.SealAnonymous(nil, data, &r.ReplyTo, rand.Reader)
	if err != nil {
		return err
	}
	return p.publish("approval", ciphertext)
}

func (p sshPair) approved(profile *sshPairProfile) (*sshPairGrant, error) {
	data, err := p.incoming("approval")
	if data == nil || err != nil {
		return nil, err
	}
	cleartext, ok := box.OpenAnonymous(nil, data, &profile.Request.ReplyTo, &profile.Secret)
	if !ok {
		// An older approval can still be in transit after choosing a new identity.
		return nil, nil
	}
	var g sshPairGrant
	if err := json.Unmarshal(cleartext, &g); err != nil {
		return nil, err
	}
	if g.Request != profile.Request.id() {
		return nil, nil
	}
	if g.Revoked {
		if err := atomicfile.WriteJSON(filepath.Join(p.localDir(), "revoked.json"), g.Request); err != nil {
			return nil, err
		}
		return nil, errSSHPairRevoked
	}
	var revoked string
	if _, err := manifest.Read(filepath.Join(p.localDir(), "revoked.json"), &revoked); err != nil {
		return nil, err
	}
	if revoked == g.Request {
		return nil, errSSHPairRevoked
	}
	key, err := publicSSHKey([]byte(g.HostKey))
	if err != nil || key != g.HostKey || g.Port == 0 || g.User == "" || !validSSHLogin(g.User) {
		return nil, errors.New("상대 PC의 SSH 승인 정보를 확인하세요")
	}
	return &g, nil
}
