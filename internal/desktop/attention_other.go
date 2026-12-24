//go:build !windows && !headless

package desktop

import "github.com/wailsapp/wails/v3/pkg/application"

func callAttention(window *application.WebviewWindow) { window.Flash(true) }
