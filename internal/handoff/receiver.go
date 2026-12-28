package handoff

import (
	"bytes"
	"context"
	"errors"
	"image/png"
	"io"
	"os"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/dbwodlf3/Syncworking/internal/hostload"
	"github.com/dbwodlf3/Syncworking/internal/manifest"
)

// LocalService is installed on this computer. Peers can request only the
// services advertised by this installation.
type LocalService struct {
	Model                    *ModelService
	Name, Kind, Capabilities string
	Tags                     []string
	Indexed                  func(File) bool
	Review                   func(context.Context, ReviewPacket) (string, error)
	Program                  *Program
	Busy                     bool
	Resources                *hostload.Snapshot
}

type ReviewPacket struct {
	Question string            `json:"question"`
	Files    map[string]string `json:"files"`
}

func (p LocalService) key(folderID, secret string) string {
	if p.Model != nil {
		return manifest.ScopedID("agent-session-"+p.Model.Identity, folderID, secret)
	}
	if p.Program != nil {
		return manifest.ScopedID("program-"+p.Program.identity, folderID, secret)
	}
	return manifest.ScopedID("local-service-"+p.Kind+"-"+p.Name, folderID, secret)
}

// WorkerID is the public ID of this service's offer.
func (p LocalService) WorkerID(folderID, secret string) string {
	return manifest.ScopedID("worker", folderID, p.key(folderID, secret))
}

func (s *Session) OfferLocal(secret string, p LocalService) (Worker, error) {
	key := p.key(s.folderID, secret)
	w := Worker{Agent: p.Name, Service: p.Kind, Capabilities: p.Capabilities, Tags: p.Tags, Available: true, ExecutionSlot: "idle", Resources: p.Resources}
	if p.Busy {
		w.ExecutionSlot = "busy"
	}
	if p.Model != nil {
		w.Seat, w.Profile = &p.Model.Seat, p.Model.Profile
		w.Available = w.Seat.Status == "ready" || w.Seat.Status == "busy"
		if w.Seat.Status != "ready" {
			w.ExecutionSlot = "busy"
		}
		if w.Seat.Status == "ready" {
			w.ExecutionSlot = "idle"
		}
	}
	if p.Program != nil {
		if p.Program.Adapter != "" {
			w.App = p.Program.appOffer(appPublic(s.folderID, key))
		} else {
			w.Files = &p.Program.ProgramFiles
		}
	}
	return s.offer(key, w)
}

const reviewLimit = 64 << 10
const pngLimit = 32 << 20

var errDifferentInput = errors.New("the local input has changed or is still syncing")

// withinLimits covers the inputs that a built-in service reads into memory.
func (j Job) withinLimits() bool {
	remaining := int64(pngLimit)
	if j.Service == Review {
		remaining = reviewLimit
	} else if j.ExpectedPNG == nil {
		return true
	}
	for _, f := range j.Inputs {
		if remaining -= f.Bytes; remaining < 0 {
			return false
		}
	}
	return true
}

// Hash and use the same bytes. A synced file can be replaced between acceptance
// and review, including while the machine is offline.
func (s *Session) examine(ctx context.Context, job Job, p LocalService) (*Evidence, reason, error) {
	root, err := os.OpenRoot(s.root)
	if err != nil {
		return nil, reason{}, err
	}
	defer root.Close()
	evidence := &Evidence{}
	packet := ReviewPacket{Question: job.Instructions, Files: map[string]string{}}
	if job.Reply != "" {
		packet.Question += "\nRequester clarification: " + job.Reply
	}
	scratch := make([]byte, 256<<10)
	for _, expected := range job.Inputs {
		var data bytes.Buffer
		var content io.Writer
		if p.Kind == Review || job.ExpectedPNG != nil {
			content = &data
		}
		observed, err := readFingerprint(ctx, root, expected.Path, scratch, content, &expected)
		if err != nil || observed != expected {
			return nil, reason{}, errDifferentInput
		}
		evidence.Inputs = append(evidence.Inputs, observed)
		if p.Kind == Review {
			if !utf8.Valid(data.Bytes()) || bytes.IndexByte(data.Bytes(), 0) >= 0 {
				return nil, inputsNotText, nil
			}
			packet.Files[expected.Path] = data.String()
		}
		if job.ExpectedPNG != nil {
			config, err := png.DecodeConfig(bytes.NewReader(data.Bytes()))
			if err != nil {
				return evidence, pngUndecodable, nil
			}
			if size := (ImageSize{config.Width, config.Height}); size != *job.ExpectedPNG {
				evidence.PNG = &size
				return evidence, wrongPNGSize(size, *job.ExpectedPNG), nil
			}
			if _, err := png.Decode(bytes.NewReader(data.Bytes())); err != nil {
				return evidence, pngUndecodable, nil
			}
			evidence.PNG = job.ExpectedPNG
		}
	}
	if p.Kind == Review {
		if err := s.stillBound(); err != nil {
			return nil, reason{}, err
		}
		note, err := p.Review(ctx, packet)
		if err != nil || !textWithin(strings.TrimSpace(note), 2048) {
			return nil, reviewUnavailable, nil
		}
		return evidence, fixed("completed.review", strings.TrimSpace(note)), nil
	}
	return evidence, inputsVerified(evidence), nil
}

