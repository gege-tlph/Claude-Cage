//go:build !windows

package managedproxy

// HostTUNActive: only Windows is checked (#614).
func HostTUNActive() bool { return false }
