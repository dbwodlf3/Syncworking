package desktop

import (
	"bufio"
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"os"
	"time"

	"github.com/dbwodlf3/Syncworking/internal/hostload"
	"github.com/dbwodlf3/Syncworking/internal/peerrun"
	"github.com/dbwodlf3/Syncworking/internal/projects"
)

const (
	runCheckRoute = "/run/check"
	runStartRoute = "/run/start"
	runLender     = "lend" // What the PC that would run commands signs.

	// The answer to a PC that has not announced itself on the LAN.
	runUnseen = http.StatusPreconditionFailed
)

// runOffer names a shared folder and the two project devices of a request.
type runOffer struct{ Project, Folder, From, To string }

func (o runOffer) valid() bool {
	return projects.ValidID(o.Project) && projects.ValidFolderID(o.Project, o.Folder) &&
		deviceIDPattern.MatchString(o.From) && deviceIDPattern.MatchString(o.To) && o.From != o.To
}

// runRequest asks the other PC to run a command in its copy of the folder. To
// check the PC, the offer is enough.
type runRequest struct {
	Offer     runOffer
	Shell     string             `json:",omitempty"`
	Command   string             `json:",omitempty"`
	Directory string             `json:",omitempty"` // With slashes, inside the folder.
	Seconds   int                `json:",omitempty"` // Longest time to run.
	Need      *hostload.Minimums `json:",omitempty"`
	IfReady   bool               `json:",omitempty"`
	// Share lets the command wait for the sender's files and the sender for the
	// results. Without it the command uses whatever has arrived.
	Share bool `json:",omitempty"`
	// Sequence is the state of the sender's folder that the command needs.
	Sequence int64 `json:",omitempty"`
}

type signedRun struct {
	Request json.RawMessage
	Sender  deviceSignature
}

// runCheck is the answer to a check.
type runCheck struct {
	Allowed   bool   // Commands of the device start without a question.
	Refuses   string `json:",omitempty"` // Why none would start now: the code of a refusal.
	Running   int
	Load      *hostload.Snapshot
	MemoryMiB uint64 // What a command could use now.
	Lender    deviceSignature
}

// runProof is what each side signs. A nearby key identifies a PC on the LAN,
// not a project member, so the project keys sign for this TLS session. A
// signature is worthless on another connection and for another purpose.
func runProof(state *tls.ConnectionState, purpose string, data []byte) ([]byte, error) {
	binding, err := state.ExportKeyingMaterial("EXPORTER-SyncWorking-run-v1", append([]byte(purpose+"\x00"), data...), 32)
	return append([]byte("SyncWorking run v1 "+purpose+"\x00"), binding...), err
}

// readRun returns a request that its sender has signed.
func readRun(w http.ResponseWriter, r *http.Request) (request runRequest, status int) {
	var signed signedRun
	if !decodeAgentBody(w, r, 256<<10, &signed) {
		return request, http.StatusBadRequest
	}
	fields := json.NewDecoder(bytes.NewReader(signed.Request))
	fields.DisallowUnknownFields()
	if fields.Decode(&request) != nil || !request.Offer.valid() {
		return request, http.StatusBadRequest
	}
	proof, err := runProof(r.TLS, r.URL.Path, signed.Request)
	if err != nil || !signed.Sender.verify(request.Offer.From, proof) {
		return request, http.StatusForbidden
	}
	return request, http.StatusOK
}

var (
	errRunUnsupported = errors.New("that PC cannot run commands for others; it needs the app for Windows in the current version")
	errRunUnseen      = errors.New("that PC has to find this PC on the LAN first; UDP 5353 must be open there")
	errRunSlow        = errors.New("that PC did not answer in time; it may be very busy. Try again")
	errRunBroken      = errors.New("that PC closed the connection; try again, and update Syncworking there if this repeats")
	errRunRejected    = errors.New("that PC did not accept this device; check that the project is open in Syncworking on both PCs, and try again if that PC is very busy")
	errRunInvalid     = errors.New("that PC did not understand the request; use the same version of Syncworking on both PCs")
	errRunImpostor    = errors.New("the PC that answered could not prove that it is this project device")
)

// runConnection leads to a PC that has proved to be the project device. It
// gets no command before that.
type runConnection struct {
	conn    *tls.Conn
	unread  *io.LimitedReader // Everything before the frames is short.
	reader  *bufio.Reader
	profile string
	offer   runOffer
	check   runCheck
}

func openRun(ctx context.Context, conn *tls.Conn, profile string, offer runOffer) (*runConnection, error) {
	unread := &io.LimitedReader{R: conn}
	c := &runConnection{conn: conn, unread: unread, reader: bufio.NewReader(unread), profile: profile, offer: offer}
	answer, err := c.send(ctx, runCheckRoute, runRequest{Offer: offer})
	if errors.Is(err, peerrun.ErrLost) && ctx.Err() == nil {
		if errors.Is(err, os.ErrDeadlineExceeded) {
			err = errRunSlow
		} else {
			// This is also how versions up to 1.0.13 refuse a PC that they have not
			// seen. With TLS 1.3 that shows only now, and mostly without a reason.
			err = errRunBroken
		}
	}
	if err != nil {
		return nil, err
	}
	data, err := io.ReadAll(io.LimitReader(answer, 64<<10))
	if err != nil || json.Unmarshal(data, &c.check) != nil {
		return nil, errRunInvalid
	}
	state := conn.ConnectionState()
	signed, err := json.Marshal(offer)
	if err != nil {
		return nil, err
	}
	proof, err := runProof(&state, runLender, signed)
	if err != nil || !c.check.Lender.verify(offer.To, proof) {
		return nil, errRunImpostor
	}
	return c, nil
}

// start returns the frames of a command. Closing the connection stops it.
func (c *runConnection) start(ctx context.Context, request runRequest) (io.Reader, error) {
	request.Offer = c.offer
	frames, err := c.send(ctx, runStartRoute, request)
	c.unread.N = math.MaxInt64 // Receive limits each frame.
	return frames, err
}

func (c *runConnection) send(ctx context.Context, route string, request runRequest) (io.Reader, error) {
	_ = c.conn.SetDeadline(time.Now().Add(peerrun.Lost))
	state := c.conn.ConnectionState()
	data, err := json.Marshal(request)
	if err != nil {
		return nil, err
	}
	signed := signedRun{Request: data}
	proof, err := runProof(&state, route, data)
	if err != nil {
		return nil, err
	}
	if err := signed.Sender.sign(c.profile, request.Offer.From, proof); err != nil {
		return nil, err
	}
	body, err := json.Marshal(signed)
	if err != nil {
		return nil, err
	}
	post, err := http.NewRequestWithContext(ctx, http.MethodPost, "https://"+c.conn.RemoteAddr().String()+route, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	post.Header.Set("Content-Type", "application/json")
	if err := post.Write(c.conn); err != nil {
		return nil, fmt.Errorf("%w: %w", peerrun.ErrLost, err)
	}
	c.unread.N = 128 << 10
	response, err := http.ReadResponse(c.reader, post)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", peerrun.ErrLost, err)
	}
	switch response.StatusCode {
	case http.StatusOK:
		return response.Body, nil
	case http.StatusNotFound:
		return nil, errRunUnsupported
	case http.StatusForbidden:
		return nil, errRunRejected
	case runUnseen:
		return nil, errRunUnseen
	case http.StatusBadRequest:
		return nil, errRunInvalid
	default:
		return nil, fmt.Errorf("that PC answered with HTTP %d", response.StatusCode)
	}
}
