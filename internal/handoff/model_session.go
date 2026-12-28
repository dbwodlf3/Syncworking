package handoff

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path"
	"reflect"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/dbwodlf3/Syncworking/internal/manifest"
)

// ModelService never crosses the network. Only the seat, profile, tags and
// capabilities are public. Reserve holds the slot until publication finishes.
type ModelService struct {
	Identity     string
	Profile      AgentProfile
	Seat         SessionSeat
	Directory    string
	Timeout      time.Duration
	AllowHelpers bool
	Allowed      func() bool
	Reserve      func() (release func(), ok bool)
	GPU          func(context.Context) GPUReading
	Run          func(context.Context, ModelTurn) (string, error)
}

type ModelTurn struct {
	Title        string            `json:"title"`
	Instructions string            `json:"instructions"`
	Files        map[string]string `json:"files"`
	OutputName   string            `json:"output_name"`
	Question     string            `json:"previous_question,omitempty"`
	Reply        string            `json:"requester_reply,omitempty"`
	CanAsk       bool              `json:"can_ask"`
	CanDelegate  bool              `json:"can_delegate"`
	Advice       string            `json:"specialist_result,omitempty"`
}

const sessionInputLimit = 128 << 10
const sessionOutputLimit = 256 << 10

func (s *Session) DeclineSession(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	job, err := s.job(id)
	if err != nil || job.Value.Service != ModelSession {
		return err
	}
	return s.conclude(id, sessionDisabled)
}

// Withdraw local offers immediately when an account is removed. Peers that
// lose their connection expire the last advertisement in the usual way.
func (s *Session) WithdrawAbsentSessions(local map[string]LocalService) error {
	owner, err := manifest.LocalWriterID(s.directory)
	if err != nil || owner == "" {
		return err
	}
	var updateErr error
	err = s.eachWorker(func(rec storedRecord[Worker]) {
		if rec.Owner != owner || rec.Value.Service != ModelSession || !rec.Value.Available {
			return
		}
		if _, ok := local[rec.Value.ID]; ok {
			return
		}
		s.mu.Lock()
		defer s.mu.Unlock()
		rec.Value.Available = false
		rec.Value.UpdatedAt = time.Now().UTC()
		if rec.Value.Seat != nil {
			rec.Value.Seat.Status = "paused"
		}
		if e := writeRecord(s, "worker", rec.Value.ID, rec); e != nil {
			updateErr = e
		}
	})
	return errors.Join(err, updateErr)
}

func (s *Session) modelInput(ctx context.Context, d Detail, p LocalService) (ModelTurn, error) {
	job := d.Request
	turn := ModelTurn{Title: job.Title, Instructions: job.Instructions, OutputName: path.Base(job.OutputPaths[0]), Files: map[string]string{},
		Reply: job.Reply, CanAsk: job.Session.Depth == 1 && job.ReplyRevision < 3 && p.Model.Seat.Remaining > 1,
		CanDelegate: job.Session.AllowHelper && p.Model.AllowHelpers && p.Model.Seat.Remaining > 1}
	if job.ReplyRevision != 0 {
		turn.Question = d.Report.Note
	}
	total := int64(0)
	for _, f := range job.Inputs {
		if f.Bytes > sessionInputLimit-total {
			return turn, inputsTooLarge
		}
		total += f.Bytes
	}
	if !p.inputsIndexed(job) {
		return turn, waitingInputs
	}
	root, err := os.OpenRoot(s.root)
	if err != nil {
		return turn, waitingInputs
	}
	defer root.Close()
	buf := make([]byte, 64<<10)
	for _, f := range job.Inputs {
		var content bytes.Buffer
		actual, err := readFingerprint(ctx, root, f.Path, buf, &content, &f)
		if err != nil || actual != f {
			return turn, waitingInputs
		}
		if !utf8.Valid(content.Bytes()) || bytes.IndexByte(content.Bytes(), 0) >= 0 {
			return turn, inputsNotText
		}
		turn.Files[f.Path] = content.String()
	}
	return turn, nil
}

