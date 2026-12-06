//go:build !windows

package lan

func lanAdapters() map[int]lanAdapter { return nil }
