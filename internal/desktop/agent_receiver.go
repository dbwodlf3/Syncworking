package desktop

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"log"
	"path/filepath"
	"runtime"
	"slices"
	"sync"
	"time"

	"github.com/dbwodlf3/Syncworking/internal/agentapi"
	"github.com/dbwodlf3/Syncworking/internal/agentworker"
	"github.com/dbwodlf3/Syncworking/internal/handoff"
	"github.com/dbwodlf3/Syncworking/internal/hostload"
	"github.com/dbwodlf3/Syncworking/internal/projects"
)

type folderReceiver struct {
	desktop       *Desktop
	secret        string
	state         string
	agents        []agentworker.Agent
	currentAgents func() []agentworker.Agent
	busy          map[receiverLane]bool
	resources     *hostload.Snapshot
}

type receiverLane int

const (
	checkLane receiverLane = iota
	modelLane
	programLane
	appLane
)

type incomingWork struct {
	id   string
	lane receiverLane
	run  func(context.Context) error
}

func serviceLane(p handoff.LocalService) receiverLane {
	switch {
	case p.Program != nil && p.Program.Adapter != "":
		return appLane
	case p.Program != nil:
		return programLane
	case p.Kind == handoff.Review:
		return modelLane
	default:
		return checkLane
	}
}

func (d *Desktop) startReceiver(state string, connectClients bool) (func(), error) {
	secret, err := agentapi.LoadOrCreateToken(state, "receiver-secret")
	if err != nil {
		return nil, err
	}
	monitor, err := newConnectionMonitor(d, state)
	if err != nil {
		return nil, err
	}
	monitor.setupEnabled = connectClients
	ctx, cancel := context.WithCancel(context.Background())
	var workers sync.WaitGroup
	r := &folderReceiver{desktop: d, secret: secret, state: state}
	r.currentAgents = func() []agentworker.Agent {
		d.mu.Lock()
		defer d.mu.Unlock()
		return d.signedInAgents
	}
	workers.Go(func() { monitor.run(ctx) })
	workers.Go(func() { r.monitor(ctx) })
	return func() { cancel(); workers.Wait() }, nil
}

func (r *folderReceiver) services() []handoff.LocalService {
	tags := []string{runtime.GOOS, runtime.GOARCH}
	cpu := fmt.Sprintf("%s/%s, %d logical CPUs", runtime.GOOS, runtime.GOARCH, runtime.NumCPU())
	services := []handoff.LocalService{{Name: "Syncworking", Kind: handoff.Verify, Capabilities: "SHA-256 and PNG verification. " + cpu, Tags: append(slices.Clone(tags), "sha256", "png")}}
	for _, a := range r.agents {
		services = append(services, handoff.LocalService{Name: a.Name, Kind: handoff.Review, Tags: append(slices.Clone(tags), a.Name), Capabilities: "Read-only review of up to 64 KiB of shared UTF-8 text. " + cpu,
			Review: func(ctx context.Context, packet handoff.ReviewPacket) (string, error) {
				return a.Run(ctx, "Review the supplied files against the requested criteria. Identify any assumptions or missing evidence.", packet)
			}})
	}
	return services
}

func (d *Desktop) programRoots(entries []projects.Entry) []string {
	shares := projects.SharedPaths(entries)
	for _, entry := range entries {
		shares = append(shares, d.projectManifestDir(entry))
	}
	return shares
}

func (d *Desktop) registeredProgramRoots() ([]string, error) {
	entries, err := d.registry().Projects()
	if err != nil {
		return nil, err
	}
	return d.programRoots(entries), nil
}

func (r folderReceiver) collect(ctx context.Context) ([]incomingWork, error) {
	if r.currentAgents != nil {
		r.agents = r.currentAgents()
	}
	entries, err := r.desktop.registry().Projects()
	if err != nil {
		return nil, err
	}
	var work []incomingWork
	services := r.services()
	shares := r.desktop.programRoots(entries)
	for _, entry := range entries {
		checks, err := r.completionWork(ctx, entry)
		if err != nil && ctx.Err() == nil {
			log.Printf("task completion checks: %v", err)
		}
		work = append(work, checks...)
		for _, folder := range entry.Project.Folders {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			ws, problem := r.desktop.resolveTaskWorkspace(folder.Path)
			if problem != nil || ws.entry.ID != entry.ID || ws.folder.ID != folder.ID {
				continue
			}
			programs, err := handoff.LoadPrograms(r.state, folder.ID, shares)
			if err != nil {
				log.Printf("compute profiles for %s: %v", folder.ID, err)
			}
			items, err := r.folderWork(ctx, ws, slices.Concat(services, programs))
			work = append(work, items...)
			if err != nil && ctx.Err() == nil {
				log.Printf("agent receiver: %v", err)
			}
		}
	}
	return work, nil
}

