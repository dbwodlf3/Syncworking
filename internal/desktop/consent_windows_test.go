package desktop

import (
	"context"
	"fmt"
	"os"
	"runtime"
	"sync"
	"testing"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

// The windows open on a desktop of their own, where nobody sees them.
func TestAskHere(t *testing.T) {
	name, _ := windows.UTF16PtrFromString(fmt.Sprintf("syncworking-test-%d", os.Getpid()))
	const genericAll = 0x10000000
	hidden, _, err := user32.NewProc("CreateDesktopW").Call(uintptr(unsafe.Pointer(name)), 0, 0, 0, genericAll, 0)
	if hidden == 0 {
		t.Fatal(err)
	}
	defer user32.NewProc("CloseDesktop").Call(hidden)
	ask := func(ctx context.Context, answer func(window uintptr)) (consent, time.Duration) {
		t.Helper()
		ctx, cancel := context.WithTimeout(ctx, time.Minute)
		defer cancel()
		result := make(chan consent, 1)
		start := time.Now()
		go func() {
			// This thread cannot leave the hidden desktop, so it ends here.
			runtime.LockOSThread()
			if ok, _, err := user32.NewProc("SetThreadDesktop").Call(hidden); ok == 0 {
				t.Error(err)
			}
			thread := windows.GetCurrentThreadId()
			go func() {
				for answer != nil && ctx.Err() == nil {
					if window := visibleDialog(thread); window != 0 {
						answer(uintptr(window))
					}
					time.Sleep(20 * time.Millisecond)
				}
			}()
			result <- askHere(ctx, "Test", "Question\n\nText")
		}()
		return <-result, time.Since(start)
	}
	press := func(delay time.Duration, button uintptr) func(uintptr) {
		return func(window uintptr) {
			time.Sleep(delay)
			const command = 0x0111 // WM_COMMAND
			_, _, _ = postMessage.Call(window, command, button, 0)
		}
	}
	limited, cancel := context.WithTimeout(t.Context(), 300*time.Millisecond)
	defer cancel()
	// Windows sometimes shows a window on a hidden desktop two seconds late.
	if got, took := ask(limited, nil); got != unanswered || took > 30*time.Second {
		t.Errorf("without an answer: %v after %v", got, took)
	}
	ended, cancel := context.WithCancel(t.Context())
	cancel()
	if got, _ := ask(ended, nil); got != unanswered {
		t.Errorf("for a request that is gone: %v", got)
	}
	if got, _ := ask(t.Context(), press(readingTime+200*time.Millisecond, 1)); got != granted {
		t.Errorf("OK: %v", got)
	}
	if got, _ := ask(t.Context(), press(readingTime+200*time.Millisecond, 2)); got != denied {
		t.Errorf("Cancel: %v", got)
	}
	// The answer came before anyone could read the question. It is asked again.
	delays := []time.Duration{0, readingTime / 3}
	defer func(usual time.Duration) { readingTime = usual }(readingTime)
	readingTime = 10 * time.Second // On a busy PC the answer can come later than intended.
	for _, delay := range delays {
		short, cancel := context.WithTimeout(t.Context(), 2500*time.Millisecond)
		var once sync.Once
		early := func(window uintptr) { once.Do(func() { press(delay, 1)(window) }) }
		if got, took := ask(short, early); got != unanswered || took < 2*time.Second {
			t.Errorf("OK %v after the question appeared: %v after %v", delay, got, took)
		}
		cancel()
	}
}
