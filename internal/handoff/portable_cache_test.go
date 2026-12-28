package handoff

import (
	"context"
	"crypto/sha256"
	"testing"
	"time"

	"github.com/tetratelabs/wazero"
)

type watchedCode struct {
	wazero.CompilationCache
	closed bool
}

func (c *watchedCode) Close(ctx context.Context) error {
	c.closed = true
	return c.CompilationCache.Close(ctx)
}

func TestCompiledModulesStayBounded(t *testing.T) {
	c := moduleCache{keep: time.Hour, limit: 10}
	use := func(module string) (code wazero.CompilationCache, release func()) {
		code, done := c.open([]byte(module))
		// The clock of Windows can stand still for up to 16 ms.
		return code, func() { done(); time.Sleep(20 * time.Millisecond) }
	}
	compiled, first := use("aaaa")
	same, again := use("aaaa")
	if same != compiled {
		t.Fatal("compiled the same module twice")
	}
	first()
	_, release := use("bbbb")
	release()
	_, release = use("cccccccc")
	release()
	if len(c.modules) != 2 {
		t.Fatalf("%d modules, want the one in use and the latest", len(c.modules))
	}
	dropped := &watchedCode{CompilationCache: c.modules[sha256.Sum256([]byte("cccccccc"))].code}
	c.modules[sha256.Sum256([]byte("cccccccc"))].code = dropped
	again()
	if len(c.modules) != 1 || !dropped.closed {
		t.Fatalf("%d modules after the last run, want one within the limit. The other is closed: %v", len(c.modules), dropped.closed)
	}
	if code, release := c.open([]byte("aaaa")); code != compiled {
		t.Fatal("lost the module that ran last")
	} else {
		release()
	}

	short := moduleCache{keep: 20 * time.Millisecond, limit: 10}
	_, release = short.open([]byte("aaaa"))
	time.Sleep(40 * time.Millisecond)
	release()
	for deadline := time.Now().Add(time.Minute); ; time.Sleep(5 * time.Millisecond) {
		short.mu.Lock()
		left := len(short.modules)
		short.mu.Unlock()
		if left == 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("kept an unused module")
		}
	}
}

func TestEmptyModuleExpires(t *testing.T) {
	c := moduleCache{limit: 10}
	_, release := c.open(nil)
	release()
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.modules) != 0 {
		t.Fatal("kept the empty module past its expiry")
	}
}
