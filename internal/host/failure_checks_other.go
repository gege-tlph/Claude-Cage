//go:build !windows && !darwin

package host

func unsupportedVolume(string) string { return "" }
