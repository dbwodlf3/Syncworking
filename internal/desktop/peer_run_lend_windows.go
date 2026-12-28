package desktop

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"path/filepath"
	"slices"
	"sync"
	"time"

	"github.com/dbwodlf3/Syncworking/internal/agentapi"
	"github.com/dbwodlf3/Syncworking/internal/hostload"
	"github.com/dbwodlf3/Syncworking/internal/lan"
	"github.com/dbwodlf3/Syncworking/internal/peerrun"
	"github.com/dbwodlf3/Syncworking/internal/projects"
)

const (
	maxLentRuns  = 4
	maxRunTime   = 6 * time.Hour
	questionTime = 5 * time.Minute  // Enough to walk to this PC.
	askAgain     = 10 * time.Minute // After a question that nobody answered.
	filesTime    = 15 * time.Minute // For large files, as long as they come in.
	idleTime     = 30 * time.Second // Without anything coming in.
	resultsTime  = 15 * time.Minute // To read what the command has written.

	// In MiB.
	leastRunMemory  = 1 << 10
	leastFreeMemory = 2 << 10
)

// Why this PC does not run a command.
const (
	refusedInvalid    = "invalid_request"
	refusedDenied     = "approval_denied"
	refusedUnanswered = "approval_unanswered"
	refusedBusy       = "busy"
	refusedNotReady   = "not_ready"
	refusedFiles      = "files_missing"
	refusedElevated   = "runs_as_administrator"
	refusedStopped    = "stopped"
	refusedFailed     = "start_failed"
	refusedUpdating   = "restarts_for_update"
)

// peerChanged also tells an agent that nobody has refused the command.
const peerChanged = "the project or the connection between the PCs has changed. Try again"

var (
	errRunTime      = errors.New("the time limit ran out")
	errRunWithdrawn = errors.New("the person at that PC stopped it or withdrew the permission")
)

// lending runs commands for project members whom the person at this PC allows.
type lending struct {
	// decisions is held while an answer is checked and saved, and by those who
	// remove a project or a member until that is done. It comes before the locks
	// of a session. Nobody waits for a person with it.
	decisions sync.Mutex
	// saving is held only while a decision is saved or forgotten, so whoever
	// withdraws one never waits long.
	saving sync.Mutex

	mu         sync.Mutex
	runs       []*lentRun
	lastID     int
	question   *openQuestion
	ended      int                  // Questions that are over.
	unanswered map[string]time.Time // By device.
	abandoned  map[string]int       // Questions in a row that a device no longer waited for.

	// Replaced in tests.
	elevated func() bool
	sample   func() *hostload.Snapshot
	find     func(offer runOffer, nearby, address string) (secretPeer, bool)
	ask      func(ctx context.Context, title, question string) consent
	execute  func(context.Context, peerrun.Command, uint64, io.Writer) (peerrun.Exit, error)
}

// openQuestion is the one window that asks about commands now. It closes when
// nobody waits for the answer any more.
type openQuestion struct {
	entry, device string
	closes        time.Time
	ctx           context.Context
	stop          context.CancelFunc
	waiting       int
	answered      chan struct{}
	refusal       string // Why nothing is allowed, once answered.
	withdrawn     bool   // No answer allows anything any more.
}

type lentRun struct {
	id                           int
	entry, device, name, command string
	phase                        runPhase
	started                      time.Time
	stop                         context.CancelCauseFunc
}

type runPhase int

const (
	runUndecided runPhase = iota // It takes no place from the others.
	runAdmitted
	runStarted
	runEnded // The other PC still gets its results.
)

// add registers a request, so that a withdrawal ends it from now on.
func (l *lending) add(run *lentRun) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	waiting := 0
	for _, r := range l.runs {
		if r.phase == runUndecided && r.device == run.device {
			waiting++
		}
	}
	if waiting >= maxLentRuns {
		return false
	}
	l.lastID++
	run.id = l.lastID
	l.runs = append(l.runs, run)
	return true
}

// admit gives an allowed command one of the places. A device that nobody has
// allowed cannot take them from the others.
func (l *lending) admit(run *lentRun) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.taken() >= maxLentRuns {
		return false
	}
	run.phase = runAdmitted
	return true
}

func (l *lending) taken() (places int) {
	for _, run := range l.runs {
		if run.phase == runAdmitted || run.phase == runStarted {
			places++
		}
	}
	return places
}

