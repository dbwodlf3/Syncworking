package desktop

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"log"
	"maps"
	"os"
	"path/filepath"
	"reflect"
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
	agents        []agentworker.Agent // Nil while nobody has looked for them.
	currentAgents func() []agentworker.Agent
	busy          map[receiverLane]bool
	resources     *hostload.Snapshot
}

type receiverLane int

const (
	checkLane receiverLane = iota // Short bookkeeping. It does not count as work.
	verifyLane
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
		return verifyLane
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
	d.mu.Lock()
	d.agentMonitor = monitor
	d.mu.Unlock()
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
	cpu := fmt.Sprintf("%s/%s, %d logical CPUs", runtime.GOOS, runtime.GOARCH, hostload.LogicalCPUs())
	services := []handoff.LocalService{{Name: "Syncworking", Kind: handoff.Verify, Capabilities: "SHA-256 and PNG verification. " + cpu, Tags: append(slices.Clone(tags), "sha256", "png")}}
	for _, a := range r.agents {
		services = append(services, handoff.LocalService{Name: a.Name, Kind: handoff.Review, Tags: append(slices.Clone(tags), a.Name), Capabilities: "Read-only review of up to 64 KiB of shared UTF-8 text. " + cpu,
			Review: func(ctx context.Context, packet handoff.ReviewPacket) (string, error) {
				return a.Text(ctx, "Review the supplied files against the requested criteria. Identify any assumptions or missing evidence.", packet)
			}})
	}
	return services
}

func (d *Desktop) programRoots(catalog projects.Catalog) []string {
	shares := catalog.SharedPaths()
	for _, entry := range catalog.Projects {
		shares = append(shares, d.projectManifestDir(entry))
	}
	return shares
}

func (d *Desktop) registeredProgramRoots() ([]string, error) {
	catalog, err := d.registry().Catalog()
	if err != nil {
		return nil, err
	}
	return d.programRoots(catalog), nil
}

// collect finds the work that is due. One reading of the project catalog
// serves all folders of a pass.
func (r *folderReceiver) collect(ctx context.Context) ([]incomingWork, error) {
	if r.currentAgents != nil {
		// Work of an earlier pass can still run and keeps the list it began with.
		pass := *r
		pass.agents = r.currentAgents()
		r = &pass
	}
	view, err := r.desktop.workspaces()
	if err != nil {
		return nil, err
	}
	var work []incomingWork
	services := r.services()
	loader := handoff.NewProgramLoader(r.state, r.desktop.programRoots(view.catalog))
	rejected := map[string][]handoff.ProfileProblem{}
	for _, entry := range view.catalog.Projects {
		checks, err := r.completionWork(ctx, entry)
		if err != nil && ctx.Err() == nil {
			log.Printf("task completion checks: %v", err)
		}
		work = append(work, checks...)
		records, _ := os.ReadDir(r.desktop.projectManifestDir(entry))
		for _, folder := range entry.Project.Folders {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			ws, problem := view.resolve(folder.Path)
			if problem != nil || ws.entry.ID != entry.ID || ws.folder.ID != folder.ID {
				continue
			}
			programs, problems, err := loader.Load(folder.ID)
			if len(problems) != 0 {
				rejected[folder.ID] = problems
			}
			items, err := r.folderWork(ctx, ws, records, slices.Concat(services, programs), r.state != "" && err == nil)
			work = append(work, items...)
			if err != nil && ctx.Err() == nil {
				log.Printf("agent receiver: %v", err)
			}
		}
	}
	r.desktop.setProfileProblems(rejected)
	return work, nil
}

