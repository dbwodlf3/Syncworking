package desktop

import (
	"context"
	"runtime"
	"sync/atomic"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

type consent int

const (
	unanswered consent = iota
	denied
	granted
)

// An answer that comes sooner was meant for another window.
var readingTime = time.Second

var (
	user32            = windows.NewLazySystemDLL("user32.dll")
	enumThreadWindows = user32.NewProc("EnumThreadWindows")
	postMessage       = user32.NewProc("PostMessageW")
	findDialog        = windows.NewCallback(func(window windows.HWND, found *windows.HWND) uintptr {
		const dialogClass = "#32770"
		var class [16]uint16
		n, err := windows.GetClassName(window, &class[0], int32(len(class)))
		if err != nil || windows.UTF16ToString(class[:n]) != dialogClass || !windows.IsWindowVisible(window) {
			return 1 // Go on.
		}
		*found = window
		return 0
	})
)

// visibleDialog returns the window of a question that this thread shows.
func visibleDialog(thread uint32) windows.HWND {
	found := new(windows.HWND)
	_, _, _ = enumThreadWindows.Call(uintptr(thread), findDialog, uintptr(unsafe.Pointer(found)))
	return *found
}

// askHere shows a question in a window on this PC and closes it when ctx ends.
// OK grants. No letter answers this kind of window, and the default button
// denies. It stays above other windows but does not take the keyboard.
func askHere(ctx context.Context, title, question string) consent {
	text, err := windows.UTF16PtrFromString(question)
	if err != nil {
		return unanswered
	}
	caption, err := windows.UTF16PtrFromString(title)
	if err != nil {
		return unanswered
	}
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	thread, answered := windows.GetCurrentThreadId(), make(chan struct{})
	defer close(answered)
	var shown atomic.Pointer[time.Time] // Windows can take seconds to show it.
	go func() {
		for {
			select {
			case <-answered:
				return
			case <-time.After(50 * time.Millisecond):
			}
			window := visibleDialog(thread)
			if window == 0 {
				continue
			}
			if ctx.Err() != nil {
				const wmClose = 0x0010
				_, _, _ = postMessage.Call(uintptr(window), wmClose, 0, 0)
			}
			now := time.Now()
			shown.CompareAndSwap(nil, &now)
		}
	}()
	for ctx.Err() == nil {
		const ok = 1 // IDOK
		shown.Store(nil)
		choice, err := windows.MessageBox(0, text, caption, windows.MB_OKCANCEL|windows.MB_DEFBUTTON2|windows.MB_ICONWARNING|windows.MB_TOPMOST)
		since := shown.Load()
		switch {
		case err != nil || ctx.Err() != nil:
			return unanswered
		case since == nil || time.Since(*since) < readingTime:
		case choice == ok:
			return granted
		default:
			return denied
		}
	}
	return unanswered
}

var setThreadExecutionState = windows.NewLazySystemDLL("kernel32.dll").NewProc("SetThreadExecutionState")

// keepAwake stops this PC from going to sleep while nobody uses it, until the
// returned function is called.
func keepAwake() func() {
	done := make(chan struct{})
	go func() {
		// Windows forgets the request when its thread ends.
		runtime.LockOSThread()
		defer runtime.UnlockOSThread()
		const continuous, system = 0x80000000, 0x00000001
		_, _, _ = setThreadExecutionState.Call(continuous | system)
		<-done
		_, _, _ = setThreadExecutionState.Call(continuous)
	}()
	return func() { close(done) }
}

// runsAsAdministrator reports whether this process has rights that a normal
// start of the app would not have.
func runsAsAdministrator() bool {
	const full = 2 // TokenElevationTypeFull
	var kind, size uint32
	err := windows.GetTokenInformation(windows.GetCurrentProcessToken(), windows.TokenElevationType, (*byte)(unsafe.Pointer(&kind)), uint32(unsafe.Sizeof(kind)), &size)
	return err != nil || kind == full
}