func (s *Session) receiveModel(ctx context.Context, key string, p LocalService, d Detail) error {
	job, m := d.Request, p.Model
	progress := Progress{ID: job.ID, WorkerKey: key, Revision: d.Report.Revision}
	report := func(why reason) error {
		r, err := s.Report(ctx, progress.because(why))
		if err == nil {
			progress.Revision = r.Revision
		}
		return err
	}
	if job.Session == nil || job.WorkerProfile != m.Profile || job.WorkerAgent != p.Name || !m.Allowed() || m.Timeout <= 0 || job.ReplyRevision > 3 {
		return report(sessionDisabled)
	}
	if d.Report.Status == "working" {
		// The monitor does not start the same ID twice. A previous process died.
		return report(sessionStopped)
	}
	if m.Seat.free(0) == 0 {
		return report(sessionBusy)
	}
	if d.Report.Status == "issue" && !d.retryIssue(time.Now()) {
		return nil
	}
	if job.Session.Depth == 2 && !s.hasActiveParent(job) {
		if time.Since(job.CreatedAt) < 30*time.Second {
			return nil
		}
		return report(sessionDisabled)
	}
	if time.Since(job.CreatedAt) > 24*time.Hour || job.CreatedAt.After(time.Now().Add(6*time.Minute)) {
		return report(sessionTimeout)
	}
	turn, err := s.modelInput(ctx, d, p)
	if err != nil {
		if errors.Is(err, waitingInputs) && time.Since(job.CreatedAt) > 10*time.Minute {
			return report(sessionTimeout)
		}
		if why, ok := errors.AsType[reason](err); ok {
			return report(why)
		}
		return err
	}
	if s.LocalResources != nil {
		now := time.Now()
		load := s.LocalResources()
		if load == nil || len(load.Short()) != 0 || !load.Meets(job.Session.minimums(), now, offerLifetime) {
			return report(sessionBusy)
		}
	}
	if job.Session.MinVRAM != 0 && (m.GPU == nil || !m.GPU(ctx).Meets(job.Session.MinVRAM, time.Now())) {
		return report(sessionBusy)
	}
	release, ok := m.Reserve()
	if !ok {
		return report(sessionBusy)
	}
	defer release()
	if err := report(sessionStarting); err != nil {
		if errors.Is(err, errInputsPending) {
			return report(waitingInputs)
		}
		return err
	}
	live, cancel := context.WithTimeout(ctx, m.Timeout)
	var watching sync.WaitGroup
	active := func() bool {
		if live.Err() != nil || !m.Allowed() || s.stillBound() != nil {
			return false
		}
		current, err := s.detail(job.ID)
		return err == nil && current.Report.Status == "working" && reflect.DeepEqual(current.Request, job) && s.hasActiveParent(job)
	}
	watching.Go(func() {
		tick := time.NewTicker(time.Second)
		defer tick.Stop()
		for {
			select {
			case <-live.Done():
				return
			case <-tick.C:
				if !active() {
					cancel()
					return
				}
			}
		}
	})
	defer func() { cancel(); watching.Wait() }()
	if !active() {
		return report(sessionDisabled)
	}
	result, err := m.Run(live, turn)
	if err == nil && turn.CanDelegate && strings.HasPrefix(result, "HELP ") {
		turn.CanDelegate = false
		turn.Advice = "No specialist available. Finish the work yourself."
		if err := report(sessionWaiting); err != nil {
			return err
		}
		if answer := s.specialist(live, key, job, strings.TrimPrefix(result, "HELP ")); answer != "" {
			turn.Advice = answer
		}
		if active() {
			if err := report(sessionStarting); err != nil {
				return err
			}
			result, err = m.Run(live, turn)
		}
	}
	switch {
	case errors.Is(live.Err(), context.DeadlineExceeded):
		return report(sessionTimeout)
	case !active():
		return report(sessionStopped)
	case err != nil || !textWithin(result, sessionOutputLimit) || !utf8.ValidString(result) || strings.ContainsRune(result, 0) || strings.HasPrefix(result, "HELP "):
		return report(sessionFailed)
	case strings.HasPrefix(result, "QUESTION "):
		question := strings.TrimSpace(strings.TrimPrefix(result, "QUESTION "))
		if !turn.CanAsk || !textWithin(question, 2048) {
			return report(sessionFailed)
		}
		_, err = s.Report(ctx, Progress{ID: job.ID, WorkerKey: key, Revision: progress.Revision, Status: "issue", Note: question})
		return err
	}
	// The model only returns text. It never chooses a shared destination.
	dir, err := os.MkdirTemp(m.Directory, "result-")
	if err != nil {
		return report(sessionFailed)
	}
	defer os.RemoveAll(dir)
	work, err := s.openProgramWorkspace(dir, nil)
	if err != nil {
		return report(sessionFailed)
	}
	defer work.close()
	work.revoked = func() bool { return !active() }
	if err := work.work.WriteFile(turn.OutputName, []byte(result), 0600); err != nil {
		return report(sessionFailed)
	}
	files, err := work.publish(live, job.ID, []string{turn.OutputName})
	if errors.Is(err, resultExists) {
		return report(resultExists)
	}
	if err != nil || !active() {
		return report(sessionFailed)
	}
	done := Progress{ID: job.ID, WorkerKey: key, Revision: progress.Revision, Status: "completed", Note: "Result: " + job.OutputPaths[0]}
	_, err = s.report(live, done, &Evidence{Inputs: job.Inputs}, files)
	return err
}

