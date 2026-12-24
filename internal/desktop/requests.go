package desktop

import (
	"cmp"
	"fmt"
	"slices"
	"time"
)

// Request is a question about another PC to the person at this one.
type Request struct {
	Kind, ProjectID, DeviceID, Name string
	id                              string // Set if it tells this request from any other one of that PC.
}

const (
	requestJoin      = "join"      // It asks to take part in the project.
	requestSSH       = "ssh"       // It asks to sign in to this PC.
	requestDeletions = "deletions" // Connecting to it passes on what was deleted here.
)

func compareRequests(a, b Request) int {
	return cmp.Or(cmp.Compare(a.ProjectID, b.ProjectID), cmp.Compare(a.Kind, b.Kind), cmp.Compare(a.DeviceID, b.DeviceID))
}

func signInRequests(projectID string, peers []Peer) []Request {
	var requests []Request
	for _, peer := range peers {
		if peer.SSHRequest {
			requests = append(requests, Request{requestSSH, projectID, peer.ID, cmp.Or(peer.DisplayName, peer.Name), peer.signIn})
		}
	}
	return requests
}

// requests lists what waits for an answer in the open project.
func (ws *App) requests() []Request {
	requests := slices.Clone(ws.signIns)
	if guest := ws.invite.pending(); guest != nil {
		requests = append(requests, Request{Kind: requestJoin, ProjectID: ws.active.ID, DeviceID: guest.DeviceID, Name: guest.Name})
	}
	if ws.reconnect != nil && ws.reconnect.needsAnswer() {
		requests = append(requests, Request{Kind: requestDeletions, ProjectID: ws.active.ID, DeviceID: ws.reconnect.code.DeviceID})
	}
	return requests
}

// unanswered names every question of another PC, and whether the name belongs to
// this one question only. It also names all sync that has stopped by itself.
func (d *Desktop) unanswered() (questions, halted map[string]bool) {
	questions, halted = make(map[string]bool), make(map[string]bool)
	running := make(map[string]bool)
	for id, ws := range d.snapshot() {
		session := ws.summary()
		for _, request := range session.requests {
			questions[request.Kind+request.ProjectID+request.DeviceID+request.id] = request.id != ""
		}
		if session.halted != "" {
			halted[id+session.halted] = true
		}
		running[id] = session.running
	}
	d.mu.Lock()
	for id, failure := range d.failures {
		// Its text can differ each time, for example by the name of a temporary file.
		if !failure.passing {
			halted[fmt.Sprint(id, running[id])] = true
		}
	}
	d.mu.Unlock()
	if d.restoreFailed.Load() {
		halted["restore"] = true
	}
	if d.nearby == nil {
		return questions, halted
	}
	if inbox := d.nearby.direct.Load(); inbox != nil {
		for _, offer := range inbox.list() {
			if offer.Ended == "" {
				questions[offer.ID] = true
			}
		}
	}
	return questions, halted
}

// notices is what the person at this PC was called for.
type notices struct {
	// Those of the last look. A request to sign in cannot be seen while the other
	// PC is away, so one that has a name of its own stays known.
	questions map[string]bool
	halted    map[string]halt
}

// halt is sync that has stopped, or that has run again for less than a minute.
type halt struct {
	call time.Time // When to call for it. Zero once that was done.
	over time.Time // When it ran again. Zero until then.
}

// notice calls once for each of them, because the window may be closed to the
// tray while people and agents rely on the sync. Sync that stops again within a
// minute calls again only if that lasts for a minute.
func (d *Desktop) notice(last notices) notices {
	now := time.Now()
	questions, halted := d.unanswered()
	next := notices{questions, make(map[string]halt)}
	call := false
	for id := range questions {
		_, known := last.questions[id]
		call = call || !known
	}
	for id, unique := range last.questions {
		if unique {
			next.questions[id] = true
		}
	}
	for id := range halted {
		stop, known := last.halted[id]
		if !known {
			stop.call = now
		} else if !stop.over.IsZero() {
			stop = halt{call: now.Add(time.Minute)}
		}
		if !stop.call.IsZero() && !now.Before(stop.call) {
			call, stop.call = true, time.Time{}
		}
		next.halted[id] = stop
	}
	for id, stop := range last.halted {
		if stop.over.IsZero() {
			stop.over = now
		}
		if !halted[id] && now.Sub(stop.over) < time.Minute {
			next.halted[id] = stop
		}
	}
	if call {
		d.callAttention()
	}
	return next
}