func (l *lending) begin(run *lentRun) {
	l.mu.Lock()
	defer l.mu.Unlock()
	run.phase, run.started = runStarted, time.Now()
}

func (l *lending) end(run *lentRun) {
	l.mu.Lock()
	defer l.mu.Unlock()
	run.phase = runEnded
}

func (l *lending) remove(run *lentRun) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.runs = slices.DeleteFunc(l.runs, func(r *lentRun) bool { return r == run })
}

// stop ends the commands of a device, or of all devices of the project without
// one. A command that has not started yet and an open question count as well.
// An id picks one command.
func (l *lending) stop(entry, device string, id int) {
	l.mu.Lock()
	defer l.mu.Unlock()
	for _, run := range l.runs {
		if run.entry == entry && (device == "" || run.device == device) && (id == 0 || run.id == id) {
			run.stop(errRunWithdrawn)
		}
	}
	if q := l.question; q != nil && q.entry == entry && (device == "" || q.device == device) && id == 0 {
		q.withdrawn = true
		q.stop()
	}
}

func (l *lending) isWithdrawn(question *openQuestion) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return question.withdrawn
}

// asAdministrator tells whether commands would get rights that a normal start of
// the app does not have.
func (l *lending) asAdministrator() bool {
	if l.elevated != nil {
		return l.elevated()
	}
	return runsAsAdministrator()
}

func (l *lending) count() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.taken()
}

// active tells whether a command that the person has allowed still needs this
// PC, or whether they are being asked about one.
func (l *lending) active() bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.question != nil || slices.ContainsFunc(l.runs, func(run *lentRun) bool { return run.phase != runUndecided })
}

// paused tells whether nobody has answered a question about the device lately.
// Asking again at once would only pile up windows. The caller holds the lock.
func (l *lending) paused(device string) bool { return time.Since(l.unanswered[device]) < askAgain }

func (l *lending) pausedFor(device string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.paused(device)
}

func (d *Desktop) registerRunInbox(mux *http.ServeMux) {
	mux.HandleFunc("POST "+runCheckRoute, d.receiveRun)
	mux.HandleFunc("POST "+runStartRoute, d.receiveRun)
}

func (d *Desktop) receiveRun(w http.ResponseWriter, r *http.Request) {
	request, status := readRun(w, r)
	if status != http.StatusOK {
		w.WriteHeader(status)
		return
	}
	find := d.lent.find
	if find == nil {
		find = d.borrower
	}
	nearby := directPeerID(r.TLS.PeerCertificates[0])
	if d.nearby.address(nearby, time.Now()) == "" {
		w.WriteHeader(runUnseen)
		return
	}
	peer, ok := find(request.Offer, nearby, r.RemoteAddr)
	// On a busy PC that can take longer than the server allows for an answer.
	_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(5 * time.Second))
	if !ok {
		w.WriteHeader(http.StatusForbidden)
		return
	}
	if r.URL.Path == runCheckRoute {
		d.answerRunCheck(w, r, peer, request.Offer)
		return
	}
	d.serveRun(w, r, peer, request, func() bool {
		current, ok := find(request.Offer, nearby, r.RemoteAddr)
		return ok && current == peer
	})
}

// borrower finds the project member that asks from the LAN. Its address can
// differ from the one that the sync engine uses, on a PC with two adapters.
func (d *Desktop) borrower(offer runOffer, nearby, address string) (secretPeer, bool) {
	ip, _, err := net.SplitHostPort(address)
	if err != nil || !lan.IsPeerIPv4(ip, lan.Addresses()) {
		return secretPeer{}, false
	}
	return d.inboundPeer(offer, nearby)
}

func (d *Desktop) lenderLoad(now time.Time) *hostload.Snapshot {
	if d.lent.sample != nil {
		return d.lent.sample()
	}
	return d.load.Recent(now)
}

