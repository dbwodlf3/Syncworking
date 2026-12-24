//go:build !headless

package desktop

import "golang.org/x/sys/windows"

var allowSetForegroundWindow = windows.NewLazySystemDLL("user32.dll").NewProc("AllowSetForegroundWindow")

// AllowForeground lets the running app take the focus that Windows gave this
// launch. Without it, Windows only flashes the taskbar button.
func AllowForeground() {
	const anyProcess = 0xFFFFFFFF // ASFW_ANY
	_, _, _ = allowSetForegroundWindow.Call(anyProcess)
}

// ReportStartupError shows a failure to start. The app has no console on Windows.
func ReportStartupError(root string, err error) {
	text, textErr := windows.UTF16PtrFromString(startupErrorText(root, err))
	title, titleErr := windows.UTF16PtrFromString("Syncworking")
	if textErr != nil || titleErr != nil {
		return
	}
	_, _ = windows.MessageBox(0, text, title, windows.MB_OK|windows.MB_ICONERROR|windows.MB_SETFOREGROUND)
}
