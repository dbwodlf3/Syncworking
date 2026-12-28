package handoff

import (
	"cmp"
	"context"
	"errors"
	"path"
	"slices"
	"strings"
	"time"

	"github.com/dbwodlf3/Syncworking/internal/hostload"
	"github.com/dbwodlf3/Syncworking/internal/manifest"
	"github.com/dbwodlf3/Syncworking/internal/projects"
)

// ModelSession is a local, explicitly offered account. One offer may have
// multiple slots. These limits belong to Syncworking, not to the provider.
const ModelSession = "agent.session"

type GPUReading struct {
	FreeMiB     uint64    `json:"free_mib"`
	TotalMiB    uint64    `json:"total_mib"`
	IdlePercent int       `json:"idle_percent"`
	SampledAt   time.Time `json:"sampled_at"`
}

func (g GPUReading) Meets(minimum uint64, now time.Time) bool {
	return minimum == 0 || g.FreeMiB >= minimum && g.FreeMiB <= g.TotalMiB && now.Sub(g.SampledAt).Abs() <= offerLifetime
}

type ProviderHeadroom struct {
	Known            bool      `json:"known"`
	RemainingPercent int       `json:"remaining_percent" jsonschema:"The smallest remaining percentage across the reported provider windows, only when known."`
	Blocked          bool      `json:"blocked"`
	CheckedAt        time.Time `json:"checked_at"`
}

type SessionSeat struct {
	Provider      ProviderHeadroom `json:"provider,omitzero"`
	GPU           GPUReading       `json:"gpu,omitzero"`
	Status        string           `json:"status" jsonschema:"ready, busy, checking, signed_out, missing, paused, quota, provider_limit, cooldown or unavailable."`
	Slots         int              `json:"slots"`
	Running       int              `json:"running"`
	DailyLimit    int              `json:"daily_limit"`
	Remaining     int              `json:"remaining" jsonschema:"Remaining calls in today's local budget, not provider credits."`
	CooldownUntil time.Time        `json:"cooldown_until,omitzero"`
}

func (seat *SessionSeat) free(pending int) int {
	if seat == nil || seat.Status != "ready" || seat.Provider.Blocked || seat.Slots < 1 || seat.Slots > 4 || seat.Running < 0 || seat.Running > seat.Slots ||
		seat.Remaining < 1 || seat.Remaining > seat.DailyLimit || seat.DailyLimit > 1000 {
		return 0
	}
	return max(0, min(seat.Slots-max(pending, seat.Running), seat.Remaining-max(0, pending-seat.Running)))
}

// SessionLink is set by the coordinator. A first-level unit can have at most
// one helper and must reserve that space out of the root's budget.
type SessionLink struct {
	MinVRAM     uint64 `json:"min_vram_mib,omitempty"`
	RootID      string `json:"root_id"`
	RootTitle   string `json:"root_title"`
	ParentID    string `json:"parent_id"`
	Ref         string `json:"ref"`
	Depth       int    `json:"depth"`
	Reason      string `json:"reason"`
	AllowHelper bool   `json:"allow_helper,omitempty"`
	MinCPU      int    `json:"min_cpu,omitempty"`
	MinRAM      uint64 `json:"min_ram_mib,omitempty"`
}

func (l *SessionLink) valid() bool {
	return l != nil && projects.ValidID(l.RootID) && projects.ValidLabel(l.RootTitle) && projects.ValidID(l.ParentID) &&
		tagPattern.MatchString(l.Ref) && l.MinCPU >= 0 && l.MinCPU <= 100 &&
		((l.Depth == 1 && l.ParentID == l.RootID && slices.Contains([]string{"parallel", "capacity", "explicit"}, l.Reason)) ||
			(l.Depth == 2 && l.ParentID != l.RootID && !l.AllowHelper && l.Reason == "helper"))
}

func (l *SessionLink) minimums() *ResourceMinimums {
	return &ResourceMinimums{CPUIdlePercent: l.MinCPU, AvailableMemoryMiB: l.MinRAM}
}

