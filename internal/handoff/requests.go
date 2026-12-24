package handoff

import (
	"context"
	"slices"
	"time"

	"github.com/dbwodlf3/Syncworking/internal/manifest"
	"github.com/dbwodlf3/Syncworking/internal/projects"
)

// Prepare the immutable request envelope, or recover the original on retry.
// The caller holds the writer lock until it has finished inspecting or saving it.
func (s *Session) prepareRequest(ctx context.Context, id string, in Request, inputs, outputs []string, connected map[string]bool) (storedRecord[Job], bool, error) {
	record, found, err := readRecord[Job](s.Catalog, "request", id)
	if err != nil {
		return record, false, err
	}
	owner, err := manifest.WriterID(s.directory)
	if err != nil {
		return record, false, err
	}
	if found {
		job := record.Value
		if isAppService(in.Service) && !s.validAppRequest(record) {
			return record, false, conflict("invalid app session signature")
		}
		if record.Owner != owner || job.ID != id || (in.WorkerID != "" && job.WorkerID != in.WorkerID) || job.Agent != in.Agent || job.Title != in.Title ||
			job.Service != in.Service || !slices.Equal(job.RequiredTags, in.RequiredTags) || !sameSize(job.ExpectedPNG, in.ExpectedPNG) ||
			job.Requirements != in.Requirements || job.Instructions != in.Instructions || !slices.Equal(fileNames(job.Inputs), inputs) || (!isProgramService(in.Service) && !slices.Equal(job.OutputPaths, outputs)) {
			return record, false, conflict("this private key already belongs to another request")
		}
		return record, true, nil
	}
	worker, err := s.selectWorker(ctx, in, owner, connected)
	if err != nil {
		return record, false, err
	}
	if isProgramService(in.Service) {
		outputs = worker.Value.Files.outputPaths(id)
	}
	record.Owner, record.Target = owner, worker.Owner
	record.Value = Job{
		ID: id, WorkerID: worker.Value.ID, WorkerAgent: worker.Value.Agent, WorkerDevice: worker.Value.Device,
		Service: in.Service, RequiredTags: in.RequiredTags, ExpectedPNG: in.ExpectedPNG,
		Agent: in.Agent, Device: s.deviceName(), Title: in.Title, Instructions: in.Instructions, Requirements: in.Requirements,
		OutputPaths: outputs, CreatedAt: time.Now().UTC(),
	}
	if isAppService(in.Service) {
		record.Value.App = &AppControl{PublicKey: appPublic(s.folderID, in.RequestKey), WorkerPublic: worker.Value.App.PublicKey}
	}
	return record, false, nil
}

func (s *Session) Request(ctx context.Context, in Request) (Job, error) {
	var job Job
	if !in.MinResources.Valid() {
		return job, invalid("minimum idle CPU must be between 0 and 100 percent")
	}
	in.IfReady = in.IfReady || in.MinResources != nil
	if !projects.ValidID(in.RequestKey) || (in.WorkerID != "" && !projects.ValidID(in.WorkerID)) || !projects.ValidLabel(in.Agent) || !projects.ValidLabel(in.Title) ||
		!textWithin(in.Instructions, 4096) || !textWithin(in.Requirements, 1024) {
		return job, invalid("provide a private request key, valid agent and title, instructions and requirements")
	}
	if isProgramService(in.Service) {
		if in.ExpectedPNG != nil || len(in.InputPaths) > 16 || len(in.OutputPaths) != 0 {
			return job, invalid("provide the advertised input files for this program; it assigns its own result paths")
		}
	} else if !validJobShape(in.Service, in.ExpectedPNG, len(in.InputPaths), len(in.OutputPaths)) {
		return job, invalid("declare up to 16 files per list. Compute jobs require outputs; verify and review require only inputs. A PNG check needs one input and dimensions within 16 megapixels")
	}
	var err error
	if in.RequiredTags, err = sortedTags(in.RequiredTags); err != nil {
		return job, err
	}
	inputs, outputs, err := s.artifactPaths(in.InputPaths, in.OutputPaths)
	if err != nil {
		return job, err
	}
	id := manifest.ScopedID("handoff", s.folderID, in.RequestKey)
	if isAppService(in.Service) {
		id = s.appID(in.RequestKey)
	}
	// Snapshot large inputs outside the lock. Recheck the request and worker
	// after hashing, including a concurrent retry with the same key.
	// An unavailable sync engine excludes new ready-only work. It must not
	// prevent recovering a request already committed under this private key.
	connected, _ := s.readyPeers(in.IfReady)
	s.mu.Lock()
	record, found, err := s.prepareRequest(ctx, id, in, inputs, outputs, connected)
	s.mu.Unlock()
	if err != nil || found {
		return record.Value, err
	}
	files, err := s.snapshotFiles(ctx, inputs)
	if err != nil {
		return job, err
	}
	connected, _ = s.readyPeers(in.IfReady)
	s.mu.Lock()
	defer s.mu.Unlock()
	record, found, err = s.prepareRequest(ctx, id, in, inputs, outputs, connected)
	if err != nil || found {
		return record.Value, err
	}
	record.Value.Inputs = files
	if record.Value.App != nil {
		if err := signAppRequest(&record, s.folderID, in.RequestKey); err != nil {
			return job, err
		}
		if err := s.cacheStop(id, in.RequestKey); err != nil {
			return job, err
		}
	}
	return record.Value, saveRecord(s, "request", id, record)
}

func (s *Session) Reply(_ context.Context, in Reply) (Job, error) {
	var job Job
	if !projects.ValidID(in.RequestKey) || !textWithin(in.Note, 2048) {
		return job, invalid("provide your private request key and a reply (up to 2048 bytes)")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	id := manifest.ScopedID("handoff", s.folderID, in.RequestKey)
	rec, found, err := readRecord[Job](s.Catalog, "request", id)
	if err != nil {
		return job, err
	}
	if !found {
		return job, &Rejection{Missing, "this request key has no matching handoff"}
	}
	owner, err := manifest.WriterID(s.directory)
	if err != nil {
		return job, err
	}
	if rec.Owner != owner {
		return job, conflict("only the requester on its originating device can reply")
	}
	if rec.Value.Reply == in.Note && rec.Value.ReplyRevision == in.Revision+1 {
		return rec.Value, nil // The answer to this reply was lost.
	}
	d, err := s.detail(id)
	if err != nil {
		return job, err
	}
	if terminalReport(d.Report.Status) {
		return job, conflict("this handoff is " + d.Report.Status + " and takes no more replies; for a correction send a new request with a new request_key and the same worker_id")
	}
	if rec.Value.ReplyRevision != in.Revision {
		return job, conflict("another reply was sent in the meantime; reread the handoff for its latest reply_revision")
	}
	rec.Value.ReplyRevision++
	rec.Value.Reply = in.Note
	now := time.Now().UTC()
	rec.Value.RepliedAt = &now
	return rec.Value, saveRecord(s, "request", id, rec)
}
