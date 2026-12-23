package workbench

import "strings"

// ioregPlatformUUID reads the IOPlatformUUID line of `ioreg -rd1 -c
// IOPlatformExpertDevice`: `"IOPlatformUUID" = "…"`. Nothing when absent.
func ioregPlatformUUID(out string) string {
	for _, line := range strings.Split(out, "\n") {
		key, value, ok := strings.Cut(strings.TrimSpace(line), "=")
		if !ok || strings.TrimSpace(key) != `"IOPlatformUUID"` {
			continue
		}
		value = strings.TrimSpace(value)
		if len(value) < 2 || value[0] != '"' || value[len(value)-1] != '"' {
			return ""
		}
		return strings.TrimSpace(value[1 : len(value)-1])
	}
	return ""
}
