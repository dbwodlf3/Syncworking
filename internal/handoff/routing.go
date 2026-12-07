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

func (w Worker) matches(in Request, now time.Time) bool {
	if !w.Available || w.Service != in.Service {
		return false
	}
	if (in.WorkerID == "" || w.Service != "") && (w.UpdatedAt.Before(now.Add(-offerLifetime)) || w.UpdatedAt.After(now.Add(offerLifetime))) {
		return false
	}
	for _, tag := range in.RequiredTags {
		if !slices.Contains(w.Tags, tag) {
			return false
		}
	}
	return true
}

func (s *Session) selectWorker(in Request, owner string) (storedRecord[Worker], error) {
	now := time.Now()
	if in.WorkerID != "" {
		w, found, err := readRecord[Worker](s.Catalog, "worker", in.WorkerID)
		if err != nil {
			return w, err
		}
		if !found || w.Value.ID != in.WorkerID || !w.Value.matches(in, now) || (in.Service != "" && w.Owner == owner) {
			return w, conflict("the selected worker is not offering the requested resources on an eligible PC")
		}
		return w, nil
	}
	list, err := s.List(context.Background(), Filter{})
	if err != nil {
		return storedRecord[Worker]{}, err
	}
	load := map[string]int{}
	for _, job := range list.Handoffs {
		if !terminalReport(job.Status) {
			load[job.WorkerID]++
		}
	}
	var best storedRecord[Worker]
	err = s.eachWorker(func(w storedRecord[Worker]) {
		if w.Owner != owner && w.Value.matches(in, now) && (best.Value.ID == "" || load[w.Value.ID] < load[best.Value.ID]) {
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
		return false
	}
}

func sameSize(a, b *ImageSize) bool {
	return a == b || (a != nil && b != nil && *a == *b)
}
