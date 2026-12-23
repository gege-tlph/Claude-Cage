package workbench

import (
	"context"
	"io"
	"sync/atomic"
	"time"
)

// An update of the tools may take hours on a slow node, so it is judged by
// whether anything moves: output of the script, or data from a download
// source. The longest silences of a healthy one are bounded inside it: 5 min
// for a package lock (apt-lock.sh), npm's retries of 2 min each, and
// unpacking on a slow disk.
//
// Ticks are counted rather than the clock read: a computer that slept
// through them has not waited (one tick at most is delivered for the sleep).
const maintenanceStallTicks = 30

// Tests shorten it.
var maintenanceStallTick = 30 * time.Second

const (
	maintenanceStalledReason = "连续 15 分钟没有新的输出和下载数据，已停止更新"
	maintenanceStalledNext   = "请换一个代理节点后重试，已完整下载的部分会继续使用。"
)

// maintenanceProgress records whether an operation moved since the last tick.
type maintenanceProgress struct {
	any, stalled atomic.Bool
}

func (p *maintenanceProgress) moved() { p.any.Store(true) }

// watch calls stop once maintenanceStallTicks pass without progress.
func (p *maintenanceProgress) watch(ctx context.Context, tick <-chan time.Time, stop func()) {
	for idle := 0; idle < maintenanceStallTicks; {
		select {
		case <-ctx.Done():
			return
		case <-tick:
		}
		if idle++; p.any.Swap(false) {
			idle = 0
		}
	}
	p.stalled.Store(true)
	stop()
}

type progressReader struct {
	io.Reader
	moved func()
}

func (r progressReader) Read(data []byte) (int, error) {
	n, err := r.Reader.Read(data)
	if n > 0 && r.moved != nil {
		r.moved()
	}
	return n, err
}

type progressWriter struct {
	io.Writer
	moved func()
}

func (w progressWriter) Write(data []byte) (int, error) {
	if len(data) > 0 {
		w.moved()
	}
	return w.Writer.Write(data)
}
