package handoff

import (
	"context"
	"regexp"
	"slices"
	"time"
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

func (w Worker) current(now time.Time) bool {
	return !w.UpdatedAt.Before(now.Add(-offerLifetime)) && !w.UpdatedAt.After(now.Add(offerLifetime))
}

func (w Worker) matches(in Request, now time.Time) bool {
	if !w.Available || w.Service != in.Service {
		return false
	}
	if isProgramService(in.Service) && (!w.Files.valid() || !w.Files.matchInputs(in.InputPaths)) {
		return false
	}
	if isAppService(in.Service) && !w.App.accepts(in.InputPaths) {
		return false
	}
	if (in.WorkerID == "" || w.Service != "") && !w.current(now) {
		return false
	}
	for _, tag := range in.RequiredTags {
		if !slices.Contains(w.Tags, tag) {
			return false
		}
	}
	return true
}

func (w Worker) ready(now time.Time, pending int, connected map[string]bool, need *ResourceMinimums) bool {
	if !w.Available || pending != 0 || !w.current(now) || w.DeviceID == "" || !connected[w.DeviceID] {
		return false
	}
	if w.ExecutionSlot != "idle" && !(w.Service == "" && w.ExecutionSlot == "") {
		return false
	}
	return w.Resources.Meets(need, now, offerLifetime)
}

func (s *Session) readyPeers(required bool) (map[string]bool, error) {
	if !required || s.ConnectedDevices == nil {
		return nil, nil
	}
	return s.ConnectedDevices()
}

type pendingWork struct {
	byDevice map[string]int
	byWorker map[string]int
}

func (s Catalog) pendingWork(ctx context.Context) (pendingWork, error) {
	list, err := s.List(ctx, Filter{})
	if err != nil {
		return pendingWork{}, err
	}
	pending := pendingWork{byDevice: make(map[string]int), byWorker: make(map[string]int)}
	for _, job := range list.Handoffs {
		if !terminalReport(job.Status) {
			pending.byDevice[job.workerOwner]++
			pending.byWorker[job.WorkerID]++
		}
	}
	return pending, nil
}

func (s *Session) selectWorker(ctx context.Context, in Request, owner string, connected map[string]bool) (storedRecord[Worker], error) {
	now := time.Now()
	var pending pendingWork
	if in.IfReady || in.WorkerID == "" {
		var err error
		if pending, err = s.pendingWork(ctx); err != nil {
			return storedRecord[Worker]{}, err
		}
	}
	eligible := func(w storedRecord[Worker]) bool {
		return w.Value.matches(in, now) && (!in.IfReady || (w.Owner != owner && w.Value.ready(now, pending.byDevice[w.Owner], connected, in.MinResources)))
	}
	if in.WorkerID != "" {
		w, found, err := readRecord[Worker](s.Catalog, "worker", in.WorkerID)
		if err != nil {
			return w, err
		}
		if !found || w.Value.ID != in.WorkerID || !eligible(w) || (in.Service != "" && w.Owner == owner) {
			return w, conflict("the selected worker is not offering the requested resources on an eligible PC")
		}
		return w, nil
	}
	var best storedRecord[Worker]
	err := s.eachWorker(func(w storedRecord[Worker]) {
		if w.Owner != owner && eligible(w) && (best.Value.ID == "" || pending.byWorker[w.Value.ID] < pending.byWorker[best.Value.ID]) {
			best = w
		}
	})
	if err == nil && best.Value.ID == "" {
		err = conflict("no available worker on another PC matches the requested service and tags")
	}
	return best, err
}

func validJobShape(service string, png *ImageSize, inputs, outputs int) bool {
	switch service {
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
