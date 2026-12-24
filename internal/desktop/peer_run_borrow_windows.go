package desktop

import (
	"context"
	"crypto/rand"
	"crypto/tls"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/dbwodlf3/Syncworking/internal/agentapi"
	"github.com/dbwodlf3/Syncworking/internal/peerrun"
	"github.com/dbwodlf3/Syncworking/internal/projects"
	"golang.org/x/sys/windows"
)

const (
	maxBorrowedRuns = 8
	maxEndedRuns    = 20
	keptOutput      = 1 << 20
	receivingTime   = time.Hour // For large files, as long as they come in.
	receivingIdle   = 10 * time.Second
	unreadTime      = 10 * time.Minute // An update waits for the agent so long.
)

var (
	errRunStopped = errors.New("it was stopped from this PC")
	errNoInbox    = fmt.Errorf("Syncworking on this PC cannot use TCP %d, because another program or another Windows user has it", directInvitePort)
)

// borrowing has the commands that this PC has started on others.
type borrowing struct {
	mu      sync.Mutex
	runs    []*borrowedRun       // The oldest first.
	hurried map[*syncSession]int // Runs that wait for this engine.

	// Replaced in tests.
	members func(*taskWorkspace) ([]projectPC, error)
	dial    func(secretPeer) (*tls.Conn, error)
}

// projectPC is another PC of a project. Without a peer, problem tells why it
// cannot be reached for commands.
type projectPC struct {
	id, name, computer string
	peer               *secretPeer
	problem            string
}

func (d *Desktop) projectPCs(ws *taskWorkspace) ([]projectPC, error) {
	if d.borrowed.members != nil {
		return d.borrowed.members(ws)
	}
	app, members, err := d.lockDirectMembers(ws.entry.ID, ws.folder.ID)
	if errors.Is(err, errPeerDesktopOffline) {
		return nil, errors.New("this project is not open on this PC; ask the user to open it in Syncworking")
	}
	if err != nil {
		var request *url.Error
		if errors.As(err, &request) {
			err = request.Err // Without the internal address.
		}
		return nil, fmt.Errorf("this PC's sync engine did not answer (%w); try again", err)
	}
	defer app.mu.Unlock()
	var pcs []projectPC
	for _, member := range members {
		pc := projectPC{id: member.ID, name: memberName(member), computer: member.Name}
		if peer, ok := app.directPeer(ws.entry.ID, ws.folder.ID, member.ID, members); ok {
			pc.peer = &peer
		} else {
			pc.problem = unreachable(member)
		}
		pcs = append(pcs, pc)
	}
	return pcs, nil
}

func unreachable(member Peer) string {
	switch {
	case member.Replaced:
		return "It is not connected. Its PC seems to have joined this project again as another device."
	case !member.Connected:
		return "It is not connected."
	case !member.DirectLAN:
		return "It is connected, but not directly over the LAN."
	default:
		return "It is connected, but this PC does not find Syncworking's desktop app there. Commands need the app for Windows on both PCs, and UDP 5353 between them."
	}
}

type borrowedRun struct {
	id, entry string
	offer     runOffer
	request   runRequest
	started   time.Time
	stop      context.CancelCauseFunc

	mu      sync.Mutex
	state   agentapi.PeerRun
	told    bool      // The agent knows that a person has to answer.
	keep    time.Time // Until then, for an agent that has not read the end yet.
	output  *peerrun.Output
	changed chan struct{} // Closed at the next change of the state.
}

func (b *borrowing) add(run *borrowedRun) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	active, ended := 0, 0
	for _, r := range b.runs {
		if !r.active() {
			ended++
			continue
		}
		active++
		// An agent that has lost the answer would run a build twice at once.
		if r.entry == run.entry && r.offer == run.offer && r.request.Shell == run.request.Shell &&
			r.request.Command == run.request.Command && r.request.Directory == run.request.Directory {
			return fmt.Errorf("this command already runs there as run_id %s; follow it with get_peer_run, or end it with stop_peer_run first", r.id)
		}
	}
	if active >= maxBorrowedRuns {
		return fmt.Errorf("%d commands from this PC already run on others; wait for one or stop it", active)
	}
	b.runs = slices.DeleteFunc(b.runs, func(r *borrowedRun) bool {
		if ended < maxEndedRuns || r.active() {
			return false
		}
		ended--
		return true
	})
	b.runs = append(b.runs, run)
	return nil
}

