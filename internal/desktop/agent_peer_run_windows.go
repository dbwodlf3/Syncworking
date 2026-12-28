package desktop

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"net/http"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/dbwodlf3/Syncworking/internal/agentapi"
	"github.com/dbwodlf3/Syncworking/internal/hostload"
	"github.com/dbwodlf3/Syncworking/internal/peerrun"
)

const (
	checkTime      = 5 * time.Second
	hintTime       = time.Second
	defaultRunTime = 30 * time.Minute

	// Codex gives up on a tool after a minute.
	agentWait    = 45 * time.Second
	maxAgentWait = 50 * time.Second
)

// Only the management token reaches these routes. None of them allows commands
// of another PC on this one, because agents have that token.
func (d *Desktop) registerPeerRunAPI(mux *http.ServeMux) {
	if !d.supportsPeerRuns() {
		return
	}
	const routes = "POST /api/v1/projects/{id}/folders/{folder}/run/"
	mux.HandleFunc(routes+"check_resources", peerRunEndpoint(d, d.checkResources))
	mux.HandleFunc(routes+"run_on_peer", peerRunEndpoint(d, d.runOnPeer))
	mux.HandleFunc(routes+"get_peer_run", peerRunEndpoint(d, d.getPeerRun))
	mux.HandleFunc(routes+"stop_peer_run", peerRunEndpoint(d, d.stopPeerRun))
}

func (d *Desktop) supportsPeerRuns() bool {
	return d.supervisedGuest == nil && d.nearby != nil
}

func peerRunEndpoint[In, Out any](d *Desktop, serve func(context.Context, *taskWorkspace, In) (Out, error)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		ws, ok := d.taskWorkspace(w, r)
		if !ok {
			return
		}
		var in In
		if !decodeAgentBody(w, r, 256<<10, &in) {
			writeAgentError(w, http.StatusBadRequest, "invalid_arguments")
			return
		}
		_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(maxAgentWait + 30*time.Second))
		out, err := serve(r.Context(), ws, in)
		if err != nil {
			writeAgentJSON(w, http.StatusConflict, map[string]string{"error": "project_operation_rejected", "message": err.Error()})
			return
		}
		writeAgentJSON(w, http.StatusOK, out)
	}
}

func (d *Desktop) checkResources(ctx context.Context, ws *taskWorkspace, _ struct{}) (agentapi.Resources, error) {
	here := d.load.Recent(time.Now())
	resources := agentapi.Resources{ThisPC: agentapi.PCResources{Load: here, ShortOf: here.Short()}}
	for _, run := range d.borrowed.of(ws.entry.ID, ws.folder.ID) {
		resources.Runs = append(resources.Runs, run.summary())
	}
	pcs, err := d.projectPCs(ws)
	if err != nil {
		resources.Advice = "Nothing is known about the other PCs, because " + err.Error() + "."
		return resources, nil
	}
	resources.OtherPCs = d.checkPCs(ctx, ws, pcs)
	resources.Advice = resourceAdvice(resources.ThisPC, resources.OtherPCs, pcs)
	return resources, nil
}

// checkPCs asks each PC for its load. The best one for a command comes first. A
// PC that does not answer now is no candidate, whatever it has offered before.
func (d *Desktop) checkPCs(ctx context.Context, ws *taskWorkspace, pcs []projectPC) []agentapi.PCResources {
	ctx, done := context.WithTimeout(ctx, checkTime)
	defer done()
	checks := make([]agentapi.PCResources, len(pcs))
	var wait sync.WaitGroup
	for i, pc := range pcs {
		checks[i] = agentapi.PCResources{DeviceID: pc.id, Device: pc.name, Commands: agentapi.CommandsUnavailable}
		if pc.peer == nil {
			checks[i].Problem = pc.problem
			continue
		}
		wait.Go(func() {
			connection, err := d.openPeerRun(ctx, *pc.peer, ws.offerTo(pc))
			if ctx.Err() != nil {
				err = errors.New("it did not answer in time; it may be very busy")
			}
			if err != nil {
				checks[i].Problem = err.Error()
				return
			}
			connection.conn.Close()
			check := connection.check
			checks[i].Load, checks[i].ShortOf, checks[i].MemoryMiB, checks[i].Running = check.Load, check.Load.Short(), check.MemoryMiB, check.Running
			switch {
			case check.Refuses != "":
				checks[i].Problem = refusalMessage(checks[i].Device, &peerrun.Refusal{Code: check.Refuses, Load: check.Load})
			case check.Allowed:
				checks[i].Commands = agentapi.CommandsAllowed
			default:
				checks[i].Commands = agentapi.CommandsNeedApproval
			}
		})
	}
	wait.Wait()
	order := []string{agentapi.CommandsAllowed, agentapi.CommandsNeedApproval, agentapi.CommandsUnavailable}
	slices.SortStableFunc(checks, func(a, b agentapi.PCResources) int {
		return cmp.Or(cmp.Compare(slices.Index(order, a.Commands), slices.Index(order, b.Commands)), b.Load.Compare(a.Load))
	})
	return checks
}

