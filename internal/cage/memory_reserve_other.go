//go:build !windows

package cage

// ReserveProcessMemory is Windows-only, like 启动时分配全部内存
// (PreallocationSupported).
func ReserveProcessMemory(pid int, bytes uint64) error { return nil }