// Check the local index of the same physical share. A peer-supplied path and
// digest alone do not establish that the receiver shares this file.
func (d *Desktop) indexedArtifact(entry projects.Entry, folder projects.Folder, f handoff.File, textReview bool) bool {
	app := d.supervisedGuest
	if app == nil {
		app = d.lookup(entry.ID)
	}
	if app == nil || app.engine == nil {
		return false
	}
	app.engine.mu.Lock()
	defer app.engine.mu.Unlock()
	s := app.engine.active
	if s == nil || s.projectID != entry.Project.ID {
		return false
	}
	select {
	case <-s.done:
		return false
	default:
	}
	registered, ok := s.project.FolderByID(folder.ID)
	rel, err := filepath.Rel(registered.Path, folder.Path)
	if !ok || err != nil || rel != "." {
		return false
	}
	local, ok := s.indexedFile(folder.ID, f.Path)
	if !ok || local.Size != f.Bytes {
		return false
	}
	if !textReview {
		return true
	}
	// A review fits in Syncthing's smallest block. Its index stores the
	// SHA-256 of the block digest, including for an empty file.
	digest, err := hex.DecodeString(f.SHA256)
	if err != nil || len(digest) != sha256.Size || f.Bytes > activityBlockSize {
		return false
	}
	blocksHash := sha256.Sum256(digest)
	return slices.Equal(local.BlocksHash, blocksHash[:])
}

func (r *folderReceiver) folderWork(ctx context.Context, ws *taskWorkspace, services []handoff.LocalService) ([]incomingWork, error) {
	session := r.desktop.handoffSession(ws)
	local := map[string]handoff.LocalService{}
	for _, p := range services {
		// A peer looking for a spare PC should see work in any project or
		// service on this receiver, including work using the same GPU.
		p.Busy = len(r.busy) != 0
		p.Resources = r.resources
		p.Indexed = func(f handoff.File) bool {
			return r.desktop.indexedArtifact(ws.entry, ws.folder, f, p.Kind == handoff.Review)
		}
		w, err := session.OfferLocal(r.secret, p)
		if err != nil {
			return nil, err
		}
		local[w.ID] = p
	}
	jobs, err := session.List(ctx, handoff.Filter{LocalOnly: true})
	if err != nil {
		return nil, err
	}
	prefix := ws.entry.ID + "/" + ws.folder.ID + "/"
	planWithdrawal := session.PlanWithdrawals(r.secret, r.state)
	var work []incomingWork
	for _, job := range jobs.Handoffs {
		switch p, ours := local[job.WorkerID]; {
		case job.LocalRequester && job.Status == "completed" && len(job.OutputPaths) != 0 && job.Delivery == nil:
			work = append(work, incomingWork{id: prefix + job.ID, run: func(ctx context.Context) error { return session.ConfirmDelivery(ctx, job.ID) }})
		case ours && job.Status != "completed" && job.Status != "declined":
			lane := serviceLane(p)
			if job.AppStopping && job.Status != "working" {
				lane = checkLane
			}
			work = append(work, incomingWork{id: prefix + job.ID, lane: lane, run: func(ctx context.Context) error { return session.Receive(ctx, r.secret, p, job.ID) }})
		case !ours:
			decline, err := planWithdrawal(job)
			if err != nil {
				log.Printf("compute offer history: %v", err)
			} else if decline != nil {
				work = append(work, incomingWork{id: prefix + job.ID, lane: checkLane, run: decline})
			}
		}
	}
	inbox, err := r.desktop.listTaskQuestions(ws.entry, ws.folder.ID, agentapi.QuestionFilter{Inbox: true})
	for _, q := range inbox.Questions {
		if q.Kind == "status" || ((q.Kind == "" || q.Kind == "agent") && len(r.agents) > 0) {
			lane := checkLane
			if q.Kind != "status" {
				lane = modelLane
			}
			work = append(work, incomingWork{id: prefix + q.ID, lane: lane, run: func(ctx context.Context) error { return r.answer(ctx, ws, q) }})
		}
	}
	return work, err
}

// A program, a native check and a model turn can run concurrently. The least recently
// attempted jobs go first, so a missing input never starves another folder.
func (r folderReceiver) monitor(ctx context.Context) {
	ticker := time.NewTicker(5 * time.Second)
	defer ticker.Stop()
	var wg sync.WaitGroup
	defer wg.Wait()
	type finished struct {
		work incomingWork
		err  error
	}
	results := make(chan finished, 4)
	r.busy = make(map[receiverLane]bool)
	var sampler hostload.Sampler
	running := map[string]bool{}
	last := map[string]time.Time{}
	for {
		r.resources = sampler.Read(time.Now())
		work, err := r.collect(ctx)
		if err != nil && ctx.Err() == nil {
			log.Printf("agent receiver: %v", err)
		}
		slices.SortStableFunc(work, func(a, b incomingWork) int { return last[a.id].Compare(last[b.id]) })
		pending := map[string]bool{}
		for _, item := range work {
			pending[item.id] = true
			if ctx.Err() != nil || r.busy[item.lane] || running[item.id] || time.Since(last[item.id]) < 5*time.Second {
				continue
			}
			r.busy[item.lane] = true
			running[item.id] = true
			last[item.id] = time.Now()
			wg.Go(func() { results <- finished{item, item.run(ctx)} })
		}
		for id := range last {
			if !pending[id] {
				delete(last, id)
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		case result := <-results:
			delete(r.busy, result.work.lane)
			delete(running, result.work.id)
			var rejection *handoff.Rejection
			if result.err != nil && !errors.As(result.err, &rejection) && ctx.Err() == nil {
				log.Printf("agent receiver: %v", result.err)
			}
		}
	}
}