func (b *borrowing) find(entry, folder, id string) (*borrowedRun, error) {
	for _, run := range b.of(entry, folder) {
		if run.id == id {
			return run, nil
		}
	}
	return nil, errors.New("this folder has no such run; Syncworking forgets the oldest ones, and all when it restarts")
}

// of returns the runs of a folder, the latest first.
func (b *borrowing) of(entry, folder string) (runs []*borrowedRun) {
	b.mu.Lock()
	defer b.mu.Unlock()
	for _, run := range slices.Backward(b.runs) {
		if run.entry == entry && run.offer.Folder == folder {
			runs = append(runs, run)
		}
	}
	return runs
}

// peerRunsActive tells whether a restart would end a command that this PC runs
// for another or has started there, or would lose what an agent has not read.
func (d *Desktop) peerRunsActive() bool {
	d.borrowed.mu.Lock()
	defer d.borrowed.mu.Unlock()
	return d.lent.active() || slices.ContainsFunc(d.borrowed.runs, (*borrowedRun).wanted)
}

func (r *borrowedRun) wanted() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.state.Active() || time.Now().Before(r.keep)
}

func (r *borrowedRun) active() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.state.Active()
}

func (r *borrowedRun) update(change func(*agentapi.PeerRun)) {
	r.mu.Lock()
	defer r.mu.Unlock()
	change(&r.state)
	if !r.state.Active() {
		r.keep = time.Now().Add(unreadTime)
	}
	close(r.changed)
	r.changed = make(chan struct{})
}

func (r *borrowedRun) print(text string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.output.Append(text)
}

func (r *borrowedRun) summary() agentapi.PeerRunSummary {
	r.mu.Lock()
	defer r.mu.Unlock()
	return agentapi.PeerRunSummary{
		RunID: r.id, Device: r.state.Device, Directory: r.state.Directory, Command: fmt.Sprintf("%.200s", r.request.Command),
		Status: r.state.Status, ExitCode: r.state.ExitCode, StartedAt: r.started.UTC().Truncate(time.Second),
	}
}

// view returns the state with a part of the output: from offset, or its end. An
// agent that waits for a long build reads the state many times, so that has
// only the latest lines.
func (r *borrowedRun) view(offset *int64) agentapi.PeerRun {
	const whole, latest = 16 << 10, 2 << 10
	r.mu.Lock()
	defer r.mu.Unlock()
	view := r.state
	r.told = r.told || view.Status == agentapi.RunNeedsApproval
	switch {
	case offset != nil:
		view.Output, view.OutputStart = r.output.From(*offset, whole)
	case view.Active():
		view.Output, view.OutputStart = r.output.Tail(latest)
	default:
		view.Output, view.OutputStart = r.output.Tail(whole)
	}
	if !view.Active() {
		r.keep = time.Time{}
	}
	view.NextOffset, view.OutputSize = view.OutputStart+int64(len(view.Output)), r.output.Size()
	if view.Seconds == 0 {
		view.Seconds = time.Since(r.started).Round(time.Second).Seconds()
	}
	if view.Status == agentapi.RunRunning {
		view.Message = strings.TrimSpace(view.Message + " It goes on. Follow it with get_peer_run, and do not change files that it reads or writes until it has ended.")
	}
	return view
}

// wait returns when the run has ended or after the time limit. With tell it also
// returns when a person has to approve the run and the agent does not know yet.
func (r *borrowedRun) wait(ctx context.Context, limit time.Duration, tell bool) {
	timer := time.NewTimer(limit)
	defer timer.Stop()
	for {
		r.mu.Lock()
		over, changed := !r.state.Active() || tell && !r.told && r.state.Status == agentapi.RunNeedsApproval, r.changed
		r.mu.Unlock()
		if over {
			return
		}
		select {
		case <-changed:
		case <-timer.C:
			return
		case <-ctx.Done():
			return
		}
	}
}