func (s Catalog) hasActiveParent(job Job) bool {
	if job.Session.Depth == 1 {
		return true
	}
	parent, err := s.job(job.Session.ParentID)
	if err != nil || parent.Value.Session == nil || !parent.Value.Session.AllowHelper || parent.Value.Session.RootID != job.Session.RootID ||
		parent.Value.Session.Depth != 1 || !slices.Equal(parent.Value.Inputs, job.Inputs) {
		return false
	}
	own, err := s.job(job.ID)
	if err != nil || own.Owner != parent.Target {
		return false
	}
	d, err := s.detail(job.Session.ParentID)
	return err == nil && d.Report.Status == "working"
}

// A child can ask for one specialist, never an arbitrary program, path or
// account. A specialist gets at most the same shared inputs as the parent.
func (s *Session) specialist(ctx context.Context, key string, parent Job, raw string) string {
	var helper struct {
		Title        string   `json:"title"`
		Instructions string   `json:"instructions"`
		Tags         []string `json:"tags"`
	}
	if json.Unmarshal([]byte(raw), &helper) != nil || !textWithin(helper.Instructions, 4096) || ctx.Err() != nil {
		return ""
	}
	links, _ := s.readyPeers(true)
	offers, err := s.WorkerOffers(ctx, WorkerFilter{}, links)
	if err != nil {
		return ""
	}
	ref := "specialist"
	link := &SessionLink{RootID: parent.Session.RootID, RootTitle: parent.Session.RootTitle, ParentID: parent.ID, Ref: ref, Depth: 2, Reason: "helper"}
	request := Request{RequestKey: s.sessionKey(key, parent.ID), Profile: parent.WorkerProfile, Agent: parent.WorkerAgent, Title: helper.Title,
		Instructions: helper.Instructions, Requirements: "Return review.md", Service: ModelSession, IfReady: true,
		RequiredTags: helper.Tags, InputPaths: fileNames(parent.Inputs), managed: link, resultName: "review.md"}
	candidate, found := chooseSeat(offers.Workers, links, request, nil, nil, false)
	if !found {
		return ""
	}
	request.WorkerID = candidate.ID
	job, err := s.Request(ctx, request)
	if err != nil {
		return ""
	}
	finished := false
	defer func() {
		if !finished {
			_, _ = s.Cancel(context.Background(), CancelRequest{RequestKey: request.RequestKey})
		}
	}()
	if !slices.Equal(job.Inputs, parent.Inputs) {
		return ""
	}
	end, _ := ctx.Deadline()
	deadline := time.NewTimer(time.Until(end) / 2)
	defer deadline.Stop()
	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return ""
		case <-deadline.C:
			return ""
		case <-tick.C:
			d, err := s.detail(job.ID)
			if err != nil || d.Report.Status == "declined" || d.Report.Status == "issue" && d.Report.Code == "" {
				return ""
			}
			if d.Report.Status != "completed" || len(d.Report.Outputs) != 1 {
				continue
			}
			finished = true
			expected := d.Report.Outputs[0]
			if expected.Bytes > sessionOutputLimit {
				return ""
			}
			root, err := os.OpenRoot(s.root)
			if err != nil {
				return ""
			}
			var text bytes.Buffer
			got, err := readFingerprint(ctx, root, expected.Path, make([]byte, 64<<10), &text, &expected)
			root.Close()
			if err == nil && got == expected && utf8.Valid(text.Bytes()) {
				return text.String()
			}
		}
	}
}