func (ws *taskWorkspace) offerTo(pc projectPC) runOffer {
	return runOffer{ws.entry.ID[:32], ws.folder.ID, pc.peer.self, pc.id}
}

func resourceAdvice(here agentapi.PCResources, others []agentapi.PCResources, pcs []projectPC) string {
	const enough = "This PC has enough to spare, so run commands here unless the user wants them elsewhere."
	if len(here.ShortOf) == 0 {
		return enough
	}
	short := "This PC is short of " + strings.Join(here.ShortOf, " and ")
	for _, pc := range others {
		if pc.Commands == agentapi.CommandsUnavailable || !roomier(here, pc) {
			continue
		}
		// Without device, run_on_peer keeps to the PCs that have allowed commands.
		advice := fmt.Sprintf("%s. Use run_on_peer with device=%q for heavy commands such as builds and test suites: that PC has about %.0f of its %d logical CPUs free and can give a command %d MiB of memory.",
			short, uniqueName(pcs, pc), pc.Load.FreeCPUs(), pc.Load.LogicalCPUs, pc.MemoryMiB)
		if pc.Commands == agentapi.CommandsNeedApproval {
			advice += " Its user is asked once whether this PC may run commands there, so tell the user before you start."
		}
		return advice
	}
	return short + ", and no other PC of the project has clearly more to spare for a command right now. Run fewer things at the same time, and tell the user if that is not enough."
}

// roomier tells whether a heavy command would clearly have more of what this
// PC is short of.
func roomier(here, there agentapi.PCResources) bool {
	if there.Load == nil || len(there.ShortOf) > 0 {
		return false
	}
	for _, what := range here.ShortOf {
		if what == "cpu" && there.Load.FreeCPUs() < 2*here.Load.FreeCPUs() {
			return false
		}
		if what == "memory" && there.MemoryMiB < max(2*freeMemory(here.Load), 2<<10) {
			return false
		}
	}
	return true
}

func freeMemory(l *hostload.Snapshot) uint64 {
	if l == nil || l.AvailableMemoryMiB == nil {
		return 0
	}
	return *l.AvailableMemoryMiB
}

// shortageHint is a sentence for the start of an agent's turn, when this PC is
// short of something and another one might help. It asks no other PC.
func (d *Desktop) shortageHint(ws *taskWorkspace, short []string) string {
	if !d.supportsPeerRuns() || len(short) == 0 {
		return ""
	}
	helped := make(chan bool, 1)
	go func() {
		pcs, err := d.projectPCs(ws)
		helped <- err == nil && slices.ContainsFunc(pcs, func(pc projectPC) bool { return pc.peer != nil })
	}()
	select {
	case possible := <-helped:
		if !possible {
			return ""
		}
	case <-time.After(hintTime):
		// The agent's turn cannot wait, and a PC this busy needs help the most.
	}
	return fmt.Sprintf("This PC is short of %s now. Before a build, a full test suite or another heavy command call check_resources, because another PC of this project may be able to run it.", strings.Join(short, " and "))
}

