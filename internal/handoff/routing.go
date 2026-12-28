package handoff

import (
	"cmp"
	"context"
	"regexp"
	"slices"
	"time"

	"github.com/dbwodlf3/Syncworking/internal/hostload"
)

const (
	Verify        = "verify"
	Review        = "review"
	offerLifetime = 6 * time.Minute
)

var tagPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,39}$`)

func sortedTags(tags []string) ([]string, error) {
	if len(tags) > 16 {
		return nil, invalid("provide up to 16 capability tags")
	}
	tags = slices.Clone(tags)
	for _, tag := range tags {
		if !tagPattern.MatchString(tag) {
			return nil, invalid("use short lowercase letters, digits, dots, underscores or hyphens in tags")
		}
	}
	slices.Sort(tags)
	return slices.Compact(tags), nil
}

func (w Worker) matches(in Request, fresh bool) bool {
	if !w.Available || w.Service != in.Service {
		return false
	}
	if in.managed != nil && (w.Seat == nil || !w.Seat.GPU.Meets(in.managed.MinVRAM, w.UpdatedAt)) {
		return false
	}
	if isProgramService(in.Service) && (!w.Files.valid() || !w.Files.matchInputs(in.InputPaths)) {
		return false
	}
	if isAppService(in.Service) && !w.App.accepts(in.InputPaths) {
		return false
	}
	if (in.WorkerID == "" || w.Service != "") && !fresh {
		return false
	}
	for _, tag := range in.RequiredTags {
		if !slices.Contains(w.Tags, tag) {
			return false
		}
	}
	return true
}

// ready expects a fresh offer.
func (w Worker) ready(pending int, connected map[string]bool, need *ResourceMinimums) bool {
	if w.Service == ModelSession {
		return canSharePC(w, pending, connected, need, false)
	}
	if !w.Available || pending != 0 || w.DeviceID == "" || !connected[w.DeviceID] {
		return false
	}
	if w.ExecutionSlot != "idle" && !(w.Service == "" && w.ExecutionSlot == "") {
		return false
	}
	return w.Resources.Meets(need, w.UpdatedAt, offerLifetime)
}

// CurrentResources omits measurements from an earlier heartbeat. Compare the
// offer and its sample on the same clock, as for minimum resource checks.
func (w WorkerStatus) CurrentResources() *hostload.Snapshot {
	if !w.fresh || w.Resources == nil || w.UpdatedAt.Sub(w.Resources.SampledAt).Abs() > offerLifetime {
		return nil
	}
	return w.Resources
}

// Readiness explains why this offer can or cannot take a remote request.
// A nil connection map means no live check was possible.
func (w WorkerStatus) Readiness(connected map[string]bool) string {
	switch {
	case !w.fresh:
		return "stale"
	case !w.Available:
		return "unavailable"
	case !w.Local && (connected == nil || w.DeviceID == ""):
		return "unknown"
	case !w.Local && !connected[w.DeviceID]:
		return "disconnected"
	case w.Service == ModelSession && w.Seat.free(w.PendingJobs) == 0:
		return "busy"
	case w.Service == ModelSession && !canSharePC(w.Worker, w.PendingJobs, connected, nil, w.Local):
		return "unavailable"
	case w.Service == ModelSession && w.Local:
		return "local"
	case w.Service == ModelSession:
		return "ready"
	case w.PendingJobs != 0 || w.ExecutionSlot == "busy":
		return "busy"
	case w.Local:
		return "local"
	case w.ready(w.PendingJobs, connected, nil):
		return "ready"
	default:
		return "unavailable"
	}
}

func (s *Session) readyPeers(required bool) (map[string]bool, error) {
	if !required || s.ConnectedDevices == nil {
		return nil, nil
	}
	return s.ConnectedDevices()
}

type pendingWork struct {
	offers   []storedRecord[Worker] // The offers used to count jobs in this snapshot.
	onDevice map[string]int         // Jobs that occupy a PC or will start there by themselves.
	asked    map[string]int         // Requests that an interactive worker has not accepted.
	open     map[string]int         // Everything unfinished, to spread new jobs over the workers.
}

// before counts the known jobs in front of a new one for this worker.
func (p pendingWork) before(w storedRecord[Worker]) int {
	if w.Value.Service == ModelSession {
		return p.open[w.Value.ID]
	}
	return p.onDevice[w.Owner] + p.asked[w.Value.ID]
}

// A job that waits for files or for a reply does not keep its PC from working.
// Neither does a result that waits to be published, a job for a service that the
// PC no longer offers, or one for an interactive worker that has left.
func (s Catalog) pendingWork(ctx context.Context) (pendingWork, error) {
	if err := s.listEntries(); err != nil {
		return pendingWork{}, err
	}
	list, err := s.List(ctx, Filter{})
	if err != nil {
		return pendingWork{}, err
	}
	return s.pendingFrom(list)
}

func (s Catalog) pendingFrom(list List) (pendingWork, error) {
	pending := pendingWork{onDevice: map[string]int{}, asked: map[string]int{}, open: map[string]int{}}
	now, offers := time.Now(), map[string]Worker{}
	if err := s.eachWorker(func(w storedRecord[Worker]) {
		pending.offers = append(pending.offers, w)
		if s.fresh(w.Value, now) {
			offers[w.Value.ID] = w.Value
		}
	}); err != nil {
		return pending, err
	}
	for _, job := range list.Handoffs {
		if terminalReport(job.Status) {
			continue
		}
		if job.Service == ModelSession && job.Status == "issue" && !job.Replied {
			continue // Neither the provider nor a slot is in use while the lead considers a question.
		}
		pending.open[job.WorkerID]++
		offer, offered := offers[job.WorkerID]
		switch {
		case job.Code == publishingResult.code:
		case job.Status == "working" && (job.NeedsProgram() || offered),
			job.Status == "requested" && job.Service != "" && offer.Available && !job.AppStopping:
			pending.onDevice[job.workerOwner]++
		case job.Status == "requested" && job.Service == "":
			pending.asked[job.WorkerID]++
		}
	}
	return pending, nil
}

func (s *Session) selectWorker(ctx context.Context, in Request, owner string, connected map[string]bool) (storedRecord[Worker], error) {
	now := time.Now()
	pending, err := s.pendingWork(ctx)
	if err != nil {
		return storedRecord[Worker]{}, err
	}
	eligible := func(w storedRecord[Worker]) bool {
		fresh := s.fresh(w.Value, now)
		if in.managed != nil {
			local := w.Owner == owner
			return fresh && w.Value.matches(in, fresh) && (!local || otherAccount(in.Profile, w.Value.Profile)) &&
				canSharePC(w.Value, pending.before(w), connected, in.MinResources, local)
		}
		return w.Value.matches(in, fresh) && (!in.IfReady || (w.Owner != owner && fresh && w.Value.ready(pending.before(w), connected, in.MinResources)))
	}
	if in.WorkerID != "" {
		w, found, err := readRecord[Worker](s.Catalog, "worker", in.WorkerID)
		if err != nil {
			return w, err
		}
		if !found || w.Value.ID != in.WorkerID || !eligible(w) || (in.Service != "" && in.managed == nil && w.Owner == owner) {
			return w, conflict("the selected worker is not offering the requested resources on an eligible PC")
		}
		return w, nil
	}
	var best storedRecord[Worker]
	for _, w := range pending.offers {
		if w.Owner == owner || !eligible(w) {
			continue
		}
		fewer := cmp.Compare(pending.open[best.Value.ID], pending.open[w.Value.ID])
		if best.Value.ID == "" || cmp.Or(fewer, w.Value.Resources.Compare(best.Value.Resources)) > 0 {
			best = w
		}
	}
	if best.Value.ID == "" {
		if err = conflict("no available worker on another PC matches the requested service and tags"); in.Service == "" && len(in.RequiredTags) == 0 {
			err = conflict("no AI agent on another PC is taking requests; ask the user to start one there and have it call advertise_worker, or choose a service from list_workers")
		}
	}
	return best, err
}

func validJobShape(service string, png *ImageSize, inputs, outputs int) bool {
	switch service {
	case ModelSession:
		return png == nil && inputs <= 16 && outputs == 1
	case "":
		return png == nil && inputs <= 16 && outputs > 0 && outputs <= 16
	case Verify, Review:
		if inputs == 0 || inputs > 16 || outputs != 0 {
			return false
		}
		return png == nil || (service == Verify && inputs == 1 && png.Width > 0 && png.Width <= 16384 && png.Height > 0 && png.Height <= 16384 && int64(png.Width)*int64(png.Height) <= 16<<20)
	default:
		if isAppService(service) {
			return png == nil && inputs <= 16 && outputs == 0
		}
		return isProgramService(service) && png == nil && inputs <= 16 && outputs > 0 && outputs <= 16
	}
}

func sameSize(a, b *ImageSize) bool {
	return a == b || (a != nil && b != nil && *a == *b)
}
