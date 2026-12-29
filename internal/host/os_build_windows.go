package host

import (
	"strconv"

	"golang.org/x/sys/windows"
)

// OSBuild is the Windows build number, as winver shows it.
func OSBuild() string { return strconv.FormatUint(uint64(windows.RtlGetVersion().BuildNumber), 10) }