func (d *Desktop) answerRunCheck(w http.ResponseWriter, r *http.Request, peer secretPeer, offer runOffer) {
	decision, decided := d.runDecision(peer, offer.From)
	check := runCheck{Allowed: decision.Allowed, Running: d.lent.count(), Load: d.lenderLoad(time.Now())}
	check.MemoryMiB = lendableMemory(check.Load)
	switch {
	case d.lent.asAdministrator():
		check.Refuses = refusedElevated
	case decided && !decision.Allowed:
		check.Refuses = refusedDenied
	case !decided && d.lent.pausedFor(offer.From):
		check.Refuses = refusedUnanswered
	case d.receiving.isClosed():
		check.Refuses = refusedUpdating
	case check.Running >= maxLentRuns:
		check.Refuses = refusedBusy
	case check.MemoryMiB == 0:
		check.Refuses = refusedNotReady
	}
	signed, err := json.Marshal(offer)
	if err != nil {
		w.WriteHeader(http.StatusInternalServerError)
		return
	}
	proof, err := runProof(r.TLS, runLender, signed)
	if err != nil || check.Lender.sign(peer.profile, offer.To, proof) != nil {
		w.WriteHeader(http.StatusInternalServerError)
		return
	}
	writeAgentJSON(w, http.StatusOK, check)
}

// serveRun answers with frames until the command has ended. The other PC stops
// it by closing the connection, which ends the context of the request.
func (d *Desktop) serveRun(w http.ResponseWriter, r *http.Request, peer secretPeer, request runRequest, connected func() bool) {
	w.Header().Set("Content-Type", "application/x-ndjson")
	w.Header().Set("Connection", "close")
	answer := http.NewResponseController(w)
	frames := peerrun.NewSender(func(line []byte) error {
		_ = answer.SetWriteDeadline(time.Now().Add(peerrun.Lost))
		if _, err := w.Write(line); err != nil {
			return err
		}
		return answer.Flush()
	}, request.Shell)
	ctx, stop := context.WithCancelCause(r.Context())
	defer stop(nil)
	finished, kept := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(kept)
		if err := frames.Keep(finished); err != nil {
			stop(err)
		}
	}()
	run := &lentRun{entry: peer.entry, device: request.Offer.From, name: peer.name, command: request.Command, stop: stop}
	defer d.lent.remove(run)
	last := d.lend(ctx, run, frames, peer, request, connected)
	close(finished)
	<-kept
	if frames.Finish(last) != nil || last.Results == nil || last.Results.Sequence == 0 {
		return // There is nothing to fetch.
	}
	// The other PC closes the connection once it has the results. Until then,
	// this one must neither go to sleep nor restart for an update.
	defer keepAwake()()
	select {
	case <-ctx.Done():
	case <-peer.session.done:
	case <-time.After(receivingTime):
	}
}

