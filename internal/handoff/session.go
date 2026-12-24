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

// ErrUnbound tells that a session's folder is not registered at its place any more.
var ErrUnbound error = &Rejection{FolderChanged, "the shared folder changed while processing the handoff"}

// Session binds a folder catalog to an agent's current working directory.
type Session struct {
	Catalog
	root, relative   string
	mu               *sync.Mutex
	deviceName       func() string
	stillBound       func() error
	LocalDeviceID    func() string
	ConnectedDevices func() (map[string]bool, error)
	// SharedPaths supplies the current data and metadata directories across
	// projects when rechecking a locally registered program.
	SharedPaths func() ([]string, error)
	// State is this installation's directory with the registered programs and the
	// private files of their runs. It is empty where no program runs.
	State string
	// Published optionally wakes the local file sync engine for a new record
	// or result directory. Both arguments are determined by the publisher.
	Published func(root, relative string)
}

// Bind shares the installation's writer lock with task updates. A long file read
// can outlive a registration, so each publish checks the binding again.
// stillBound returns ErrUnbound once the registration has ended, and any other
// error if this is unknown. A folder on a drive that is away stays bound.
func (c Catalog) Bind(root, relative string, mu *sync.Mutex, deviceName func() string, stillBound func() error) *Session {
	return &Session{Catalog: c, root: root, relative: relative, mu: mu, deviceName: deviceName, stillBound: stillBound}
}

func saveRecord[T any](s *Session, kind, id string, record storedRecord[T]) error {
	if err := s.stillBound(); err != nil {
		return err
	}
	return writeRecord(s, kind, id, record)
}

func writeRecord[T any](s *Session, kind, id string, record storedRecord[T]) error {
	data, err := json.Marshal(record)
	if err != nil {
		return err
	}
	if len(data) > manifest.MaxRecordBytes {
		return invalid("the handoff metadata exceeds 32 KiB; shorten paths or descriptions")
	}
	if err := manifest.WriteBytes(s.path(kind, id), data); err != nil {
		return err
	}
	if s.Published != nil {
		s.Published(s.directory, s.prefix(kind)+id+".json")
	}
	return nil
}

func textWithin(value string, limit int) bool {
	return strings.TrimSpace(value) != "" && len(value) <= limit
}

func (s *Session) Advertise(_ context.Context, in Advertise) (Worker, error) {
	return s.offer(in.WorkerKey, Worker{Agent: in.Agent, Capabilities: in.Capabilities, Tags: in.Tags, Available: in.Available})
}

func (s *Session) offer(key string, worker Worker) (Worker, error) {
	if !projects.ValidID(key) || !projects.ValidLabel(worker.Agent) || !textWithin(worker.Capabilities, 1024) {
		return Worker{}, invalid("provide a private worker key (32 lowercase hex), agent label and capabilities (up to 1024 bytes)")
	}
	tags, err := sortedTags(worker.Tags)
	if err != nil {
		return Worker{}, err
	}
	if s.LocalDeviceID != nil {
		worker.DeviceID = s.LocalDeviceID()
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	owner, err := manifest.WriterID(s.directory)
	if err != nil {
		return Worker{}, err
	}
	id := manifest.ScopedID("worker", s.folderID, key)
	record, found, err := readRecord[Worker](s.Catalog, "worker", id)
	if failure := listReadError(err); failure != nil {
		return Worker{}, failure
	}
	found = found && err == nil // A damaged offer is written again.
	if found && record.Owner != owner {
		return Worker{}, conflict("this worker belongs to another installation")
	}
	worker.ID, worker.Device, worker.UpdatedAt, worker.Tags = id, s.deviceName(), time.Now().UTC(), tags
	// Piggyback resource samples on the offer heartbeat. A change to an
	// execution slot or the first resource measurements is published immediately.
	old := record.Value
	newMetrics := worker.Resources != nil && (old.Resources == nil ||
		(worker.Resources.CPUIdlePercent != nil && old.Resources.CPUIdlePercent == nil) ||
		(worker.Resources.AvailableMemoryMiB != nil && old.Resources.AvailableMemoryMiB == nil))
	if found && worker.Service != "" && old.Service == worker.Service && old.Agent == worker.Agent && old.Device == worker.Device && old.DeviceID == worker.DeviceID &&
		old.Capabilities == worker.Capabilities && slices.Equal(old.Tags, tags) && old.Available == worker.Available && old.ExecutionSlot == worker.ExecutionSlot && !newMetrics &&
		old.UpdatedAt.After(worker.UpdatedAt.Add(-offerLifetime/3)) && !old.UpdatedAt.After(worker.UpdatedAt) {
		return record.Value, nil
	}
	// The caller has just found the folder. Another look for each of its offers
	// would read all projects of this PC every time.
	return worker, writeRecord(s, "worker", id, storedRecord[Worker]{Owner: owner, Value: worker})
}
