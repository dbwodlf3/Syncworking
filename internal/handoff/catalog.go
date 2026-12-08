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
}

func OpenCatalog(directory, folderID string) Catalog {
	return Catalog{directory: directory, folderID: folderID}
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
	list := Workers{Workers: []WorkerStatus{}}
	if !in.MinResources.Valid() {
		return list, invalid("minimum idle CPU must be between 0 and 100 percent")
	}
	readyOnly := in.ReadyRemoteOnly || in.MinResources != nil
	local, err := manifest.LocalWriterID(s.directory)
	if err != nil {
		return list, err
	}
	pending, err := s.pendingWork(ctx)
	if err != nil {
		return list, err
	}
	now := time.Now()
	err = s.eachWorker(func(rec storedRecord[Worker]) {
		w := rec.Value
		if in.NoRemoteAI && w.Service != Verify && !isProgramService(w.Service) && !isAppService(w.Service) {
			return
		}
		if w.Service != "" && (!w.current(now) || (isProgramService(w.Service) && !w.Files.valid())) {
			w.Available = false
		}
		status := WorkerStatus{Worker: w, Local: rec.Owner == local, PendingJobs: pending.byDevice[rec.Owner]}
		if !readyOnly || (!status.Local && w.ready(now, status.PendingJobs, connected, in.MinResources)) {
			list.Workers = append(list.Workers, status)
		}
	})
	return list, err
}

func (s Catalog) eachWorker(visit func(storedRecord[Worker])) error {
	ids, err := manifest.RecordIDs(s.directory, s.prefix("worker"))
	if err != nil {
		return err
	}
	for _, id := range ids {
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
	return s.jobDetail(id, record)
}

func (s Catalog) jobDetail(id string, record storedRecord[Job]) (Detail, error) {
	var detail Detail
	j := record.Value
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
	var local string
	if in.LocalOnly {
		var err error
		local, err = manifest.LocalWriterID(s.directory)
		if err != nil || local == "" {
			return list, err
		}
	}
	ids, err := manifest.RecordIDs(s.directory, s.prefix("request"))
	if err != nil {
		return list, err
	}
	for _, id := range ids {
		if err := ctx.Err(); err != nil {
			return list, err
		}
		rec, err := s.job(id)
		if err == nil && local != "" && rec.Owner != local && rec.Target != local {
			continue
		}
		var d Detail
		if err == nil {
			d, err = s.jobDetail(id, rec)
		}
		if err != nil {
			if failure := listReadError(err); failure != nil {
				return list, failure
			}
			continue
		}
		if in.WorkerID == "" || d.Request.WorkerID == in.WorkerID {
			row := d.summary()
			row.workerOwner = rec.Target
			if d.Request.App != nil && !terminalReport(row.Status) {
				seq := d.Request.App.Sequence
				row.AppStep = &AppStepSummary{Sequence: seq, Status: "pending"}
				res, err := s.appResult(d.Request, seq)
				if err == nil && res != nil {
					row.AppStep.Status, row.AppStep.Line, row.AppStep.Error = res.Status, res.Line, res.Error
				}
				row.AppStopping, err = s.stopPending(d.Request)
				if err != nil {
					if failure := listReadError(err); failure != nil {
						return list, failure
					}
					continue
				}
			}
			row.LocalRequester = local != "" && rec.Owner == local
			row.LocalWorker = local != "" && rec.Target == local
			list.Handoffs = append(list.Handoffs, row)
		}
	}
	slices.SortStableFunc(list.Handoffs, func(a, b Summary) int { return b.UpdatedAt.Compare(a.UpdatedAt) })
	return list, nil
}

func (d Detail) summary() Summary {
	updated := d.Report.UpdatedAt
	if d.Request.RepliedAt != nil && d.Request.RepliedAt.After(updated) {
		updated = *d.Request.RepliedAt
	}
	if d.Delivery != nil && d.Delivery.VerifiedAt.After(updated) {
		updated = d.Delivery.VerifiedAt
	}
	return Summary{
		ID: d.Request.ID, Title: d.Request.Title, Agent: d.Request.Agent, Device: d.Request.Device, WorkerID: d.Request.WorkerID,
		WorkerAgent: d.Request.WorkerAgent, WorkerDevice: d.Request.WorkerDevice, OutputPaths: d.Request.OutputPaths,
		Status: d.Report.Status, Revision: d.Report.Revision, Note: d.Report.Note, UpdatedAt: updated,
		ReplyRevision: d.Request.ReplyRevision, Reply: d.Request.Reply,
		Service: d.Request.Service, InputPaths: fileNames(d.Request.Inputs), Delivery: d.Delivery,
	}
}
