package handoff

import (
	"context"
	"path"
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
		if (in.managed == nil) != (job.Session == nil) || (job.Session != nil && *job.Session != *in.managed) {
			return record, false, conflict("this private key already belongs to another session")
		}
		if isAppService(in.Service) && !s.validAppRequest(record) {
			return record, false, conflict("invalid app session signature")
		}
		if record.Owner != owner || job.ID != id || (in.WorkerID != "" && job.WorkerID != in.WorkerID) || job.Agent != in.Agent || job.Title != in.Title || job.Profile != in.Profile ||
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
	if in.managed != nil && s.SessionPolicy != nil && !s.SessionPolicy(in.managed) {
		return record, false, conflict("session delegation was turned off")
	}
	if isProgramService(in.Service) {
		outputs = worker.Value.Files.outputPaths(id)
	}
	record.Owner, record.Target = owner, worker.Owner
	record.Value = Job{
		Session: in.managed,
		Profile: in.Profile, WorkerProfile: worker.Value.Profile,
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
	if (in.Service == ModelSession) != (in.managed != nil) || (in.managed != nil && (!in.managed.valid() || in.WorkerID == "" || !in.IfReady ||
		!(&ProgramFiles{Outputs: []string{in.resultName}}).valid() || len(in.OutputPaths) != 0)) {
		return job, invalid("use orchestrate_work for managed AI sessions")
	}
	if in.managed != nil {
		in.OutputPaths = []string{path.Join("handoffs", s.sessionID(in.RequestKey), in.resultName)}
	}
	if !in.Profile.Valid() {
		return job, invalid("use a short public tool and account alias, without an email address or credentials")
	}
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
	var inputs, outputs []string
	if in.managed != nil {
		inputs, _, err = s.artifactPaths(in.InputPaths, nil)
		if err != nil {
			return job, err
		}
		outputs, err = s.assignedOutputs(in.OutputPaths)
	} else {
		inputs, outputs, err = s.artifactPaths(in.InputPaths, in.OutputPaths)
	}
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
	if in.managed != nil {
		var total int64
		for _, f := range files {
			if f.Bytes > sessionInputLimit-total {
				return job, invalid("agent session inputs exceed 128 KiB")
			}
			total += f.Bytes
		}
	}
	connected, _ = s.readyPeers(in.IfReady)
	s.mu.Lock()
	defer s.mu.Unlock()
	record, found, err = s.prepareRequest(ctx, id, in, inputs, outputs, connected)
	if err != nil || found {
		return record.Value, err
	}
	record.Value.Inputs = files
	if isProgramService(in.Service) {
		// The receiver chooses these names. They were not present when the
		// caller's paths were checked, and a different offer can win on retry.
		if _, err := s.assignedOutputs(record.Value.OutputPaths); err != nil {
			return job, err
		}
	}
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

// Automatic outputs start at the share root even for callers in subfolders.
func (s Session) assignedOutputs(names []string) ([]string, error) {
	s.relative = "."
	_, paths, err := s.artifactPaths(nil, names)
	return paths, err
}

func (s *Session) Reply(_ context.Context, in Reply) (Job, error) {
	if !projects.ValidID(in.RequestKey) || !textWithin(in.Note, 2048) {
		return Job{}, invalid("provide your private request key and a reply (up to 2048 bytes)")
	}
	return s.reply(manifest.ScopedID("handoff", s.folderID, in.RequestKey), in, nil)
}

// ReplyLocal lets the person on the requesting PC answer a manual worker's
// outstanding question. A different question requires a fresh look.
func (s *Session) ReplyLocal(id string, report, reply uint64, note string) error {
	if !projects.ValidID(id) || !textWithin(note, 2048) {
		return invalid("provide a handoff ID and a reply (up to 2048 bytes)")
	}
	_, err := s.reply(id, Reply{Revision: reply, Note: note}, &report)
	return err
}

func (s *Session) reply(id string, in Reply, report *uint64) (Job, error) {
	var job Job
	s.mu.Lock()
	defer s.mu.Unlock()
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
	if report != nil && ((d.Request.Service != "" && d.Request.Service != ModelSession) || d.Report.Status != "issue" || d.Report.Revision != *report || d.replied()) {
		return job, conflict("this question has changed, refresh the handoff before replying")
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
