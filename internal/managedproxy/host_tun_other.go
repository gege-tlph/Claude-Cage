//go:build !windows && !darwin

package managedproxy

// HostTUNAdapter: only Windows and macOS are checked (#614).
func HostTUNAdapter() string { return "" }
