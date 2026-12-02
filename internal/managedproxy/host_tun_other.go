//go:build !windows

package managedproxy

// HostTUNAdapter: only Windows is checked (#614).
func HostTUNAdapter() string { return "" }