func (d Detail) retryIssue(now time.Time) bool {
	// Every attempt adds revisions. A lasting failure is tried less and less
	// often, until the first pause has grown 64 times.
	rested := func(first time.Duration) bool {
		return now.Sub(d.Report.UpdatedAt) >= first<<min(d.Report.Revision/4, 6)
	}
	switch d.Report.Code {
	case waitingInputs.code:
		return true
	case storageProblem.code: // The attempt can copy many gigabytes.
		if rested(time.Minute) {
			return true
		}
	case reviewUnavailable.code:
		if rested(5 * time.Minute) {
			return true
		}
	}
	return d.replied()
}

// replied tells whether the requester answered after the worker's last report.
func (d Detail) replied() bool {
	if seen := d.Report.ObservedReplyRevision; seen != nil {
		return d.Request.ReplyRevision > *seen
	}
	// Only legacy reports need a comparison across the two PCs' clocks.
	return d.Request.RepliedAt != nil && d.Request.RepliedAt.After(d.Report.UpdatedAt)
}

// inputsIndexed is a cheap test before the files are hashed.
func (p LocalService) inputsIndexed(job Job) bool {
	return !slices.ContainsFunc(job.Inputs, func(f File) bool { return p.Indexed == nil || !p.Indexed(f) })
}

// Receive resumes a nonterminal request from its persisted revision. A check
// with a definite result ends the request, also when the result is negative.
// Missing files and a provider outage are tried again.
func (s *Session) Receive(ctx context.Context, secret string, p LocalService, id string) error {
	key := p.key(s.folderID, secret)
	d, err := s.detail(id)
	if err != nil || terminalReport(d.Report.Status) || d.Request.Service != p.Kind || d.Request.WorkerID != p.WorkerID(s.folderID, secret) {
		return err
	}
	if p.Program != nil && p.Program.Adapter != "" {
		return s.receiveApp(ctx, key, p, d)
	}
	if p.Model != nil {
		return s.receiveModel(ctx, key, p, d)
	}
	if d.Report.Status == "issue" && !d.retryIssue(time.Now()) {
		return nil
	}
	if p.Program != nil {
		return s.receiveProgram(ctx, key, p, d)
	}
	progress := Progress{ID: id, WorkerKey: key, Revision: d.Report.Revision, observedReply: &d.Request.ReplyRevision}
	if !d.Request.withinLimits() {
		_, err = s.Report(ctx, progress.because(inputsTooLarge))
		return err
	}
	if !p.inputsIndexed(d.Request) {
		_, err = s.Report(ctx, progress.because(waitingInputs))
		return err
	}
	if d.Report.Status != "working" {
		report, err := s.Report(ctx, progress.because(checkingInputs))
		if errors.Is(err, errInputsPending) {
			_, err = s.Report(ctx, progress.because(waitingInputs))
			return err
		}
		if err != nil {
			return err
		}
		progress.Revision = report.Revision
	}
	evidence, outcome, err := s.examine(ctx, d.Request, p)
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if errors.Is(err, errDifferentInput) {
		outcome = waitingInputs
	} else if err != nil {
		return err
	}
	_, err = s.report(ctx, progress.because(outcome), evidence, nil)
	return err
}

// ConfirmDelivery publishes a requester-owned receipt when this particular
// worker revision and its exact output files have arrived locally.
func (s *Session) ConfirmDelivery(ctx context.Context, id string) error {
	request, err := s.job(id)
	if err != nil {
		return err
	}
	owner, err := manifest.LocalWriterID(s.directory)
	if err != nil || owner != request.Owner {
		return err
	}
	d, err := s.jobDetail(id, request)
	if err != nil || d.Delivery != nil || d.Report.Status != "completed" || len(d.Request.OutputPaths) == 0 {
		return err
	}
	if arrived, err := s.arrived(ctx, id, d.Report.Outputs); err != nil || !arrived {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	latest, err := s.detail(id)
	if err != nil || latest.Delivery != nil || latest.Report.Revision != d.Report.Revision || latest.Report.Status != "completed" || !slices.Equal(latest.Report.Outputs, d.Report.Outputs) {
		return err
	}
	return saveRecord(s, "delivery", id, storedRecord[Delivery]{Owner: owner, Value: Delivery{Revision: d.Report.Revision, VerifiedAt: time.Now().UTC(), Outputs: d.Report.Outputs}})
}
