package handoff

import (
	"context"
	"crypto/sha256"
	"runtime"
	"sync"
	"time"

	"github.com/tetratelabs/wazero"
	"github.com/tetratelabs/wazero/experimental"
)

// Compiling a large module takes seconds, and agents usually send the same tool
// again with other inputs. Its machine code takes about four times the size of
// the module and stays in memory for a while.
var compiledModules = moduleCache{keep: 10 * time.Minute, limit: maxModuleBytes}

type moduleCache struct {
	keep  time.Duration
	limit int // Bytes of idle modules, before compilation.

	mu      sync.Mutex
	modules map[[sha256.Size]byte]*compiledModule
}

type compiledModule struct {
	code        wazero.CompilationCache
	size, users int
	released    time.Time
}

// open returns the machine code kept for this module. Call release after closing
// the runtime that uses it.
func (c *moduleCache) open(module []byte) (code wazero.CompilationCache, release func()) {
	id := sha256.Sum256(module)
	c.mu.Lock()
	defer c.mu.Unlock()
	m := c.modules[id]
	if m == nil {
		m = &compiledModule{code: wazero.NewCompilationCache(), size: len(module)}
		if c.modules == nil {
			c.modules = map[[sha256.Size]byte]*compiledModule{}
		}
		c.modules[id] = m
	}
	m.users++
	return m.code, func() {
		c.mu.Lock()
		defer c.mu.Unlock()
		m.users--
		m.released = time.Now()
		c.trim()
		time.AfterFunc(c.keep, func() {
			c.mu.Lock()
			defer c.mu.Unlock()
			c.trim()
		})
	}
}

// trim drops expired modules, then the least recently used ones over the limit.
// Call with c.mu held.
func (c *moduleCache) trim() {
	for {
		var oldest [sha256.Size]byte
		var candidate *compiledModule
		idle := 0
		for id, m := range c.modules {
			if m.users > 0 {
				continue
			}
			if candidate == nil || m.released.Before(candidate.released) {
				oldest, candidate = id, m
			}
			idle += m.size
		}
		if candidate == nil || idle <= c.limit && time.Since(candidate.released) < c.keep {
			return
		}
		_ = candidate.code.Close(context.Background())
		delete(c.modules, oldest)
	}
}

// compileWith leaves half of the CPUs to the person at this PC.
func compileWith(ctx context.Context) context.Context {
	return experimental.WithCompilationWorkers(ctx, min(8, max(1, runtime.NumCPU()/2)))
}
