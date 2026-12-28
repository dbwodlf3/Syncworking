package handoff

import (
	"context"
	"errors"
	"os"
	"path"
	"path/filepath"
	"slices"
	"time"

	"github.com/dbwodlf3/Syncworking/internal/manifest"
	"github.com/dbwodlf3/Syncworking/internal/projects"
)

// Catalog reads task handoffs synced into one folder's manifest.
type Catalog struct {
	directory string
	folderID  string
	// One listing for all folders of a project during a single read.
	Entries *manifest.Listing
}

func OpenCatalog(directory, folderID string) Catalog {
	return Catalog{directory: directory, folderID: folderID}
}

// Use on a copy of the catalog for one read. Sessions must see files that
// arrive between calls.
func (s *Catalog) listEntries() (err error) {
	if s.Entries == nil {
		s.Entries, err = manifest.ReadListing(s.directory)
	}
	return err
}

// Each file has one writing installation. Requests/replies and worker reports
// have separate files so concurrent updates on A and B can sync independently.
type storedRecord[T any] struct {
	Owner  string `json:"owner"`
	Target string `json:"target,omitempty"`
	Value  T      `json:"value"`
}

func (s Catalog) prefix(kind string) string { return kind + "-" + s.folderID + "." }

func (s Catalog) path(kind, id string) string {
	return filepath.Join(s.directory, s.prefix(kind)+id+".json")
}

func readRecord[T any](s Catalog, kind, id string) (storedRecord[T], bool, error) {
	var record storedRecord[T]
	if !projects.ValidID(id) {
		return record, false, invalid("invalid public ID")
	}
	found, err := manifest.Read(s.path(kind, id), &record)
	if err == nil && found && !projects.ValidChangeID(record.Owner) {
		err = errors.New("invalid record owner")
	}
	return record, found, err
}

// A damaged or incompatible peer record must not hide other work. Surface
// local filesystem failures so the client can distinguish an unavailable list.
func listReadError(err error) error {
	var pathErr *os.PathError
	if errors.As(err, &pathErr) {
		return err
	}
	return nil
}

func (s *Session) ListWorkers(ctx context.Context, in WorkerFilter) (Workers, error) {
	connected, err := s.readyPeers(in.ReadyRemoteOnly || in.MinResources != nil)
	if err != nil {
		return Workers{}, err
	}
	return s.Catalog.WorkerOffers(ctx, in, connected)
}

// WorkerOffers compares the synced offers to the caller's latest authenticated
// project connections. The same check is used for discovery and desktop launch.
func (s Catalog) WorkerOffers(ctx context.Context, in WorkerFilter, connected map[string]bool) (Workers, error) {
	if err := s.listEntries(); err != nil {
		return Workers{}, err
	}
	jobs, err := s.List(ctx, Filter{})
	if err != nil {
		return Workers{}, err
	}
	return s.OffersFor(jobs, in, connected)
}

// OffersFor reuses the jobs just listed for this folder, so a board needs
// neither a second history scan nor its own estimate of the queue.
func (s Catalog) OffersFor(jobs List, in WorkerFilter, connected map[string]bool) (Workers, error) {
	list := Workers{Workers: []WorkerStatus{}}
	if !in.MinResources.Valid() {
		return list, invalid("minimum idle CPU must be between 0 and 100 percent")
	}
	readyOnly := in.ReadyRemoteOnly || in.MinResources != nil
	local, err := manifest.LocalWriterID(s.directory)
	if err != nil {
		return list, err
	}
	pending, err := s.pendingFrom(jobs)
	if err != nil {
		return list, err
	}
	now := time.Now()
	for _, rec := range pending.offers {
		w := rec.Value
		if in.NoRemoteAI && w.Service != Verify && !isProgramService(w.Service) && !isAppService(w.Service) {
			continue
		}
		fresh := s.fresh(w, now)
		if !fresh || (isProgramService(w.Service) && !w.Files.valid()) {
			w.Available = false
		}
		status := WorkerStatus{Worker: w, Local: rec.Owner == local, PendingJobs: pending.before(rec), fresh: fresh}
		if !readyOnly || (!status.Local && w.ready(status.PendingJobs, connected, in.MinResources)) {
			list.Workers = append(list.Workers, status)
		}
	}
	return list, nil
}

func (s Catalog) eachWorker(visit func(storedRecord[Worker])) error {
	if err := s.listEntries(); err != nil {
		return err
	}
	for _, entry := range s.Entries.Records(s.prefix("worker")) {
		id := entry.ID
		rec, found, err := readRecord[Worker](s, "worker", id)
		if err != nil {
			if failure := listReadError(err); failure != nil {
				return failure
			}
			continue
		}
		if found && rec.Value.ID == id {
			visit(rec)
		}
	}
	return nil
}

func (s Catalog) job(id string) (storedRecord[Job], error) {
	record, found, err := readRecord[Job](s, "request", id)
	if err == nil && !found {
		err = &Rejection{Missing, "handoff has not arrived in this folder"}
	}
	return record, err
}