// setProfileProblems keeps the rejected compute profiles by folder for the
// window, and logs them when they change.
func (d *Desktop) setProfileProblems(found map[string][]handoff.ProfileProblem) {
	d.mu.Lock()
	previous := d.profileProblems
	d.profileProblems = found
	d.mu.Unlock()
	for folder, problems := range found {
		if !reflect.DeepEqual(previous[folder], problems) {
			for _, problem := range problems {
				log.Printf("compute profile %v", problem)
			}
		}
	}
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

// occupied tells other PCs whether this one is working, in any project, or
// about to restart. The work can use the same GPU.
func (r *folderReceiver) occupied() bool {
	for lane := range r.busy {
		if lane != checkLane {
			return true
		}
	}
	return r.desktop.receiving.isClosed()
}

// folderWork offers the services and lists what is due for them. allPrograms
// tells that a compute service missing here is certainly not offered any more.
// The caller has just found the folder.
func (r *folderReceiver) folderWork(ctx context.Context, ws *taskWorkspace, records []os.DirEntry, services []handoff.LocalService, allPrograms bool) ([]incomingWork, error) {
	session := r.desktop.handoffSession(ws)
	session.Entries, session.State = records, r.state
	local := map[string]handoff.LocalService{}
	for _, p := range services {
		p.Busy = r.occupied()
		p.Resources = r.resources
		p.Indexed = func(f handoff.File) bool {
			return r.desktop.indexedArtifact(ws.entry, ws.folder, f, p.Kind == handoff.Review)
		}
		local[p.WorkerID(ws.folder.ID, r.secret)] = p
		if _, err := session.OfferLocal(r.secret, p); err != nil {
			log.Printf("offer of %s: %v", p.Kind, err)
		}
	}
	jobs, err := session.List(ctx, handoff.Filter{LocalOnly: true})
	if err != nil {
		return nil, err
	}
	prefix := ws.entry.ID + "/" + ws.folder.ID + "/"
	var work []incomingWork
	for _, job := range jobs.Handoffs {
		item := incomingWork{id: prefix + job.ID, lane: checkLane}
		p, offered := local[job.WorkerID]
		ended := job.Status == "completed" || job.Status == "declined"
		switch {
		case job.LocalRequester && job.Status == "completed" && len(job.OutputPaths) != 0 && job.Delivery == nil:
			item.run = func(ctx context.Context) error { return session.ConfirmDelivery(ctx, job.ID) }
		case job.InputsUnread():
			item.run = func(ctx context.Context) error { return session.CompareInputs(ctx, job.ID) }
		case job.LocalWorker && job.Unconfirmed():
			item.run = func(context.Context) error { return session.ConfirmCancelled(job.ID) }
		case ended || !job.LocalWorker || !(job.Due() || job.AppStopping):
			continue
		case offered:
			if !job.AppStopping || job.Status == "working" {
				item.lane = serviceLane(p)
			}
			item.run = func(ctx context.Context) error { return session.Receive(ctx, r.secret, p, job.ID) }
		case job.Service == handoff.Review && job.Status == "working" && r.agents != nil:
			item.run = func(context.Context) error { return session.SuspendReview(job.ID) }
		case allPrograms && job.NeedsProgram():
			item.run = func(context.Context) error { return session.DeclineWithdrawn(r.secret, job.ID) }
		default:
			continue
		}
		work = append(work, item)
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

// removeLeftovers runs once, before anything else uses the private directory. A
// result can belong to a project whose file cannot be read now.
func (r *folderReceiver) removeLeftovers() {
	if r.state == "" {
		return
	}
	view, err := r.desktop.workspaces()
	if err != nil || len(view.catalog.Unreadable) != 0 {
		return
	}
	folders := map[string]*handoff.Session{}
	for _, entry := range view.catalog.Projects {
		for _, folder := range entry.Project.Folders {
			folders[folder.ID] = nil
			if ws, problem := view.resolve(folder.Path); problem == nil {
				folders[folder.ID] = r.desktop.handoffSession(ws)
			}
		}
	}
	handoff.NewProgramLoader(r.state, r.desktop.programRoots(view.catalog)).RemoveLeftovers(folders)
}

const receiverInterval = 5 * time.Second

type attempt struct {
	at    time.Time
	delay time.Duration // Before the next attempt, after a failure.
}

func (a attempt) failed() attempt {
	a.delay = min(max(2*a.delay, receiverInterval), 5*time.Minute)
	return a
}

// A program, a native check and a model turn can run concurrently. The least recently
// attempted jobs go first, so a missing input never starves another folder.
func (r *folderReceiver) monitor(ctx context.Context) {
	r.removeLeftovers()
	ticker := time.NewTicker(receiverInterval)
	defer ticker.Stop()
	var wg sync.WaitGroup
	defer wg.Wait()
	type finished struct {
		work incomingWork
		err  error
	}
	results := make(chan finished, 8)
	r.busy = make(map[receiverLane]bool)
	running := map[string]bool{}
	last := map[string]attempt{}
	for {
		r.resources = r.desktop.load.Read(time.Now())
		work, err := r.collect(ctx)
		if err != nil && ctx.Err() == nil {
			log.Printf("agent receiver: %v", err)
		}
		slices.SortStableFunc(work, func(a, b incomingWork) int { return last[a.id].at.Compare(last[b.id].at) })
		if err == nil {
			maps.DeleteFunc(last, func(id string, _ attempt) bool {
				return !running[id] && !slices.ContainsFunc(work, func(item incomingWork) bool { return item.id == id })
			})
		}
		// Each item runs at most once per scan. A finished one makes room for
		// the next without another scan.
		start := func() {
			work = slices.DeleteFunc(work, func(item incomingWork) bool {
				if ctx.Err() != nil || r.busy[item.lane] || running[item.id] || time.Since(last[item.id].at) < last[item.id].delay || !r.desktop.receiving.enter(item.lane) {
					return false
				}
				r.busy[item.lane] = true
				running[item.id] = true
				last[item.id] = attempt{time.Now(), last[item.id].delay}
				wg.Go(func() { results <- finished{item, item.run(ctx)} })
				return true
			})
		}
		start()
		for scanned := true; scanned; {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				scanned = false
			case result := <-results:
				id := result.work.id
				delete(r.busy, result.work.lane)
				r.desktop.receiving.leave(result.work.lane)
				delete(running, id)
				var rejection *handoff.Rejection
				if result.err != nil && !errors.As(result.err, &rejection) && ctx.Err() == nil {
					log.Printf("agent receiver: %v", result.err)
					last[id] = last[id].failed()
				} else {
					last[id] = attempt{at: last[id].at}
				}
				start()
			}
		}
	}
}
