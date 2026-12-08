package desktop

import (
	"net/http"
	"net/url"
	"sync"
)

type scanPath struct{ folder, relative string }

// Record updates can arrive in quick succession. Keep one scanner per engine,
// coalesce pending paths, and leave the native file watcher active for offline
// writes and any excess requests. Never hold an agent's writer lock during I/O.
type handoffScans struct {
	mu      sync.Mutex
	pending map[scanPath]struct{}
	running bool
}

func (s *syncSession) scanHandoff(folder, relative string) {
	select {
	case <-s.done:
		return
	default:
	}
	q := &s.handoffScans
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.pending == nil {
		q.pending = make(map[scanPath]struct{})
	}
	if len(q.pending) < 128 {
		q.pending[scanPath{folder, relative}] = struct{}{}
	}
	if !q.running {
		q.running = true
		go s.flushHandoffScans()
	}
}

func (s *syncSession) flushHandoffScans() {
	q := &s.handoffScans
	for {
		q.mu.Lock()
		select {
		case <-s.done:
			clear(q.pending)
		default:
		}
		if len(q.pending) == 0 {
			q.running = false
			q.mu.Unlock()
			return
		}
		var p scanPath
		for p = range q.pending {
			delete(q.pending, p)
			break
		}
		q.mu.Unlock()
		query := url.Values{"folder": {p.folder}, "sub": {p.relative}}
		_ = s.api(http.MethodPost, "db/scan?"+query.Encode(), nil, nil)
	}
}