func (d *Desktop) runOnPeer(ctx context.Context, ws *taskWorkspace, in agentapi.StartPeerRun) (agentapi.PeerRun, error) {
	limit, err := agentWaitTime(in.WaitSeconds)
	if err != nil {
		return agentapi.PeerRun{}, err
	}
	// What comes before the command counts as well.
	until := time.Now().Add(limit)
	directory := filepath.FromSlash(in.Directory)
	if directory != "" && !filepath.IsLocal(filepath.Join(ws.relative, directory)) || strings.HasPrefix(directory, `\`) {
		return agentapi.PeerRun{}, errors.New("dir must lead to a directory of the shared folder, relative to your working directory")
	}
	request := runRequest{
		Shell: cmp.Or(in.Shell, peerrun.PowerShell), Command: in.Command, Directory: filepath.ToSlash(filepath.Join(ws.relative, directory)),
		Seconds: cmp.Or(in.TimeoutSeconds, int(defaultRunTime.Seconds())), Need: in.MinResources, IfReady: in.IfReady,
	}
	if err := (peerrun.Command{Shell: request.Shell, Line: request.Command}).Validate(); err != nil {
		return agentapi.PeerRun{}, err
	}
	if request.Seconds < 0 || request.Seconds > int(maxRunTime.Seconds()) || !in.MinResources.Valid() {
		return agentapi.PeerRun{}, fmt.Errorf("timeout_seconds must be 1 to %.0f and min_resources.cpu_idle_percent 0 to 100", maxRunTime.Seconds())
	}
	pcs, err := d.projectPCs(ws)
	if err != nil {
		return agentapi.PeerRun{}, err
	}
	var pc projectPC
	if in.Device == "" {
		pc, err = d.choosePC(ctx, ws, pcs, in)
	} else {
		pc, err = namedPC(pcs, in.Device)
		if err != nil && !ws.entry.CanManage() {
			err = fmt.Errorf("%w. This PC has joined the project, so it is connected only to the Manager's PC", err)
		}
	}
	if err != nil {
		return agentapi.PeerRun{}, err
	}
	run, err := d.startPeerRun(*pc.peer, ws.offerTo(pc), request, !in.SkipSync)
	if err != nil {
		return agentapi.PeerRun{}, err
	}
	run.wait(ctx, time.Until(until), true)
	if ctx.Err() != nil {
		run.stop(errRunStopped) // The agent has cancelled it.
	}
	return run.view(nil), nil
}

// choosePC returns the PC for a command when the agent has named none.
func (d *Desktop) choosePC(ctx context.Context, ws *taskWorkspace, pcs []projectPC, in agentapi.StartPeerRun) (projectPC, error) {
	best, err := bestPC(d.checkPCs(ctx, ws, pcs), pcs, in)
	if err != nil {
		return projectPC{}, err
	}
	return pcs[slices.IndexFunc(pcs, func(pc projectPC) bool { return pc.id == best.DeviceID })], nil
}

// bestPC returns the PC with the most to spare that already allows commands
// from this one and has what the agent asks for. When none has, the first one
// refuses the command and says why.
func bestPC(checks []agentapi.PCResources, pcs []projectPC, in agentapi.StartPeerRun) (best agentapi.PCResources, err error) {
	for _, check := range checks {
		if check.Commands != agentapi.CommandsAllowed || check.Load == nil || in.IfReady && len(check.ShortOf) > 0 {
			continue
		}
		// The sample is from just now, but the clocks of two PCs can differ.
		if check.Load.Meets(in.MinResources, check.Load.SampledAt, time.Minute) {
			return check, nil
		}
	}
	switch {
	case len(checks) == 0 || checks[0].Commands == agentapi.CommandsUnavailable:
		return best, errors.New("no other PC of this project can take commands now; check_resources has the reasons")
	case checks[0].Commands == agentapi.CommandsNeedApproval:
		reasons := "" // Of PCs that would take a command at another time.
		for _, check := range checks {
			if check.Commands == agentapi.CommandsUnavailable && check.Load != nil {
				reasons += " " + check.Problem
			}
		}
		return best, fmt.Errorf("no PC that has allowed commands from this one can take one now.%s Tell the user that a window on %q will ask, and try again with device=%q", reasons, checks[0].Device, uniqueName(pcs, checks[0]))
	}
	return checks[0], nil
}

// calledPCs returns the PCs that an agent can mean by a name.
func calledPCs(pcs []projectPC, name string) (found []projectPC) {
	isID := deviceIDPattern.MatchString(strings.ToUpper(name))
	for _, pc := range pcs {
		if strings.EqualFold(pc.id, name) {
			return []projectPC{pc}
		}
		if !isID && (strings.EqualFold(pc.name, name) || strings.EqualFold(pc.computer, name)) {
			found = append(found, pc)
		}
	}
	return found
}

// uniqueName is what leads an agent to exactly this PC.
func uniqueName(pcs []projectPC, pc agentapi.PCResources) string {
	if found := calledPCs(pcs, pc.Device); len(found) != 1 || found[0].id != pc.DeviceID {
		return pc.DeviceID
	}
	return pc.Device
}

func namedPC(pcs []projectPC, name string) (projectPC, error) {
	found := calledPCs(pcs, name)
	switch {
	case len(found) == 0:
		var names []string
		for _, pc := range pcs {
			names = append(names, strconv.Quote(pc.name))
		}
		return projectPC{}, fmt.Errorf("this project has no other PC called %q, only these: %s", name, cmp.Or(strings.Join(names, ", "), "none"))
	case len(found) > 1:
		return projectPC{}, fmt.Errorf("this project has several PCs called %q; use a device_id from check_resources", name)
	case found[0].peer == nil:
		return projectPC{}, fmt.Errorf("%q cannot run commands now. %s", found[0].name, found[0].problem)
	}
	return found[0], nil
}

func (d *Desktop) getPeerRun(ctx context.Context, ws *taskWorkspace, in agentapi.GetPeerRun) (agentapi.PeerRun, error) {
	limit, err := agentWaitTime(in.WaitSeconds)
	if err != nil {
		return agentapi.PeerRun{}, err
	}
	run, err := d.borrowed.find(ws.entry.ID, ws.folder.ID, in.RunID)
	if err != nil {
		return agentapi.PeerRun{}, err
	}
	run.wait(ctx, limit, true)
	return run.view(in.Offset), nil
}

func (d *Desktop) stopPeerRun(ctx context.Context, ws *taskWorkspace, in agentapi.StopPeerRun) (agentapi.PeerRun, error) {
	run, err := d.borrowed.find(ws.entry.ID, ws.folder.ID, in.RunID)
	if err != nil {
		return agentapi.PeerRun{}, err
	}
	run.stop(errRunStopped)
	run.wait(ctx, 5*time.Second, false)
	return run.view(nil), nil
}

func agentWaitTime(seconds *int) (time.Duration, error) {
	if seconds == nil {
		return agentWait, nil
	}
	if *seconds < 0 || *seconds > int(maxAgentWait/time.Second) {
		return 0, fmt.Errorf("wait_seconds must be 0 to %.0f", maxAgentWait.Seconds())
	}
	return time.Duration(*seconds) * time.Second, nil
}
