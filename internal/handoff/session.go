package handoff

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/dbwodlf3/Syncworking/internal/manifest"
	"github.com/dbwodlf3/Syncworking/internal/projects"
)

type RejectionKind int

const (
	Invalid RejectionKind = iota
	Conflict
	Missing
	FolderChanged
)

// Rejection describes a failure the local API can report to the caller.
type Rejection struct {
	Kind    RejectionKind
	Message string
}

func (e *Rejection) Error() string { return e.Message }

func invalid(message string) error  { return &Rejection{Invalid, message} }
func conflict(message string) error { return &Rejection{Conflict, message} }

// Session binds a folder catalog to an agent's current working directory.
type Session struct {
	Catalog
	root, relative string
	mu             *sync.Mutex
	deviceName     func() string
	stillBound     func() bool
}

// Bind shares the installation's writer lock with task updates. A long file read
// can outlive a registration, so each publish checks the binding again.
func (c Catalog) Bind(root, relative string, mu *sync.Mutex, deviceName func() string, stillBound func() bool) *Session {
	return &Session{Catalog: c, root: root, relative: relative, mu: mu, deviceName: deviceName, stillBound: stillBound}
}

func saveRecord[T any](s *Session, kind, id string, record storedRecord[T]) error {
	if !s.stillBound() {
		return &Rejection{FolderChanged, "the shared folder changed while processing the handoff"}
	}
	data, err := json.Marshal(record)
	if err != nil {
		return err
	}
	if len(data) > manifest.MaxRecordBytes {
		return invalid("the handoff metadata exceeds 32 KiB; shorten paths or descriptions")
	}
	return manifest.WriteBytes(s.path(kind, id), data)
}

func textWithin(value string, limit int) bool {
	return strings.TrimSpace(value) != "" && len(value) <= limit
}

func (s *Session) Advertise(_ context.Context, in Advertise) (Worker, error) {
	return s.offer(in, "")
}

func (s *Session) offer(in Advertise, service string) (Worker, error) {
	var worker Worker
	if !projects.ValidID(in.WorkerKey) || !projects.ValidLabel(in.Agent) || !textWithin(in.Capabilities, 1024) {
		return worker, invalid("provide a private worker key (32 lowercase hex), agent label and capabilities (up to 1024 bytes)")
	}
	tags, err := sortedTags(in.Tags)
	if err != nil {
		return worker, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	owner, err := manifest.WriterID(s.directory)
	if err != nil {
		return worker, err
	}
	id := manifest.ScopedID("worker", s.folderID, in.WorkerKey)
	record, found, err := readRecord[Worker](s.Catalog, "worker", id)
	if err != nil {
		return worker, err
	}
	if found && record.Owner != owner {
		return worker, conflict("this worker belongs to another installation")
	}
	worker = Worker{ID: id, Agent: in.Agent, Device: s.deviceName(), Capabilities: in.Capabilities, Available: in.Available, UpdatedAt: time.Now().UTC(), Service: service, Tags: tags}
	if found && service != "" && record.Value.Service == service && record.Value.Agent == worker.Agent && record.Value.Device == worker.Device &&
		record.Value.Capabilities == worker.Capabilities && slices.Equal(record.Value.Tags, tags) && record.Value.Available == in.Available &&
		record.Value.UpdatedAt.After(worker.UpdatedAt.Add(-offerLifetime/3)) && !record.Value.UpdatedAt.After(worker.UpdatedAt) {
		return record.Value, nil
	}
	return worker, saveRecord(s, "worker", id, storedRecord[Worker]{Owner: owner, Value: worker})
}
