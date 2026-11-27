//go:build !windows

package secret

func protectKey(path string) error { return nil }
