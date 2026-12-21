package vm

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/Lee-xeo/Claude-Cage/internal/cage"
	"github.com/Lee-xeo/Claude-Cage/internal/diagnostics"
	"github.com/lima-vm/lima/v2/pkg/instance"
	"github.com/lima-vm/lima/v2/pkg/limatype"
	"github.com/lima-vm/lima/v2/pkg/limatype/filenames"
)

// CacheDivideErrorFailure names a boot whose kernel hit the divide error in
// its processor-cache lookup and made no progress after it. The workbench
// reads the function name in it.
const CacheDivideErrorFailure = "Linux 内核读取 CPU 缓存信息时发生除零错误（cpuid4_cache_lookup_regs）"

// NoFirmwareFailure begins the words for a start whose QEMU never ran the
// guest's firmware with any display (watchFirmware); the workbench reads it.
const NoFirmwareFailure = "虚拟机固件没有运行"

// noFirmwareFailure: NoFirmwareFailure, the wait, and the display modes the
// start tried before it went without a direct display (noFirmwareError).
func noFirmwareFailure(cause error) string {
	words := fmt.Sprintf("%s（QEMU 启动后 %d 秒内串口没有输出", NoFirmwareFailure, int(firmwareWait.Seconds()))
	var tried *noFirmwareError
	if errors.As(cause, &tried) && len(tried.modes) > 0 {
		words += "；尝试过的显示方式：" + strings.Join(tried.modes, ", ")
	}
	return words + "）"
}

// Keep the first QEMU stderr messages from this failed start visible through
// the CLI and desktop job, rather than only the later hostagent exit error.
func vmStartError(cause error, inst *limatype.Instance, since time.Time) error {
	if cause == nil || errors.Is(cause, context.Canceled) {
		return cause
	}
	if errors.Is(cause, errNoFirmware) {
		return fmt.Errorf("QEMU 启动失败：%s；%w", noFirmwareFailure(cause), cause)
	}
	if _, message, ok := strings.Cut(cause.Error(), "qemu[loader]: "); ok {
		message, _, _ = strings.Cut(message, "\n")
		return fmt.Errorf("QEMU 启动失败：%s；%w", diagnostics.Redact(message), cause)
	}
	// Keep the bounded hostagent log available in the existing diagnostic
	// export, including failures which happened before the guest could boot.
	b := recentBootLog(filepath.Join(inst.Dir, filenames.HostAgentStderrLog), since)
	if len(b) > 0 {
		stream := diagnostics.NewStream(diagnostics.Default(), "vm/start", "error", nil)
		_, _ = stream.Write(b)
		_ = stream.Close()
	}
	// #1102: an oops alone need not stop a boot. Only this start's serial
	// console is read, and only once the wait for running has run out. The
	// serial output is never exported: unlike the hostagent log, it can hold
	// the user's data.
	if inst.VMType == limatype.QEMU && errors.Is(cause, instance.ErrBootProgressTimeout) &&
		cacheDivideError(recentBootLog(filepath.Join(inst.Dir, filenames.SerialLog), since)) {
		return fmt.Errorf("QEMU 启动失败：%s；%w", CacheDivideErrorFailure, cause)
	}
	var messages []string
	for _, line := range strings.Split(string(b), "\n") {
		var record struct {
			Message string `json:"msg"`
		}
		if json.Unmarshal([]byte(line), &record) == nil && record.Message != "" {
			line = record.Message
		}
		// The hostagent could not keep the memory resident: not a QEMU
		// failure, and the whole reason (cage.MemoryReserveRecord).
		if message, ok := strings.CutPrefix(line, cage.MemoryReservePrefix); ok {
			return fmt.Errorf("%s；%w", diagnostics.Redact(message), cause)
		}
		_, message, ok := strings.Cut(line, "qemu[loader]")
		if !ok {
			_, message, ok = strings.Cut(line, "qemu[stderr]")
		}
		if !ok {
			continue
		}
		message = strings.TrimSpace(strings.TrimLeft(message, "]: \""))
		if message == "" || strings.Contains(strings.ToLower(message), "warning:") {
			continue
		}
		if strings.Contains(message, cage.QEMUGuestMemoryFailure) {
			// This fatal error may follow several informational records.
			messages = []string{diagnostics.Redact(message)}
			break
		}
		if len(messages) < 6 {
			messages = append(messages, diagnostics.Redact(message))
		}
	}
	if len(messages) == 0 {
		return cause
	}
	summary := strings.Join(messages, "；")
	if len(summary) > 2048 {
		summary = strings.ToValidUTF8(summary[:2048], "")
	}
	return fmt.Errorf("QEMU 启动失败：%s；%w", summary, cause)
}

// recentBootLog: the last 64 KiB of a regular log file written during this
// start, nil for an older file. A record cut at the start of that window is
// dropped, so a partial credential or key is never exported.
func recentBootLog(path string, since time.Time) []byte {
	entry, err := os.Lstat(path)
	if err != nil || !entry.Mode().IsRegular() {
		return nil
	}
	f, err := os.Open(path)
	if err != nil {
		return nil
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !os.SameFile(entry, info) || info.ModTime().Before(since) {
		return nil
	}
	const limit = 64 << 10
	start := max(int64(0), info.Size()-limit)
	b, err := io.ReadAll(io.NewSectionReader(f, start, limit))
	if err != nil {
		return nil
	}
	if start > 0 {
		_, b, _ = bytes.Cut(b, []byte{'\n'})
	}
	return b
}

// cacheDivideError: the last kernel on this console oopsed with a divide
// error in cpuid4_cache_lookup_regs, the processor-cache lookup that some
// processor models make divide by zero (#1102). A later kernel banner (a
// reset) starts the reading again.
func cacheDivideError(console []byte) bool {
	var divide, found bool
	for _, line := range strings.Split(string(console), "\n") {
		line = strings.TrimRight(line, "\r")
		if strings.HasPrefix(line, "[") {
			_, line, _ = strings.Cut(line, "] ")
		}
		switch {
		case strings.HasPrefix(line, "Linux version "):
			divide, found = false, false
		case strings.HasPrefix(line, "Oops:"):
			divide = strings.HasPrefix(line, "Oops: divide error:")
		case strings.HasPrefix(line, "RIP:"):
			if divide && strings.HasPrefix(line, "RIP: 0010:cpuid4_cache_lookup_regs+0x") {
				found = true
			}
			divide = false
		}
	}
	return found
}
