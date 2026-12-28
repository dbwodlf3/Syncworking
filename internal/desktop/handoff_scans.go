package desktop

import (
	"context"
	"sync"
	"time"
)

type scanPath struct{ folder, relative string }

const (
	handoffScanDelay = 250 * time.Millisecond
	maxHandoffScans  = 128
)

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
	if len(q.pending) < maxHandoffScans {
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
		// Start the window with the first hint. A continuous stream of saves
		// must not postpone the flush. New hints during I/O form the next batch.
		select {
		case <-s.done:
		case <-time.After(handoffScanDelay):
		}
		q.mu.Lock()
		batch := q.pending
		q.pending = nil
		q.mu.Unlock()

		byFolder := make(map[string][]string)
		for p := range batch {
			byFolder[p.folder] = append(byFolder[p.folder], p.relative)
		}
		for folder, paths := range byFolder {
			if s.exited() {
				break
			}
			ctx, cancel := context.WithTimeout(context.Background(), applyLimit)
			_ = s.scan(ctx, folder, paths)
			cancel()
		}

		q.mu.Lock()
		if len(q.pending) == 0 || s.exited() {
			q.pending = nil
			q.running = false
			q.mu.Unlock()
			return
		}
		q.mu.Unlock()
	}
}