type SessionUnit struct {
	MinVRAM      uint64            `json:"min_vram_mib,omitempty" jsonschema:"Optional minimum free memory on one GPU, in MiB. Missing or expired readings cannot qualify."`
	Ref          string            `json:"ref" jsonschema:"Stable short lowercase name unique to this part of the task. Reuse it on retries."`
	Title        string            `json:"title"`
	Instructions string            `json:"instructions" jsonschema:"One self-contained output and success criteria. No secrets."`
	Independent  bool              `json:"independent" jsonschema:"True only when this part can proceed without another part and without concurrent edits to shared originals."`
	Effort       string            `json:"effort" jsonschema:"small, standard or heavy. Small or dependent steps stay with the lead in auto mode."`
	InputPaths   []string          `json:"input_paths,omitempty" jsonschema:"Up to 16 shared UTF-8 files, 128 KiB total. Only these files are sent to the selected account."`
	OutputName   string            `json:"output_name,omitempty" jsonschema:"One plain file name, e.g. changes.patch. Defaults to result.md. Always staged under handoffs/<id>/."`
	RequiredTags []string          `json:"required_tags,omitempty"`
	WorkerID     string            `json:"worker_id,omitempty" jsonschema:"Optional public ID to pin an account. A different account is never substituted."`
	MinResources *ResourceMinimums `json:"min_resources,omitempty"`
	AllowHelper  bool              `json:"allow_helper,omitempty" jsonschema:"Reserve space for one specialist if allowed by both PCs. Off by default."`
}

type Orchestrate struct {
	TaskKey string        `json:"task_key" jsonschema:"Original private key of your open start_task report."`
	Mode    string        `json:"mode,omitempty" jsonschema:"auto (default), solo for no new sessions, or parallel if explicitly requested. A solo task or disabled local policy always wins."`
	Preview bool          `json:"preview,omitempty" jsonschema:"Return the proposed placement without creating requests, making model calls or spending budget."`
	Units   []SessionUnit `json:"units,omitempty" jsonschema:"The lead agent's decomposition, up to eight parts. Leave empty for a simple task."`
}

type SessionOwner struct {
	ID, Title, Agent            string
	Profile                     AgentProfile
	Enabled, Solo, AllowHelpers bool
	Limit                       int
}

type Placement struct {
	Ref           string       `json:"ref"`
	Title         string       `json:"title"`
	Decision      string       `json:"decision" jsonschema:"local, proposed, dispatched or existing. The lead keeps local parts."`
	Reason        string       `json:"reason"`
	ID            string       `json:"id,omitempty"`
	WorkerID      string       `json:"worker_id,omitempty"`
	WorkerDevice  string       `json:"worker_device,omitempty"`
	WorkerProfile AgentProfile `json:"worker_profile,omitzero"`
	Output        string       `json:"output,omitempty"`
	State         string       `json:"state,omitempty"`
}

type Distribution struct {
	TaskID  string      `json:"task_id"`
	Preview bool        `json:"preview"`
	Reason  string      `json:"reason"`
	Parts   []Placement `json:"parts"`
}

func (s *Session) sessionKey(key, ref string) string {
	return manifest.ScopedID("delegation-"+key, s.folderID, ref)
}

func (s *Session) sessionID(key string) string {
	return manifest.ScopedID("handoff", s.folderID, key)
}

func (s *Session) validateUnit(u SessionUnit) error {
	if !tagPattern.MatchString(u.Ref) || !projects.ValidLabel(u.Title) || !textWithin(u.Instructions, 4096) ||
		!slices.Contains([]string{"small", "standard", "heavy"}, u.Effort) || len(u.InputPaths) > 16 ||
		(u.WorkerID != "" && !projects.ValidID(u.WorkerID)) || !u.MinResources.Valid() ||
		!(&ProgramFiles{Outputs: []string{cmp.Or(u.OutputName, "result.md")}}).valid() {
		return invalid("provide a unique short ref, title, effort, instructions and a single portable output name for every part")
	}
	if _, err := sortedTags(u.RequiredTags); err != nil {
		return err
	}
	_, _, err := s.artifactPaths(u.InputPaths, nil)
	return err
}

func canSharePC(w Worker, pending int, links map[string]bool, need *ResourceMinimums, local bool) bool {
	if !w.Available || w.Service != ModelSession || !w.Profile.Valid() || w.Profile.Tool == "" || w.ExecutionSlot != "idle" ||
		w.Seat.free(pending) == 0 || (!local && (w.DeviceID == "" || !links[w.DeviceID])) {
		return false
	}
	r := (WorkerStatus{Worker: w, fresh: true}).CurrentResources()
	return r != nil && len(r.Short()) == 0 && r.Meets(need, w.UpdatedAt, offerLifetime)
}

func otherAccount(a, b AgentProfile) bool {
	return a.Tool != "" && (!strings.EqualFold(a.Tool, b.Tool) || !strings.EqualFold(a.AccountAlias, b.AccountAlias))
}