func (s Catalog) detail(id string) (Detail, error) {
	record, err := s.job(id)
	if err != nil {
		return Detail{}, err
	}
	d, err := s.jobDetail(id, record)
	return d.effective(), err
}

// A cancelled request has ended for everyone, also before the receiving PC has
// confirmed it in the report.
func (d Detail) effective() Detail {
	if at := d.Request.CancelledAt; at != nil && !terminalReport(d.Report.Status) {
		why := cancelledByRequester
		d.Report.Status, d.Report.Code, d.Report.Note, d.Report.Params = why.status(), why.code, why.note, nil
		if at.After(d.Report.UpdatedAt) {
			d.Report.UpdatedAt = *at
		}
	}
	return d
}

func (s Catalog) jobDetail(id string, record storedRecord[Job]) (Detail, error) {
	var detail Detail
	j := record.Value
	if (j.Service == ModelSession) != (j.Session != nil) || (j.Session != nil && (!j.Session.valid() || !j.WorkerProfile.Valid() || j.WorkerProfile.Tool == "" ||
		len(j.OutputPaths) != 1 || path.Dir(j.OutputPaths[0]) != "handoffs/"+j.ID || !(&ProgramFiles{Outputs: []string{path.Base(j.OutputPaths[0])}}).valid())) {
		return detail, errors.New("invalid agent session")
	}
	if isAppService(j.Service) != (j.App != nil) || (j.App != nil && !s.validAppRequest(record)) {
		return detail, errors.New("invalid app session signature")
	}
	if j.ID != id || !projects.ValidID(j.WorkerID) || !projects.ValidChangeID(record.Target) || j.CreatedAt.IsZero() ||
		!validJobShape(j.Service, j.ExpectedPNG, len(j.Inputs), len(j.OutputPaths)) || !validArtifactManifest(j.Inputs) {
		return detail, errors.New("invalid handoff manifest")
	}
	for _, name := range j.OutputPaths {
		if !artifactPath(name) || (isProgramService(j.Service) && path.Dir(name) != "handoffs/"+j.ID) {
			return detail, errors.New("invalid handoff file path")
		}
	}
	detail.Request = j
	detail.Report = Report{Status: "requested", UpdatedAt: j.CreatedAt}
	report, found, err := readRecord[Report](s, "report", id)
	if err != nil {
		return detail, err
	}
	if found {
		status := report.Value
		if report.Owner != record.Target || !workerStatus(status.Status) || status.Revision == 0 || status.UpdatedAt.IsZero() ||
			(status.Status == "completed" && (!slices.Equal(fileNames(status.Outputs), j.OutputPaths) || !validArtifactManifest(status.Outputs))) {
			return detail, errors.New("invalid handoff report")
		}
		detail.Report = report.Value
		if status.Code == "" && j.Service != "" {
			detail.Report.Code = status.legacyCode()
		}
		if status.Status == "completed" && j.Service != "" && (status.Evidence == nil || !slices.Equal(status.Evidence.Inputs, j.Inputs) || !sameSize(status.Evidence.PNG, j.ExpectedPNG)) {
			return detail, errors.New("invalid evidence for the completed service")
		}
		if status.Status == "completed" && len(j.OutputPaths) != 0 {
			receipt, found, err := readRecord[Delivery](s, "delivery", id)
			if err != nil && listReadError(err) != nil {
				return detail, err
			}
			if err == nil && found && receipt.Owner == record.Owner && receipt.Value.Revision == status.Revision && !receipt.Value.VerifiedAt.IsZero() && slices.Equal(receipt.Value.Outputs, status.Outputs) {
				detail.Delivery = &receipt.Value
			}
		}
	}
	return detail, nil
}

func (s Catalog) List(ctx context.Context, in Filter) (List, error) {
	list := List{Handoffs: []Summary{}}
	if in.WorkerID != "" && !projects.ValidID(in.WorkerID) {
		return list, invalid("invalid worker ID")
	}
	local, err := manifest.LocalWriterID(s.directory)
	if in.LocalOnly && (err != nil || local == "") {
		return list, err
	}
	if err := s.listEntries(); err != nil {
		return list, err
	}
	cache := s.cache()
	ids, files := s.jobs(cache)
	for _, id := range ids {
		if err := ctx.Err(); err != nil {
			return list, err
		}
		found, err := s.summary(cache, id, files[id])
		if err != nil {
			return list, err
		}
		if found == nil || (in.WorkerID != "" && found.WorkerID != in.WorkerID) {
			continue
		}
		row := *found
		row.LocalRequester = local != "" && row.owner == local
		row.LocalWorker = local != "" && row.workerOwner == local
		if !in.LocalOnly || row.LocalRequester || row.LocalWorker {
			list.Handoffs = append(list.Handoffs, row)
		}
	}
	slices.SortStableFunc(list.Handoffs, func(a, b Summary) int { return b.UpdatedAt.Compare(a.UpdatedAt) })
	return list, nil
}

