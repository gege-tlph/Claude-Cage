package workbench

import (
	"testing"
	"time"
)

// #1612: automatic rebinds that keep failing wait longer each time.
func TestProxyRebindDelayBacksOff(t *testing.T) {
	for failures, want := range map[int]time.Duration{
		0: 15 * time.Second, 1: 15 * time.Second, 2: 30 * time.Second, 3: time.Minute,
		4: 2 * time.Minute, 5: 4 * time.Minute, 6: 5 * time.Minute, 50: 5 * time.Minute,
	} {
		if got := proxyRebindDelay(failures); got != want {
			t.Errorf("proxyRebindDelay(%d) = %v, want %v", failures, got, want)
		}
	}
}