func eligibleSeat(w WorkerStatus, links map[string]bool, request Request, reserved int, remoteOnly bool) bool {
	if request.WorkerID != "" && request.WorkerID != w.ID {
		return false
	}
	return w.fresh && w.Service == ModelSession && w.matches(request, true) && (!w.Local || (!remoteOnly && otherAccount(request.Profile, w.Profile))) &&
		canSharePC(w.Worker, w.PendingJobs+reserved, links, request.MinResources, w.Local)
}

// Prefer a different PC before filling another slot on the same host. Once
// placement is fixed, Request checks the same candidate again after hashing.
func chooseSeat(workers []WorkerStatus, links map[string]bool, request Request, reservations, byDevice map[string]int, remoteOnly bool) (WorkerStatus, bool) {
	var best WorkerStatus
	for _, w := range workers {
		if !eligibleSeat(w, links, request, reservations[w.ID], remoteOnly) {
			continue
		}
		// Only compare measured provider percentages.
		quota := 0
		if best.ID != "" && best.Seat.Provider.Known && w.Seat.Provider.Known {
			quota = cmp.Compare(w.Seat.Provider.RemainingPercent, best.Seat.Provider.RemainingPercent)
		}
		if best.ID == "" || cmp.Or(
			cmp.Compare(byDevice[best.DeviceID], byDevice[w.DeviceID]),
			quota,
			cmp.Compare(w.Seat.free(w.PendingJobs+reservations[w.ID]), best.Seat.free(best.PendingJobs+reservations[best.ID])),
			w.Resources.Compare(best.Resources),
			cmp.Compare(w.Seat.Remaining, best.Seat.Remaining),
			strings.Compare(best.ID, w.ID)) > 0 {
			best = w
		}
	}
	return best, best.ID != ""
}

