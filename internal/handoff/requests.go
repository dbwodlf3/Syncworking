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
func (s *Session) prepareRequest(id string, in Request, inputs, outputs []string) (storedRecord[Job], bool, error) {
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
		if record.Owner != owner || job.ID != id || (in.WorkerID != "" && job.WorkerID != in.WorkerID) || job.Agent != in.Agent || job.Title != in.Title ||
			job.Service != in.Service || !slices.Equal(job.RequiredTags, in.RequiredTags) || !sameSize(job.ExpectedPNG, in.ExpectedPNG) ||
			job.Requirements != in.Requirements || job.Instructions != in.Instructions || !slices.Equal(fileNames(job.Inputs), inputs) || !slices.Equal(job.OutputPaths, outputs) {
			return record, false, conflict("this private key already belongs to another request")
		}
		return record, true, nil
	}
	worker, err := s.selectWorker(in, owner)
	if err != nil {
		return record, false, err
	}
	record.Owner, record.Target = owner, worker.Owner
	record.Value = Job{
		ID: id, WorkerID: worker.Value.ID, WorkerAgent: worker.Value.Agent, WorkerDevice: worker.Value.Device,
		Service: in.Service, RequiredTags: in.RequiredTags, ExpectedPNG: in.ExpectedPNG,
		Agent: in.Agent, Device: s.deviceName(), Title: in.Title, Instructions: in.Instructions, Requirements: in.Requirements,
		OutputPaths: outputs, CreatedAt: time.Now().UTC(),
	}
	return record, false, nil
}

func (s *Session) Request(ctx context.Context, in Request) (Job, error) {
	var job Job
	if !projects.ValidID(in.RequestKey) || (in.WorkerID != "" && !projects.ValidID(in.WorkerID)) || !projects.ValidLabel(in.Agent) || !projects.ValidLabel(in.Title) ||
		!textWithin(in.Instructions, 4096) || !textWithin(in.Requirements, 1024) {
		return job, invalid("provide a private request key, valid agent and title, instructions and requirements")
	}
	if !validJobShape(in.Service, in.ExpectedPNG, len(in.InputPaths), len(in.OutputPaths)) {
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
	// Snapshot large inputs outside the lock. Recheck the request and worker
	// after hashing, including a concurrent retry with the same key.
	s.mu.Lock()
	record, found, err := s.prepareRequest(id, in, inputs, outputs)
	s.mu.Unlock()
	if err != nil || found {
		return record.Value, err
	}
	files, err := s.snapshotFiles(ctx, inputs)
	if err != nil {
		return job, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	record, found, err = s.prepareRequest(id, in, inputs, outputs)
	if err != nil || found {
		return record.Value, err
	}
	record.Value.Inputs = files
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
	if rec.Value.Reply == in.Note {
		return rec.Value, nil
	}
	d, err := s.detail(id)
	if err != nil {
		return job, err
	}
	if rec.Value.ReplyRevision != in.Revision || terminalReport(d.Report.Status) {
		return job, conflict("the reply changed or the handoff finished; reread its details")
	}
	rec.Value.ReplyRevision++
	rec.Value.Reply = in.Note
	now := time.Now().UTC()
	rec.Value.RepliedAt = &now
	return rec.Value, saveRecord(s, "request", id, rec)
}