// startPeerRun starts a command and does not wait for it. With share, the
// command sees what is saved here now, and its results come back.
func (d *Desktop) startPeerRun(peer secretPeer, offer runOffer, request runRequest, share bool) (*borrowedRun, error) {
	id := make([]byte, 6)
	_, _ = rand.Read(id)
	request.Share = share
	ctx, stop := context.WithCancelCause(context.Background())
	run := &borrowedRun{
		id: hex.EncodeToString(id), entry: peer.entry, offer: offer, request: request, started: time.Now(), stop: stop,
		output: peerrun.NewOutput(keptOutput), changed: make(chan struct{}),
	}
	run.state = agentapi.PeerRun{RunID: run.id, DeviceID: offer.To, Device: peer.name, Directory: request.Directory, Status: agentapi.RunSendingFiles}
	if err := d.borrowed.add(run); err != nil {
		return nil, err
	}
	go func() {
		defer stop(nil)
		// The other PC ends the command when this one goes to sleep.
		defer keepAwake()()
		go func() {
			select {
			case <-peer.session.done:
				stop(errProjectClosed)
			case <-ctx.Done():
			}
		}()
		status, message := d.followPeerRun(ctx, run, peer)
		run.update(func(s *agentapi.PeerRun) {
			s.Status, s.Message = status, strings.TrimSpace(message)
			if s.Seconds == 0 {
				s.Seconds = max(time.Since(run.started).Round(100*time.Millisecond), 100*time.Millisecond).Seconds()
			}
		})
	}()
	return run, nil
}

