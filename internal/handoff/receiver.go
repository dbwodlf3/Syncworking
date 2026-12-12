package handoff

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image/png"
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
	if p.Program != nil {
		return programKey(folderID, secret, p.Program.identity)
	}
	return manifest.ScopedID("local-service-"+p.Kind+"-"+p.Name, folderID, secret)
}

func (s *Session) OfferLocal(secret string, p LocalService) (Worker, error) {
	key := p.key(s.folderID, secret)
	w := Worker{Agent: p.Name, Service: p.Kind, Capabilities: p.Capabilities, Tags: p.Tags, Available: true, ExecutionSlot: "idle", Resources: p.Resources}
	if p.Busy {
		w.ExecutionSlot = "busy"
	}
	if p.Program != nil {
		if p.Program.Adapter != "" {
			w.App = p.Program.appOffer(appPublic(s.folderID, key))
		} else {
			w.Files = &p.Program.ProgramFiles
		}
	}
	return s.offer(key, w, p.Program)
}

const reviewLimit = 64 << 10
const pngLimit = 32 << 20
const providerUnavailable = "The local review agent is unavailable. The receiver will retry."
const waitingInputs = "Waiting for the exact input files to arrive on the receiving PC."

var errDifferentInput = errors.New("the local input has changed or is still syncing")

// Hash and use the same bytes. A synced file can be replaced between acceptance
// and review, including while the machine is offline.
func (s *Session) examine(ctx context.Context, job Job, p LocalService) (*Evidence, string, error) {
	root, err := os.OpenRoot(s.root)
	if err != nil {
		return nil, "", err
	}
	defer root.Close()
	evidence := &Evidence{}
	packet := ReviewPacket{Question: job.Instructions, Files: map[string]string{}}
	if job.Reply != "" {
		packet.Question += "\nRequester clarification: " + job.Reply
	}
	remaining := int64(reviewLimit)
	scratch := make([]byte, 256<<10)
	for _, expected := range job.Inputs {
		var data bytes.Buffer
		var observed File
		if p.Kind == Review || job.ExpectedPNG != nil {
			if (p.Kind == Review && expected.Bytes > remaining) || (job.ExpectedPNG != nil && expected.Bytes > pngLimit) {
				return nil, "The inputs exceed the local service's size limit.", nil
			}
			observed, err = readFingerprint(ctx, root, expected.Path, scratch, &data, &expected)
		} else {
			observed, err = readFingerprint(ctx, root, expected.Path, scratch, nil, &expected)
		}
		if err != nil || observed != expected {
			return nil, "", errDifferentInput
		}
		evidence.Inputs = append(evidence.Inputs, observed)
		if p.Kind == Review {
			if !utf8.Valid(data.Bytes()) || bytes.IndexByte(data.Bytes(), 0) >= 0 {
				return nil, "Text review requires UTF-8 input files.", nil
			}
			remaining -= observed.Bytes
			packet.Files[expected.Path] = data.String()
		}
		if job.ExpectedPNG != nil {
			config, err := png.DecodeConfig(bytes.NewReader(data.Bytes()))
			if err != nil || config.Width != job.ExpectedPNG.Width || config.Height != job.ExpectedPNG.Height {
				return nil, "The PNG header does not match the requested dimensions.", nil
			}
			if _, err := png.Decode(bytes.NewReader(data.Bytes())); err != nil {
				return nil, "The PNG image could not be fully decoded.", nil
			}
			evidence.PNG = &ImageSize{Width: config.Width, Height: config.Height}
		}
	}
	if p.Kind == Review {
		if !s.stillBound() {
			return nil, "", &Rejection{FolderChanged, "the shared folder changed before the review"}
		}
		note, err := p.Review(ctx, packet)
		if err != nil || !textWithin(strings.TrimSpace(note), 2048) {
			return nil, providerUnavailable, nil
		}
		return evidence, strings.TrimSpace(note), nil
	}
	note := fmt.Sprintf("Verified size and SHA-256 for %d input file(s) on the receiving PC.", len(evidence.Inputs))
	if evidence.PNG != nil {
		note += fmt.Sprintf(" Decoded the %d × %d PNG.", evidence.PNG.Width, evidence.PNG.Height)
	}
	return evidence, note, nil
}

func (d Detail) retryIssue(now time.Time) bool {
	if d.Report.Note == waitingInputs || (d.Report.Note == providerUnavailable && now.Sub(d.Report.UpdatedAt) >= 5*time.Minute) {
		return true
	}
	if seen := d.Report.ObservedReplyRevision; seen != nil {
		return d.Request.ReplyRevision > *seen
	}
	// Only legacy reports need a comparison across the two PCs' clocks.
	return d.Request.RepliedAt != nil && d.Request.RepliedAt.After(d.Report.UpdatedAt)
}

// Receive resumes a nonterminal request from its persisted revision. Issues
// with the evidence wait for a clarification. A provider outage retries.
func (s *Session) Receive(ctx context.Context, secret string, p LocalService, id string) error {
	key := p.key(s.folderID, secret)
	d, err := s.detail(id)
	if err != nil || terminalReport(d.Report.Status) || d.Request.Service != p.Kind || d.Request.WorkerID != manifest.ScopedID("worker", s.folderID, key) {
		return err
	}
	if p.Program != nil && p.Program.Adapter != "" {
		return s.receiveApp(ctx, key, p, d)
	}
	if d.Report.Status == "issue" && !d.retryIssue(time.Now()) {
		return nil
	}
	if p.Program != nil {
		return s.receiveProgram(ctx, key, p, d)
	}
	progress := Progress{ID: id, WorkerKey: key, Revision: d.Report.Revision, observedReply: &d.Request.ReplyRevision,
		Status: "working", Note: "Received on the assigned PC. Checking the declared inputs."}
	remaining := int64(reviewLimit)
	for _, f := range d.Request.Inputs {
		if (p.Kind == Review && f.Bytes > remaining) || (d.Request.ExpectedPNG != nil && f.Bytes > pngLimit) {
			progress.Status, progress.Note = "issue", "The inputs exceed the local service's size limit."
			_, err = s.Report(ctx, progress)
			return err
		}
		if p.Indexed == nil || !p.Indexed(f) {
			progress.Status, progress.Note = "issue", waitingInputs
			_, err = s.Report(ctx, progress)
			return err
		}
		if p.Kind == Review {
			remaining -= f.Bytes
		}
	}
	if d.Report.Status != "working" {
		report, err := s.Report(ctx, progress)
		if errors.Is(err, errInputsPending) {
			progress.Status, progress.Note = "issue", waitingInputs
			_, err = s.Report(ctx, progress)
			return err
		}
		if err != nil {
			return err
		}
		progress.Revision = report.Revision
	}
	evidence, note, err := s.examine(ctx, d.Request, p)
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if errors.Is(err, errDifferentInput) {
		note = waitingInputs
	} else if err != nil {
		return err
	}
	progress.Status, progress.Note = "completed", note
	if evidence == nil {
		progress.Status = "issue"
	}
	_, err = s.report(ctx, progress, evidence, nil)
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
	check, err := s.verifyFiles(ctx, d.Report.Outputs)
	if err != nil || !check.AllReady {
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
