package handoff

import (
	"context"
	"crypto/ed25519"
	"errors"
	"os"
	"path/filepath"

	"github.com/dbwodlf3/Syncworking/internal/atomicfile"
	"github.com/dbwodlf3/Syncworking/internal/manifest"
	"github.com/dbwodlf3/Syncworking/internal/projects"
)

// Only a one-session stop signature is kept beside the installation's private
// writer identity. The desktop can release the app without storing the agent key.
func (s Catalog) localStopPath(id string) string {
	return filepath.Join(filepath.Dir(s.directory), "app-stop-"+s.folderID+"."+id+".local.json")
}

func (s Catalog) stopMessage(id, owner string) []byte {
	return []byte("Syncworking stop app v1\x00" + s.folderID + "\x00" + id + "\x00" + owner)
}

func (s *Session) cacheStop(id, key string) error {
	owner, err := manifest.LocalWriterID(s.directory)
	if err != nil {
		return err
	}
	permit := storedRecord[[]byte]{Owner: owner, Value: ed25519.Sign(appPrivate(s.folderID, key), s.stopMessage(id, owner))}
	return atomicfile.WriteJSON(s.localStopPath(id), permit)
}

func (s Catalog) validStop(job Job, r storedRecord[[]byte]) bool {
	data := s.stopMessage(job.ID, r.Owner)
	return checkSignature(job.App.PublicKey, r.Value, data) || checkSignature(job.App.WorkerPublic, r.Value, data)
}

func (s Catalog) stopPending(job Job) (bool, error) {
	r, found, err := readRecord[[]byte](s, "app-stop", job.ID)
	return err == nil && found && s.validStop(job, r), err
}

func (s Catalog) CanStopApp(id string) bool {
	if !projects.ValidID(id) {
		return false
	}
	info, err := os.Lstat(s.localStopPath(id))
	return err == nil && info.Mode().IsRegular()
}

// StopLocalApp is used by the desktop on either participating installation.
func (s *Session) StopLocalApp(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	d, err := s.detail(id)
	if err != nil {
		return err
	}
	if d.Request.App == nil {
		return invalid("select an app session")
	}
	if terminalReport(d.Report.Status) {
		return nil
	}
	var permit storedRecord[[]byte]
	found, err := manifest.Read(s.localStopPath(id), &permit)
	if err != nil {
		return err
	}
	if !found || !s.validStop(d.Request, permit) {
		return conflict("this installation has no stop permission for the session")
	}
	return saveRecord(s, "app-stop", id, permit)
}

func (s *Session) StopApp(ctx context.Context, in AppStop) (AppState, error) {
	if !projects.ValidID(in.SessionKey) {
		return AppState{}, invalid("provide the private app session key")
	}
	id := s.appID(in.SessionKey)
	if err := s.StopLocalApp(id); err != nil {
		return AppState{}, err
	}
	return s.GetApp(ctx, AppLookup{ID: id})
}

var errAppStopped = errors.New("A participant stopped the app session.")
