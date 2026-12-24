package handoff

import (
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"path"
	"strconv"
	"time"

	"github.com/dbwodlf3/Syncworking/internal/manifest"
	"github.com/dbwodlf3/Syncworking/internal/projects"
)

type OpenApp struct {
	SessionKey   string            `json:"session_key" jsonschema:"New private random 32-character lowercase hex key. Retain for subsequent scripts and stop."`
	Service      string            `json:"service" jsonschema:"An app.<profile> advertised by list_workers."`
	WorkerID     string            `json:"worker_id,omitempty"`
	IfReady      bool              `json:"if_ready,omitempty" jsonschema:"Open a new session only while the remote worker is still reported ready."`
	MinResources *ResourceMinimums `json:"min_resources,omitempty" jsonschema:"Recheck the same CPU and RAM minimums used for discovery. Implies if_ready."`
	RequiredTags []string          `json:"required_tags,omitempty"`
	Agent        string            `json:"agent"`
	Title        string            `json:"title"`
	InputPaths   []string          `json:"input_paths" jsonschema:"One packed .blend for Blender, or the input files advertised by the actions profile."`
}

type AppScript struct {
	SessionKey string `json:"session_key"`
	After      uint64 `json:"after" jsonschema:"Last observed sequence. Zero follows the ready receipt. Retry an identical submission with the same after."`
	Script     string `json:"script" jsonschema:"One advertised command per line, with JSON literal arguments. Up to 32 commands and 4096 bytes."`
}

type AppLookup struct {
	ID       string  `json:"id"`
	Sequence *uint64 `json:"sequence,omitempty" jsonschema:"Earlier step to inspect. Omit for the current step."`
	Verify   bool    `json:"verify,omitempty" jsonschema:"Check returned files on this PC against their SHA-256 digests."`
}

type AppStop struct {
	SessionKey string `json:"session_key"`
}

// Only the holder of the session key can replace the control envelope. Its
// public key determines the session ID and its signature covers both peers.
type AppControl struct {
	PublicKey    string `json:"public_key"`
	WorkerPublic string `json:"worker_public"`
	Sequence     uint64 `json:"sequence"`
	Script       string `json:"script,omitempty"`
	Signature    []byte `json:"signature,omitempty"`
}

type AppResult struct {
	SessionID string    `json:"session_id"`
	Sequence  uint64    `json:"sequence"`
	Digest    string    `json:"script_sha256"`
	Status    string    `json:"status"`
	Log       string    `json:"log,omitempty"`
	Error     string    `json:"error,omitempty"`
	Line      int       `json:"line,omitempty"`
	Outputs   []File    `json:"outputs,omitempty"`
	Finished  time.Time `json:"finished_at"`
	Signature []byte    `json:"signature,omitempty"`
}

type AppState struct {
	ID           string        `json:"id"`
	Service      string        `json:"service"`
	Sequence     uint64        `json:"sequence"`
	State        string        `json:"state"`
	Code         string        `json:"code,omitempty" jsonschema:"Precise state of the session's report, for example cancelled.requester or timed-out.script."`
	Note         string        `json:"note,omitempty"`
	Result       *AppResult    `json:"result,omitempty"`
	Verification *Verification `json:"verification,omitempty"`
}

type AppStepSummary struct {
	Sequence uint64 `json:"sequence"`
	Status   string `json:"status"`
	Line     int    `json:"line,omitempty"`
	Error    string `json:"error,omitempty"`
}

func (s Catalog) appID(key string) string {
	return manifest.ScopedID("app-session", s.folderID, appPublic(s.folderID, key))
}

func (s Catalog) stepID(id string, sequence uint64) string {
	return manifest.ScopedID("app-step-"+strconv.FormatUint(sequence, 10), s.folderID, id)
}

func signAppValue(folder, secret string, value any) ([]byte, error) {
	data, err := json.Marshal(value)
	if err != nil {
		return nil, err
	}
	return ed25519.Sign(appPrivate(folder, secret), data), nil
}

func authenticAppValue(pub string, sig []byte, value any) bool {
	data, err := json.Marshal(value)
	return err == nil && checkSignature(pub, sig, data)
}

func checkSignature(pub string, sig, data []byte) bool {
	key, err := hex.DecodeString(pub)
	return err == nil && len(key) == ed25519.PublicKeySize && ed25519.Verify(key, data, sig)
}

func signAppRequest(r *storedRecord[Job], folder, secret string) error {
	r.Value.App.Signature = nil
	sig, err := signAppValue(folder, secret, r)
	r.Value.App.Signature = sig
	return err
}

func (s Catalog) validAppRequest(r storedRecord[Job]) bool {
	if r.Value.App == nil {
		return false
	}
	control := *r.Value.App
	r.Value.App = &control
	sig := control.Signature
	control.Signature = nil
	return len(control.Script) <= 4096 && r.Value.ID == manifest.ScopedID("app-session", s.folderID, control.PublicKey) &&
		authenticAppValue(control.PublicKey, sig, r)
}

func scriptDigest(script string) string {
	sum := sha256.Sum256([]byte(script))
	return hex.EncodeToString(sum[:])
}

