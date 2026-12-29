//go:build !windows

package host

// OSBuild is empty: only Windows builds tell computers apart that matter here.
func OSBuild() string { return "" }