// summary reads one request for the list, or returns nil for a damaged one.
func (s Catalog) summary(cache *folderCache, id string, files jobFiles) (*Summary, error) {
	if row, ok := cache.finishedRow(id, files); ok {
		return row, nil
	}
	rec, err := s.job(id)
	var reported Detail
	if err == nil {
		reported, err = s.jobDetail(id, rec)
	}
	if err != nil {
		if listReadError(err) == nil {
			cache.rememberRow(id, files, nil)
		}
		return nil, listReadError(err)
	}
	d := reported.effective()
	row := d.summary()
	row.owner, row.workerOwner = rec.Owner, rec.Target
	if terminalReport(reported.Report.Status) {
		cache.rememberRow(id, files, &row)
		return &row, nil
	}
	row.unconfirmed = terminalReport(row.Status)
	row.due = row.Status != "issue" || d.retryIssue(time.Now())
	if d.Request.App != nil {
		seq := d.Request.App.Sequence
		row.AppStep = &AppStepSummary{Sequence: seq, Status: "pending"}
		res, err := s.appResult(d.Request, seq)
		if err == nil && res != nil {
			row.AppStep.Status, row.AppStep.Line, row.AppStep.Error = res.Status, res.Line, res.Error
		}
		row.AppStopping, err = s.stopPending(d.Request)
		if err != nil {
			return nil, listReadError(err)
		}
	}
	return &row, nil
}

// Unconfirmed is a cancelled request that the receiving PC has not closed yet.
func (s Summary) Unconfirmed() bool { return s.unconfirmed }

// Due tells the receiver that running the job again can change its state. An
// open issue usually waits for a reply.
func (s Summary) Due() bool { return s.due }

// NeedsProgram tells that a compute profile of the worker's PC serves the job.
func (s Summary) NeedsProgram() bool { return isProgramService(s.Service) || isAppService(s.Service) }

// List also tells the requester whether the files it asked about still exist.
func (s *Session) List(ctx context.Context, in Filter) (List, error) {
	list, err := s.Catalog.List(ctx, in)
	for i := range list.Handoffs {
		s.CheckInputs(s.root, &list.Handoffs[i])
	}
	return list, err
}

// CheckInputs marks a request whose inputs cannot arrive any more, because the
// requesting PC's own copies below root changed after it was sent.
func (s Catalog) CheckInputs(root string, row *Summary) {
	if !row.LocalRequester || row.Code != waitingInputs.code {
		return
	}
	if _, err := os.Stat(root); err != nil {
		return // The whole folder is unavailable, for example on another drive.
	}
	var versions []fileVersion
	written := false
	for _, f := range row.inputs {
		info, err := os.Lstat(filepath.Join(root, filepath.FromSlash(f.Path)))
		if errors.Is(err, os.ErrNotExist) || (err == nil && info.Size() != f.Bytes) {
			row.InputsChanged = true
			return
		}
		if err == nil {
			versions = append(versions, versionOf(info))
			written = written || info.ModTime().After(row.createdAt)
		}
	}
	if written {
		same, known := s.cache().knownComparison(row.ID, row.inputs, versions)
		row.InputsChanged, row.unread = known && !same, !known
	}
}

// InputsUnread tells the receiver of the requesting PC that a build or an export
// has written the inputs again. Only CompareInputs can tell whether they changed.
func (s Summary) InputsUnread() bool { return s.unread }

// CompareInputs reads the requesting PC's own inputs. The lists show the result.
func (s *Session) CompareInputs(ctx context.Context, id string) error {
	d, err := s.detail(id)
	if err == nil {
		_, err = s.arrived(ctx, id, d.Request.Inputs)
	}
	return err
}

func (d Detail) summary() Summary {
	updated := d.Report.UpdatedAt
	if d.Request.RepliedAt != nil && d.Request.RepliedAt.After(updated) {
		updated = *d.Request.RepliedAt
	}
	if d.Delivery != nil && d.Delivery.VerifiedAt.After(updated) {
		updated = d.Delivery.VerifiedAt
	}
	state := d.Report.Status
	if d.Report.Code != "" {
		state = reason{code: d.Report.Code}.state()
	}
	return Summary{
		Session: d.Request.Session,
		Profile: d.Request.Profile, WorkerProfile: d.Request.WorkerProfile,
		inputs: d.Request.Inputs, createdAt: d.Request.CreatedAt,
		ID: d.Request.ID, Title: d.Request.Title, Agent: d.Request.Agent, Device: d.Request.Device, WorkerID: d.Request.WorkerID,
		WorkerAgent: d.Request.WorkerAgent, WorkerDevice: d.Request.WorkerDevice, OutputPaths: d.Request.OutputPaths,
		Status: d.Report.Status, State: state, Code: d.Report.Code, Params: d.Report.Params, Revision: d.Report.Revision, Note: d.Report.Note, UpdatedAt: updated,
		ReplyRevision: d.Request.ReplyRevision, Reply: d.Request.Reply, Replied: d.replied(),
		Service: d.Request.Service, InputPaths: fileNames(d.Request.Inputs), Delivery: d.Delivery,
	}
}
