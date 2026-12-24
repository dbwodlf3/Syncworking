//go:build !headless

package desktop

import (
	"github.com/wailsapp/wails/v3/pkg/application"
	"github.com/wailsapp/wails/v3/pkg/w32"
)

// callAttention returns a window that was closed to the tray to the taskbar,
// where its button flashes until the user opens it. It never takes the focus.
func callAttention(window *application.WebviewWindow) {
	if window.IsFocused() {
		return
	}
	if !window.IsVisible() {
		application.InvokeSync(func() {
			w32.ShowWindow(w32.HWND(window.NativeWindow()), w32.SW_SHOWMINNOACTIVE)
		})
	}
	window.Flash(true)
}