// followPeerRun returns how the run has ended and what an agent should know.
func (d *Desktop) followPeerRun(ctx context.Context, run *borrowedRun, peer secretPeer) (status, message string) {
	// A member chooses its name, which could otherwise read like advice from here.
	name := strconv.Quote(peer.name)
	failed := func(status, message string) (string, string) {
		switch cause := context.Cause(ctx); cause {
		case nil:
			return status, message
		case errRunTime:
			return agentapi.RunTimedOut, "The command took too long, and " + name + " did not end it."
		default:
			return agentapi.RunStopped, "The command has ended, because " + cause.Error() + "."
		}
	}
	lost := "The connection to " + name + " was lost. That PC ends the command when it notices, which can take a minute."
	folder, request := projects.Folder{ID: run.offer.Folder, Path: peer.path}, run.request
	relax := d.borrowed.hurry(peer.session)
	defer func() { relax() }()
	var notes string
	var before map[string]neededFile // What was missing here before the command.
	if request.Share {
		slow := time.AfterFunc(2*time.Second, func() {
			run.update(func(s *agentapi.PeerRun) {
				if s.Status == agentapi.RunSendingFiles {
					s.Message = "The command has not started yet, because this PC's sync engine is still reading the shared folder or receiving files."
				}
			})
		})
		reading, done := context.WithTimeoutCause(ctx, filesTime, errEngineBusy)
		sequence, unread, err := peer.session.publishFolder(reading, folder)
		if err == nil {
			before, err = peer.session.missing(reading, folder.ID)
		}
		done()
		slow.Stop()
		if err != nil {
			return failed(agentapi.RunRefused, "The command did not start, because this PC's sync engine could not read the shared folder: "+err.Error()+
				". Try again, or use skip_sync=true if the command does not need your latest files.")
		}
		request.Sequence = sequence
		if len(unread) > 0 {
			notes = fmt.Sprintf("This PC's sync engine could not read %d files%s, mostly because a program has them open. %s has an older version of them or none. ", len(unread), suchAs(unread), name)
		}
	}
	// The other PC ends the command in time, but this one does not rely on it.
	longest := questionTime + filesTime + time.Duration(request.Seconds)*time.Second + resultsTime + receivingTime + time.Minute
	ctx, done := context.WithTimeoutCause(ctx, longest, errRunTime)
	defer done()
	connection, err := d.openPeerRun(ctx, peer, run.offer)
	if err != nil {
		return failed(agentapi.RunRefused, "The command did not start: "+err.Error())
	}
	defer connection.conn.Close()
	frames, err := connection.start(ctx, request)
	if errors.Is(err, peerrun.ErrLost) {
		return failed(agentapi.RunLost, lost)
	}
	if err != nil {
		return failed(agentapi.RunRefused, "The command did not start: "+err.Error())
	}
	started := false
	defer func() {
		if started && status != agentapi.RunExited {
			message = strings.TrimSpace(message) + " A file that the command was writing just then can be incomplete on every PC."
		}
	}()
	var refused *peerrun.Refusal
	var ended *peerrun.Ending
	results := &peerrun.Results{}
	broken := peerrun.Receive(frames, func() { _ = connection.conn.SetDeadline(time.Now().Add(peerrun.Lost)) }, func(f peerrun.Frame) {
		switch {
		case f.Output != "":
			run.print(f.Output)
		case f.Waiting == peerrun.WaitApproval:
			closes := time.Now().Add(time.Duration(min(max(f.Seconds, 0), int(questionTime.Seconds()))) * time.Second)
			run.update(func(s *agentapi.PeerRun) {
				s.Status = agentapi.RunNeedsApproval
				s.Message = fmt.Sprintf("Tell the user now: a window on %s asks to allow commands from this PC. It closes at %s. Then follow this run with get_peer_run.",
					name, closes.Format(time.TimeOnly))
			})
		case f.Waiting == peerrun.WaitFiles:
			run.update(func(s *agentapi.PeerRun) {
				s.Status, s.Message = agentapi.RunSendingFiles, ""
				if f.Missing > 0 {
					s.Message = fmt.Sprintf("%d files are still on their way to %s%s.", f.Missing, name, suchAs(f.Files))
				}
			})
		case f.Started != nil && !started:
			started = true
			relax()
			if len(f.Started.Kept) > 0 {
				notes += fmt.Sprintf("%s could not delete what is deleted here%s. ", name, suchAs(f.Started.Kept))
			}
			if len(f.Started.Changing) > 0 {
				notes += fmt.Sprintf("Some files change here faster than they arrive%s. %s has an older version of them or none. ", suchAs(f.Started.Changing), name)
			}
			run.update(func(s *agentapi.PeerRun) {
				s.Status, s.Message, s.MemoryLimitMiB = agentapi.RunRunning, strings.TrimSpace(notes), f.Started.MemoryLimitMiB
			})
		case f.Refused != nil:
			refused = f.Refused
		case f.Ended != nil:
			relax()
			relax = d.borrowed.hurry(peer.session)
			ended = f.Ended
			run.update(func(s *agentapi.PeerRun) {
				if ended.Reason == agentapi.RunExited {
					s.ExitCode = &ended.Code
				}
				s.Seconds, s.CPUSeconds, s.PeakMemoryMiB = ended.Seconds, ended.CPUSeconds, ended.PeakMemoryMiB
				s.Status, s.Message = agentapi.RunReceivingFiles, "The command has ended. Files that it has written are on their way to this PC."
			})
		case f.Results != nil:
			results = f.Results
		}
	})
	switch {
	case context.Cause(ctx) != nil && (ended == nil || ended.Reason == agentapi.RunStopped):
		// The other PC can only tell that this one has closed the connection.
		return failed(agentapi.RunLost, lost)
	case refused != nil:
		return agentapi.RunRefused, refusalMessage(peer.name, refused)
	case ended == nil || !slices.Contains([]string{agentapi.RunExited, agentapi.RunTimedOut, agentapi.RunStopped}, ended.Reason):
		return failed(agentapi.RunLost, lost)
	case ended.Reason == agentapi.RunTimedOut:
		message = "The time limit ended the command. "
	case ended.Reason == agentapi.RunStopped:
		message = "The command was stopped on " + name + said(ended.Detail) + ". Ask the user before you start it again. "
	case ended.MemoryLimited && ended.Code != 0:
		message = name + " could not lend as much memory as the command needed. "
	}
	if ended.Reason == agentapi.RunExited && len(ended.Left) > 0 {
		message += "Programs that the command has not waited for have ended with it" + suchAs(ended.Left) + ". "
		if request.Shell == peerrun.PowerShell {
			message += "PowerShell does not wait for programs with windows, but cmd does. "
		}
	}
	message += notes
	if request.Share {
		var lack folderLack
		if broken == nil && results.Sequence > 0 {
			receiving, done := context.WithTimeout(ctx, receivingTime)
			defer done()
			wait := folderWait{folder: folder, device: run.offer.To, sequence: results.Sequence, results: true, before: before}
			lack, broken = peer.session.awaitFolder(receiving, wait, receivingIdle, func(l folderLack) {
				run.update(func(s *agentapi.PeerRun) {
					s.Message = fmt.Sprintf("The command has ended. %d files that it has written are on their way to this PC%s.", l.count(), suchAs(l.files()))
				})
			})
		}
		switch {
		case lack.count() > 0:
			message += fmt.Sprintf("%d files that the command has written are not on this PC yet%s. ", lack.count(), suchAs(lack.files()))
		case broken != nil || ended.Reason == agentapi.RunStopped:
			message += "Files that the command has written may still be on their way to this PC. "
		case results.Problem != "":
			message += "Files that the command has written may be missing here, because " + name + " could not read its copy of the folder" + said(results.Problem) + ". "
		}
		if len(results.Unread) > 0 {
			message += fmt.Sprintf("%s could not read some files after the command%s, mostly because a program has them open there. This PC has an older version of them or none. ", name, suchAs(results.Unread))
		}
		if len(lack.kept) > 0 {
			message += fmt.Sprintf("This PC could not delete what the command has deleted%s.", suchAs(lack.kept))
		}
	}
	return ended.Reason, message
}