// lend runs one command and returns the last frame of the answer. connected
// tells whether the device is still a member on the same LAN. Only this
// goroutine owns the command. Whoever wants to end it calls stop and does not
// wait, because the answer needs locks that they may hold.
func (d *Desktop) lend(ctx context.Context, run *lentRun, frames *peerrun.Sender, peer secretPeer, request runRequest, connected func() bool) peerrun.Frame {
	refuse := func(code, detail string) peerrun.Frame {
		if cause := context.Cause(ctx); cause != nil {
			code, detail = refusedStopped, cause.Error()
		}
		return peerrun.Frame{Refused: &peerrun.Refusal{Code: code, Detail: detail}}
	}
	command := peerrun.Command{Shell: request.Shell, Line: request.Command}
	if err := command.Validate(); err != nil {
		return refuse(refusedInvalid, err.Error())
	}
	directory, err := filepath.Localize(request.Directory)
	if err != nil || request.Seconds <= 0 || request.Seconds > int(maxRunTime/time.Second) || request.Sequence < 0 || !request.Need.Valid() {
		return refuse(refusedInvalid, "check the directory, the time limit and the resource minimums")
	}
	limit := time.Duration(request.Seconds) * time.Second
	if d.lent.asAdministrator() {
		return refuse(refusedElevated, "")
	}
	device, folder := request.Offer.From, projects.Folder{ID: request.Offer.Folder, Path: peer.path}
	if !d.lent.add(run) {
		return refuse(refusedBusy, "")
	}
	ended := make(chan struct{})
	defer close(ended)
	go func() {
		select {
		case <-peer.session.done:
			run.stop(errProjectClosed)
		case <-ended:
		}
	}()

	// From here on a withdrawal also ends this run. A later check of the
	// decision would leave a gap between the two.
	switch decision, decided := d.runDecision(peer, device); {
	case decision.Allowed:
	case decided:
		return refuse(refusedDenied, "")
	default:
		switch code := d.askToLend(ctx, frames, peer, request, connected); code {
		case "":
		case refusedStopped:
			return refuse(code, peerChanged)
		case refusedFailed:
			return refuse(code, "it could not save what its user has decided")
		default:
			return refuse(code, "")
		}
	}
	if !d.lent.admit(run) {
		return refuse(refusedBusy, "")
	}
	// A restart closes the receiver before it looks for admitted commands, so one
	// of the two sees the other.
	if d.receiving.isClosed() {
		return refuse(refusedUpdating, "")
	}
	defer keepAwake()()
	var started peerrun.Started
	if request.Share {
		_ = frames.Send(peerrun.Frame{Waiting: peerrun.WaitFiles})
		waiting, done := context.WithTimeoutCause(ctx, filesTime, errFilesStalled)
		err = peer.session.awaitRules(waiting, folder)
		var lack folderLack
		if err == nil {
			lack, err = peer.session.awaitFolder(waiting, folderWait{folder: folder, device: device, sequence: request.Sequence}, idleTime, func(l folderLack) {
				_ = frames.Send(peerrun.Frame{Waiting: peerrun.WaitFiles, Missing: l.count(), Files: l.files()})
			})
		}
		done()
		if err != nil {
			detail := ""
			if !errors.Is(err, errFilesStalled) {
				detail = err.Error()
			}
			last := refuse(refusedFiles, detail)
			last.Refused.Missing, last.Refused.Files = lack.count(), lack.files()
			return last
		}
		// Mostly directories that still have ignored files, such as caches.
		// They would otherwise block every later command.
		started.Kept, started.Changing = some(lack.kept), some(lack.restless)
	}
	if ctx.Err() != nil || !connected() {
		return refuse(refusedStopped, peerChanged)
	}
	if !isWorkspaceDirectory(folder.Path, directory) {
		return refuse(refusedInvalid, fmt.Sprintf("that PC's copy of the folder has no directory %q", request.Directory))
	}
	command.Dir = filepath.Join(folder.Path, directory)
	now := time.Now()
	load := d.lenderLoad(now)
	memory := lendableMemory(load)
	if memory == 0 || request.IfReady && len(load.Short()) > 0 || !load.Meets(request.Need, now, time.Minute) {
		last := refuse(refusedNotReady, "")
		last.Refused.Load = load
		return last
	}
	started.Load, started.MemoryLimitMiB = load, memory
	if err := frames.Send(peerrun.Frame{Started: &started}); err != nil || ctx.Err() != nil {
		return refuse(refusedStopped, peerChanged)
	}
	running, done := context.WithTimeoutCause(ctx, limit, errRunTime)
	defer done()
	execute := d.lent.execute
	if execute == nil {
		execute = peerrun.Execute
	}
	d.lent.begin(run)
	exit, err := execute(running, command, memory<<20, frames)
	d.lent.end(run)
	ending := &peerrun.Ending{
		Reason: agentapi.RunExited, Code: exit.Code, Seconds: time.Since(run.started).Seconds(), CPUSeconds: exit.CPUSeconds,
		PeakMemoryMiB: exit.PeakMemory >> 20, MemoryLimited: exit.MemoryLimited, Left: some(exit.Left),
	}
	if err != nil {
		switch context.Cause(running) {
		case nil:
			return refuse(refusedFailed, shortReason(err.Error()))
		case errRunTime:
			ending.Reason = agentapi.RunTimedOut
		default:
			ending.Reason, ending.Detail = agentapi.RunStopped, context.Cause(running).Error()
		}
	}
	_ = frames.Finish(peerrun.Frame{Ended: ending})
	results := &peerrun.Results{}
	if request.Share {
		publishing, done := context.WithTimeoutCause(ctx, resultsTime, errEngineBusy)
		defer done()
		sequence, unread, err := peer.session.publishFolder(publishing, folder)
		if results.Sequence, results.Unread = sequence, some(unread); err != nil {
			results.Problem = err.Error()
		}
	}
	return peerrun.Frame{Results: results}
}

// lendableMemory is what a command can use, in MiB. The person at this PC keeps
// a part. Zero means that there is too little to start anything.
func lendableMemory(load *hostload.Snapshot) uint64 {
	if load == nil || load.AvailableMemoryMiB == nil {
		return 0
	}
	keep := max(leastFreeMemory, load.TotalMemoryMiB/10)
	if *load.AvailableMemoryMiB < keep+leastRunMemory {
		return 0
	}
	return *load.AvailableMemoryMiB - keep
}

