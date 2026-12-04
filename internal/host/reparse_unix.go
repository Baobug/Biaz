//go:build darwin || linux

package host

func ReparsePoint(string) bool { return false }
