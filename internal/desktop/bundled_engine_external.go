//go:build !windows || !bundledengine

package desktop

func bundledSyncthing(string) (string, error) { return "", nil }
