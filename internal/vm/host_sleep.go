package vm

import (
	"context"
	"sync"
	"time"
)

// A gap this long between ticks of a second is time the host slept or stood
// still.
const hostSleepGap = 5 * time.Second

// hostSleptLong: with this much of a start slept through, a wait of it that
// ran out was not waited out. Timers run on while Windows sleeps, and expire
// as it wakes.
const hostSleptLong = time.Minute

// sleepClock is a variable for tests.
var sleepClock = time.Now

// sleepGauge adds up what the host slept during a start.
type sleepGauge struct {
	mu    sync.Mutex
	last  time.Time
	slept time.Duration
}

// gaugeSleep measures until ctx ends.
func gaugeSleep(ctx context.Context) *sleepGauge {
	g := &sleepGauge{last: sleepClock()}
	go func() {
		tick := time.NewTicker(time.Second)
		defer tick.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-tick.C:
				g.read()
			}
		}
	}()
	return g
}

// read: the time slept so far, the sleep the host has just woken from
// included.
func (g *sleepGauge) read() time.Duration {
	g.mu.Lock()
	defer g.mu.Unlock()
	now := sleepClock()
	if gap := now.Sub(g.last); gap > hostSleepGap {
		g.slept += gap
	}
	g.last = now
	return g.slept
}