func (s *Session) writeAppResult(key string, d Detail, result AppResult) error {
	owner, err := manifest.WriterID(s.directory)
	if err != nil {
		return err
	}
	result.SessionID, result.Sequence = d.Request.ID, d.Request.App.Sequence
	result.Digest, result.Finished = scriptDigest(d.Request.App.Script), time.Now().UTC()
	result.Signature, err = signAppValue(s.folderID, key, result)
	if err != nil {
		return err
	}
	return saveRecord(s, "app-result", s.stepID(result.SessionID, result.Sequence), storedRecord[AppResult]{Owner: owner, Value: result})
}

func (s Catalog) appResult(job Job, seq uint64) (*AppResult, error) {
	step := s.stepID(job.ID, seq)
	rec, found, err := readRecord[AppResult](s, "app-result", step)
	if err != nil || !found {
		return nil, err
	}
	r := rec.Value
	sig := r.Signature
	r.Signature = nil
	if r.SessionID != job.ID || r.Sequence != seq || !validArtifactManifest(r.Outputs) ||
		(seq == job.App.Sequence && r.Digest != scriptDigest(job.App.Script)) || !authenticAppValue(job.App.WorkerPublic, sig, r) {
		return nil, errors.New("invalid app result signature or manifest")
	}
	for _, f := range r.Outputs {
		if path.Dir(f.Path) != "handoffs/"+step {
			return nil, errors.New("invalid app result path")
		}
	}
	return &r, nil
}

func (s *Session) OpenApp(ctx context.Context, in OpenApp) (AppState, error) {
	if !isAppService(in.Service) {
		return AppState{}, invalid("select an advertised app service")
	}
	job, err := s.Request(ctx, Request{RequestKey: in.SessionKey, WorkerID: in.WorkerID, Service: in.Service, RequiredTags: in.RequiredTags, IfReady: in.IfReady, MinResources: in.MinResources,
		Agent: in.Agent, Title: in.Title, Instructions: "Open an interactive app session.", Requirements: in.Service, InputPaths: in.InputPaths})
	if err != nil {
		return AppState{}, err
	}
	return s.GetApp(ctx, AppLookup{ID: job.ID})
}

func (s *Session) GetApp(ctx context.Context, in AppLookup) (AppState, error) {
	d, err := s.detail(in.ID)
	if err != nil {
		return AppState{}, err
	}
	c := d.Request.App
	if c == nil {
		return AppState{}, invalid("select an app session")
	}
	seq := c.Sequence
	if in.Sequence != nil {
		seq = *in.Sequence
		if seq > c.Sequence {
			return AppState{}, invalid("the requested step has not been submitted")
		}
	}
	state := AppState{ID: in.ID, Service: d.Request.Service, Sequence: c.Sequence, Code: d.Report.Code, Note: d.Report.Note}
	current, err := s.appResult(d.Request, c.Sequence)
	if err != nil {
		return state, err
	}
	state.Result = current
	if seq != c.Sequence {
		if state.Result, err = s.appResult(d.Request, seq); err != nil {
			return state, err
		}
	}
	stopping, err := s.stopPending(d.Request)
	if err != nil {
		return state, err
	}
	switch {
	case terminalReport(d.Report.Status):
		state.State = d.Report.Status
	case stopping:
		state.State = "stopping"
	case current != nil:
		state.State = "ready"
	case c.Sequence == 0:
		state.State = "opening"
	default:
		state.State = "running"
	}
	if in.Verify && state.Result != nil {
		state.Verification, err = s.verifyFiles(ctx, state.Result.Outputs)
	}
	return state, err
}

func (s *Session) advanceApp(in AppScript) (string, error) {
	if !projects.ValidID(in.SessionKey) || !textWithin(in.Script, 4096) {
		return "", invalid("provide a private app session key and a script up to 4096 bytes")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	id := s.appID(in.SessionKey)
	r, err := s.job(id)
	if err != nil {
		return "", err
	}
	owner, err := manifest.LocalWriterID(s.directory)
	if err != nil || owner != r.Owner {
		return "", conflict("only the originating installation can control this session")
	}
	d, err := s.jobDetail(id, r)
	if err != nil {
		return "", err
	}
	c := r.Value.App
	if c == nil {
		return "", invalid("select an app session")
	}
	if c.Sequence > 0 && in.After == c.Sequence-1 && c.Script == in.Script {
		return id, nil
	}
	stopping, err := s.stopPending(d.Request)
	if err != nil {
		return "", err
	}
	if stopping || terminalReport(d.Report.Status) || in.After != c.Sequence {
		return "", conflict("the app session stopped or advanced. Read its current state")
	}
	receipt, err := s.appResult(d.Request, c.Sequence)
	if err != nil {
		return "", err
	}
	if receipt == nil {
		return "", conflict("wait for the receiving app to return the current step")
	}
	c.Sequence++
	c.Script = in.Script
	if err := signAppRequest(&r, s.folderID, in.SessionKey); err != nil {
		return "", err
	}
	return id, saveRecord(s, "request", id, r)
}

func (s *Session) RunApp(ctx context.Context, in AppScript) (AppState, error) {
	id, err := s.advanceApp(in)
	if err != nil {
		return AppState{}, err
	}
	return s.GetApp(ctx, AppLookup{ID: id})
}