func (s *Session) Orchestrate(ctx context.Context, root SessionOwner, in Orchestrate) (Distribution, error) {
	out := Distribution{TaskID: root.ID, Preview: in.Preview, Parts: []Placement{}}
	if !projects.ValidID(in.TaskKey) || !projects.ValidID(root.ID) || !slices.Contains([]string{"", "auto", "solo", "parallel"}, in.Mode) || len(in.Units) > 8 {
		return out, invalid("use solo, auto or parallel and at most eight parts")
	}
	seen := map[string]bool{}
	count := 0
	for _, u := range in.Units {
		if seen[u.Ref] {
			return out, invalid("give every part a different ref")
		}
		seen[u.Ref] = true
		if err := s.validateUnit(u); err != nil {
			return out, err
		}
		if u.Independent && u.Effort != "small" {
			count++
		}
	}
	var here *hostload.Snapshot
	if s.LocalResources != nil {
		here = s.LocalResources()
	}
	switch {
	case root.Solo || in.Mode == "solo":
		out.Reason = "solo"
	case !root.Enabled:
		out.Reason = "disabled"
	case len(in.Units) == 0:
		out.Reason = "simple"
	case in.Mode == "parallel":
		out.Reason = "explicit"
	case count >= 2:
		out.Reason = "parallel"
	case count > 0 && len(here.Short()) > 0:
		out.Reason = "capacity"
	default:
		out.Reason = "simple"
	}
	if out.Reason == "solo" || out.Reason == "disabled" || len(in.Units) == 0 {
		for _, u := range in.Units {
			out.Parts = append(out.Parts, Placement{Ref: u.Ref, Title: u.Title, Decision: "local", Reason: out.Reason})
		}
		return out, nil
	}
	jobs, err := s.Catalog.List(ctx, Filter{})
	if err != nil {
		return out, err
	}
	links, _ := s.readyPeers(true)
	workers, err := s.OffersFor(jobs, WorkerFilter{}, links)
	if err != nil {
		return out, err
	}
	remaining := min(8, root.Limit)
	prior := map[string]Summary{}
	for _, j := range jobs.Handoffs {
		if l := j.Session; l != nil && l.RootID == root.ID && l.Depth == 1 && j.LocalRequester {
			prior[j.ID] = j
			remaining--
			if l.AllowHelper {
				remaining--
			}
		}
	}
	// Check all retries before creating any new job. Place the most constrained
	// work first so a general request cannot take the only specialist. Return
	// the answers in the order the lead supplied.
	remoteOnly := len(here.Short()) > 0
	out.Parts = make([]Placement, len(in.Units))
	type candidatePart struct {
		index, choices int
		req            Request
	}
	var pending []candidatePart
	for i, u := range in.Units {
		if err := ctx.Err(); err != nil {
			return out, err
		}
		part := Placement{Ref: u.Ref, Title: u.Title, Decision: "local"}
		key := s.sessionKey(in.TaskKey, u.Ref)
		name := cmp.Or(u.OutputName, "result.md")
		link := &SessionLink{RootID: root.ID, RootTitle: root.Title, ParentID: root.ID, Ref: u.Ref, Depth: 1, Reason: out.Reason, MinVRAM: u.MinVRAM}
		if u.MinResources != nil {
			link.MinCPU, link.MinRAM = u.MinResources.CPUIdlePercent, u.MinResources.AvailableMemoryMiB
		}
		req := Request{Profile: root.Profile, RequestKey: key, WorkerID: u.WorkerID, Agent: root.Agent, Service: ModelSession, Title: u.Title,
			Instructions: u.Instructions, Requirements: "Return " + name, InputPaths: u.InputPaths, RequiredTags: u.RequiredTags,
			MinResources: link.minimums(), IfReady: true, managed: link, resultName: name}
		if j, exists := prior[s.sessionID(key)]; exists {
			old, err := s.detail(j.ID)
			if err != nil {
				return out, err
			}
			paths, _, _ := s.artifactPaths(u.InputPaths, nil)
			tags, _ := sortedTags(u.RequiredTags)
			if j.Title != u.Title || old.Request.Instructions != u.Instructions || !slices.Equal(paths, j.InputPaths) || !slices.Equal(tags, old.Request.RequiredTags) ||
				path.Base(j.OutputPaths[0]) != name || (u.WorkerID != "" && u.WorkerID != j.WorkerID) || j.Session.MinCPU != link.MinCPU || j.Session.MinRAM != link.MinRAM || j.Session.MinVRAM != link.MinVRAM {
				return out, conflict("this ref already names a different part; reuse its original specification or choose a new ref")
			}
			part.Decision, part.Reason, part.ID, part.State = "existing", j.Session.Reason, j.ID, j.State
			part.WorkerID, part.WorkerDevice, part.WorkerProfile, part.Output = j.WorkerID, j.WorkerDevice, j.WorkerProfile, j.OutputPaths[0]
		} else if out.Reason == "simple" {
			part.Reason = "simple"
		} else if !u.Independent {
			part.Reason = "dependent"
		} else if u.Effort == "small" && out.Reason != "explicit" {
			part.Reason = "small"
		} else {
			choices := 0
			for _, worker := range workers.Workers {
				if eligibleSeat(worker, links, req, 0, remoteOnly) {
					choices++
				}
			}
			pending = append(pending, candidatePart{i, choices, req})
		}
		out.Parts[i] = part
	}
	slices.SortStableFunc(pending, func(a, b candidatePart) int { return cmp.Compare(a.choices, b.choices) })
	reserved, hosts := map[string]int{}, map[string]int{}
	for _, unit := range pending {
		if err := ctx.Err(); err != nil {
			return out, err
		}
		req, part := unit.req, &out.Parts[unit.index]
		link, u := req.managed, in.Units[unit.index]
		if remaining < 1 {
			part.Reason = "limit"
		} else if candidate, found := chooseSeat(workers.Workers, links, req, reserved, hosts, remoteOnly); found {
			req.WorkerID = candidate.ID
			link.AllowHelper = u.AllowHelper && root.AllowHelpers && remaining > 1
			part.WorkerID, part.WorkerDevice, part.WorkerProfile = candidate.ID, candidate.Device, candidate.Profile
			part.Decision, part.Reason = "proposed", out.Reason
			if !in.Preview {
				job, err := s.Request(ctx, req)
				if err != nil {
					var rejection *Rejection
					if !errors.As(err, &rejection) {
						return out, err
					}
					part.Decision, part.Reason = "local", rejection.Message
				} else {
					part.Decision, part.ID, part.State, part.Output = "dispatched", job.ID, "requested", job.OutputPaths[0]
				}
			}
			if part.Decision != "local" {
				reserved[candidate.ID]++
				hosts[candidate.DeviceID]++
				remaining--
				if link.AllowHelper {
					remaining--
				}
			}
		} else {
			part.Reason = "no_capacity"
		}
	}
	if out.Reason != "simple" && !slices.ContainsFunc(out.Parts, func(part Placement) bool { return part.Decision != "local" }) {
		out.Reason = "no_capacity"
	}
	return out, nil
}