// askToLend asks the person at this PC. It returns why the command cannot run,
// or nothing when they allow it. One answer counts for all commands of the
// device that wait for it.
func (d *Desktop) askToLend(ctx context.Context, frames *peerrun.Sender, peer secretPeer, request runRequest, connected func() bool) string {
	device, l := request.Offer.From, &d.lent
	l.mu.Lock()
	for seen := -1; ; l.mu.Lock() {
		if closing := l.question; closing != nil && closing.ctx.Err() != nil {
			// Nobody waits for the answer any more, but Windows still shows the window.
			l.mu.Unlock()
			select {
			case <-closing.answered:
				continue
			case <-ctx.Done():
				return refusedStopped
			}
		}
		if seen == l.ended {
			break
		}
		// An answer to another command can have been saved since this one has
		// looked for a decision.
		seen = l.ended
		l.mu.Unlock()
		if decision, decided := d.runDecision(peer, device); decision.Allowed {
			return ""
		} else if decided {
			return refusedDenied
		}
	}
	question := l.question
	switch {
	case question != nil && (question.entry != peer.entry || question.device != device):
		l.mu.Unlock()
		return refusedBusy
	case question == nil && l.paused(device):
		l.mu.Unlock()
		return refusedUnanswered
	case question == nil:
		question = l.open(peer.entry, device)
		go func() {
			defer keepAwake()() // Until the person has come.
			refusal := d.decide(question, peer, request.Offer, request.Command, connected)
			l.mu.Lock()
			defer l.mu.Unlock()
			if l.unanswered == nil {
				l.unanswered, l.abandoned = make(map[string]time.Time), make(map[string]int)
			}
			// An answer that cannot be saved would only bring back the window.
			if l.abandoned[device]++; refusal != refusedUnanswered && refusal != refusedFailed {
				delete(l.abandoned, device)
			} else if question.ctx.Err() != context.Canceled || l.abandoned[device] == 3 {
				// An agent can stop its command and start a better one. A PC that
				// goes on like that could open window after window.
				l.unanswered[device] = time.Now()
				delete(l.abandoned, device)
			}
			l.close(question, refusal)
		}()
	}
	question.waiting++
	l.mu.Unlock()
	defer func() {
		l.mu.Lock()
		defer l.mu.Unlock()
		if question.waiting--; question.waiting == 0 {
			question.stop()
		}
	}()
	_ = frames.Send(peerrun.Frame{Waiting: peerrun.WaitApproval, Seconds: int(time.Until(question.closes).Seconds())})
	select {
	case <-question.answered:
		return question.refusal
	case <-ctx.Done():
		return refusedStopped
	}
}

// open claims the one window, and close frees it. The caller holds the lock.
func (l *lending) open(entry, device string) *openQuestion {
	closes := time.Now().Add(questionTime)
	ctx, stop := context.WithDeadline(context.Background(), closes)
	l.question = &openQuestion{entry: entry, device: device, closes: closes, ctx: ctx, stop: stop, answered: make(chan struct{})}
	return l.question
}

func (l *lending) close(question *openQuestion, refusal string) {
	l.question, question.refusal = nil, refusal
	l.ended++
	question.stop()
	close(question.answered)
}

// decide asks about a device and saves the answer. Without a command the person
// at this PC has opened the window. It returns why nothing is allowed.
func (d *Desktop) decide(open *openQuestion, peer secretPeer, offer runOffer, command string, connected func() bool) (refusal string) {
	ask := d.lent.ask
	if ask == nil {
		ask = askHere
	}
	question := d.labels().commands
	answer := ask(open.ctx, question.title, question.text(peer, offer, command, open.closes))
	if answer == unanswered {
		return refusedUnanswered
	}
	if open.ctx.Err() != nil {
		return refusedStopped
	}
	d.lent.decisions.Lock()
	defer d.lent.decisions.Unlock()
	// The device can have left the project while the question was open. A denial
	// counts even if only the connection is gone. Otherwise a device could bring
	// back the window again and again.
	if answer == granted && !connected() {
		return refusedStopped
	}
	d.lent.saving.Lock()
	defer d.lent.saving.Unlock()
	// This can have taken longer than the question was open. The answer came in
	// time, so only a withdrawal takes it back.
	if d.lent.isWithdrawn(open) {
		return refusedStopped
	}
	if err := saveRunDecision(peer, offer.From, answer == granted); err != nil {
		log.Printf("saving a decision about commands of another PC: %v", err)
		return refusedFailed
	}
	if answer != granted {
		return refusedDenied
	}
	return ""
}
