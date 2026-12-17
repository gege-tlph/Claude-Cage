package hostbridge

import (
	"testing"
	"time"
)

// A finished command's group is reported as still running only when it stays
// non-empty for the whole settle time; members that leave late do not count.
func TestStillActiveWaitsForLateLeavers(t *testing.T) {
	for _, tc := range []struct {
		name   string
		active int // checks that find members, then the group is empty
		want   bool
		sleeps int
	}{
		{name: "empty at once", active: 0, want: false, sleeps: 0},
		{name: "console host leaves after one recheck", active: 1, want: false, sleeps: 1},
		{name: "leaves late on a busy computer", active: 6, want: false, sleeps: 6},
		{name: "leaves at the last recheck", active: 10, want: false, sleeps: 10},
		{name: "still running", active: 1 << 30, want: true, sleeps: 10},
	} {
		t.Run(tc.name, func(t *testing.T) {
			checks, sleeps := 0, 0
			var slept time.Duration
			active := func() bool { checks++; return checks <= tc.active }
			sleep := func(d time.Duration) { sleeps++; slept += d }
			if got := stillActive(active, groupSettle, groupRecheck, sleep); got != tc.want {
				t.Fatalf("stillActive = %v, want %v", got, tc.want)
			}
			if sleeps != tc.sleeps {
				t.Fatalf("slept %d times, want %d", sleeps, tc.sleeps)
			}
			if slept > groupSettle {
				t.Fatalf("waited %v, more than %v", slept, groupSettle)
			}
		})
	}
}