// suchAs quotes some names, because an agent could take a text of another PC for
// a message of Syncworking.
func suchAs(names []string) string {
	if len(names) == 0 {
		return ""
	}
	var shown []string
	for _, name := range names[:min(5, len(names))] {
		name, _ = quote(name, 300)
		shown = append(shown, name)
	}
	return ", such as " + strings.Join(shown, ", ")
}

func said(detail string) string {
	if detail == "" {
		return ""
	}
	detail, _ = quote(detail, 300)
	return ", which says " + detail
}

// hurry lets the engine compete with the programs of this PC until the returned
// function is called. It normally runs below them, and a PC that sends its work
// to another one has no CPU left for that.
func (b *borrowing) hurry(session *syncSession) (relax func()) {
	change := func(by int) {
		b.mu.Lock()
		defer b.mu.Unlock()
		if b.hurried == nil {
			b.hurried = make(map[*syncSession]int)
		}
		b.hurried[session] += by
		class := uint32(windows.NORMAL_PRIORITY_CLASS)
		if b.hurried[session] == 0 {
			delete(b.hurried, session)
			class = windows.BELOW_NORMAL_PRIORITY_CLASS
		}
		if session.process != nil {
			_ = session.process.WithHandle(func(engine uintptr) { _ = windows.SetPriorityClass(windows.Handle(engine), class) })
		}
	}
	change(1)
	return sync.OnceFunc(func() { change(-1) })
}

// openPeerRun connects to a project device that has proved who it is. The
// connection closes when ctx ends.
func (d *Desktop) openPeerRun(ctx context.Context, peer secretPeer, offer runOffer) (*runConnection, error) {
	dial := d.borrowed.dial
	if dial == nil {
		dial = func(peer secretPeer) (*tls.Conn, error) {
			inbox := d.nearby.direct.Load() // Its certificate proves which PC asks.
			if inbox == nil {
				return nil, errNoInbox
			}
			return dialDirectInbox(net.JoinHostPort(peer.address, strconv.Itoa(directInvitePort)), peer.nearbyID, inbox.cert)
		}
	}
	conn, err := dial(peer)
	if err == errNoInbox {
		return nil, err
	}
	if err != nil {
		return nil, fmt.Errorf("cannot reach %q. Syncworking must be running there, and its firewall must allow TCP %d on the LAN", peer.name, directInvitePort)
	}
	context.AfterFunc(ctx, func() { conn.Close() })
	connection, err := openRun(ctx, conn, peer.profile, offer)
	if err != nil {
		conn.Close()
		return nil, err
	}
	return connection, nil
}

func refusalMessage(device string, r *peerrun.Refusal) string {
	device = strconv.Quote(device)
	switch r.Code {
	case refusedDenied:
		return "The user of " + device + " does not allow commands from this PC. Only they can change that, in the project's member list in Syncworking there."
	case refusedUnanswered:
		return "Nobody has answered the question on " + device + ". The user can allow this PC in the project's member list in Syncworking there. Then try again."
	case refusedBusy:
		return device + " already runs as many commands as it accepts, or asks its user about another PC. Try again later."
	case refusedNotReady:
		message := device + " has too little to spare right now"
		if l := r.Load; l != nil && l.CPUIdlePercent != nil && l.AvailableMemoryMiB != nil {
			message += fmt.Sprintf(" (CPU %d%% idle, %d MiB of memory free)", *l.CPUIdlePercent, *l.AvailableMemoryMiB)
		}
		return message + "."
	case refusedFiles:
		message := "The command did not start, because " + device + " does not get your latest files" + said(r.Detail)
		if r.Missing > 0 {
			message += fmt.Sprintf(". %d are missing%s", r.Missing, suchAs(r.Files))
		}
		return message + ". Try again, or use skip_sync=true if the command does not need them."
	case refusedElevated:
		return "Syncworking on " + device + " runs as administrator and does not accept commands then. The user has to restart it normally."
	case refusedUpdating:
		return device + " restarts for an update soon and takes no new commands until then. Try again in a few minutes."
	case refusedStopped:
		return "The command was stopped before it started on " + device + said(r.Detail) + "."
	case refusedFailed:
		return "The command could not start on " + device + said(r.Detail) + "."
	case refusedInvalid:
		return "The command did not start on " + device + said(r.Detail) + "."
	default:
		return device + " refused the command for a reason that this version of Syncworking does not know. Update Syncworking on both PCs."
	}
}
