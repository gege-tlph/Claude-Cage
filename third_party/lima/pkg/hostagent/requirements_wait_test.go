// SPDX-FileCopyrightText: Copyright The Lima Authors
// SPDX-License-Identifier: Apache-2.0

package hostagent

import (
	"context"
	"errors"
	"testing"
	"testing/synctest"
	"time"

	"github.com/lima-vm/lima/v2/pkg/limatype"
)

// A followed first boot can install packages for longer than the ordinary
// 200 checks of 3 seconds: with a deadline the boot marker keeps being
// checked until it appears (upstream #981).
func TestFinalRequirementRetryBudget(t *testing.T) {
	marker := []requirement{{description: "boot marker"}}
	for _, tc := range []struct {
		name    string
		retries int
		ready   bool
		calls   int
	}{
		{"ordinary", 200, false, 200},
		{"followed first boot", 0, true, 201},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				ctx, cancel := context.WithTimeout(t.Context(), cloudInitMonitorTimeout)
				defer cancel()
				calls := 0
				err := checkRequirements(ctx, "final", marker, tc.retries, func(requirement) error {
					calls++
					if calls == 201 {
						return nil
					}
					return errors.New("still installing")
				})
				if (err == nil) != tc.ready || calls != tc.calls {
					t.Fatalf("ready=%v after %d checks (%v), want ready=%v after %d", err == nil, calls, err, tc.ready, tc.calls)
				}
			})
		})
	}
}

// The deadline or a stop ends the wait at the next check, not after the
// remaining attempts.
func TestRequirementWaitStopsBetweenChecks(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		for _, userCancel := range []bool{false, true} {
			ctx, cancel := context.WithTimeout(t.Context(), time.Second)
			calls := 0
			err := checkRequirements(ctx, "final", []requirement{{description: "boot marker"}}, 0, func(requirement) error {
				calls++
				if userCancel {
					cancel()
				}
				return errors.New("still installing")
			})
			cancel()
			want := context.DeadlineExceeded
			if userCancel {
				want = context.Canceled
			}
			if !errors.Is(err, want) || calls != 1 {
				t.Fatalf("got %v after %d checks, want %v after one check", err, calls, want)
			}
		}
	})
}

// A fatal requirement stops the checks at once, also without an attempt
// limit.
func TestFatalRequirementStopsWithoutLimit(t *testing.T) {
	calls := 0
	err := checkRequirements(context.Background(), "essential", []requirement{{description: "ssh", fatal: true}, {description: "never"}}, 0, func(requirement) error {
		calls++
		return errors.New("refused")
	})
	if err == nil || calls != 1 {
		t.Fatalf("fatal requirement: %v after %d checks", err, calls)
	}
}

// The ssh check comes back after a second for its first 30 tries and a marker
// check after 250 ms for its first 12, then both every 3 seconds; the
// requirement still gets the 10 minutes 200 ordinary checks take before it
// fails.
func TestQuickChecksKeepTheRetryTime(t *testing.T) {
	for _, tc := range []struct {
		req    requirement
		checks int
	}{
		{requirement{description: "ssh", quickChecks: 30, quickInterval: time.Second}, 220},
		{requirement{description: "marker", quickChecks: 12, quickInterval: 250 * time.Millisecond}, 211},
	} {
		t.Run(tc.req.description, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				start := time.Now()
				var at []time.Duration
				err := checkRequirements(t.Context(), "essential", []requirement{tc.req}, 200, func(requirement) error {
					at = append(at, time.Since(start))
					return errors.New("connection reset")
				})
				if err == nil {
					t.Fatal("a requirement that never holds was satisfied")
				}
				if len(at) != tc.checks {
					t.Fatalf("%d checks, want %d", len(at), tc.checks)
				}
				n, quick := tc.req.quickChecks, tc.req.quickInterval
				if at[1] != quick || at[n] != time.Duration(n)*quick || at[n+1] != at[n]+3*time.Second {
					t.Fatalf("checks at %v, %v, %v; want %v apart, then 3s", at[1], at[n], at[n+1], quick)
				}
				if last := at[len(at)-1]; last != at[0]+597*time.Second {
					t.Fatalf("last check at %v, want 9m57s as with 200 ordinary checks", last)
				}
			})
		})
	}
}

// The guest writes its markers a few seconds after sshd answers, and the host
// finds the last one within a second. A guest that takes minutes costs no more
// than 11 checks a marker on top of those 3 seconds apart, 135 in all here.
func TestBootMarkersAreFoundSoon(t *testing.T) {
	linux, revSSHFS, plain := limatype.LINUX, limatype.REVSSHFS, false
	a := &HostAgent{instConfig: &limatype.LimaYAML{OS: &linux, Plain: &plain, MountType: &revSSHFS, Mounts: []limatype.Mount{{}}}}
	for _, tc := range []struct {
		name                string
		check               time.Duration // what one ssh takes
		session, fuse, done time.Duration // when the guest writes each marker
		late                time.Duration
		checks              int
	}{
		{"usual start", 300 * time.Millisecond, 2 * time.Second, 3200 * time.Millisecond, 3300 * time.Millisecond, 600 * time.Millisecond, 10},
		{"first installation, slow computer", 2 * time.Second, 30 * time.Second, 10 * time.Minute, 11 * time.Minute, 5 * time.Second, 135 + 3*11},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				ready := map[string]time.Duration{
					"user session is ready for ssh":   tc.session,
					"fuse to allow_other as user":     tc.fuse,
					"boot scripts must have finished": tc.done,
				}
				start, calls := time.Now(), 0
				check := func(r requirement) error {
					calls++
					time.Sleep(tc.check)
					if time.Since(start) < ready[r.description] {
						return errors.New("not yet")
					}
					return nil
				}
				if err := checkRequirements(t.Context(), "essential", a.essentialRequirements(), 200, check); err != nil {
					t.Fatal(err)
				}
				if err := checkRequirements(t.Context(), "final", a.finalRequirements(), 200, check); err != nil {
					t.Fatal(err)
				}
				late := time.Since(start) - tc.done
				t.Logf("found %v after the last marker, with %d checks", late, calls)
				if late > tc.late || calls > tc.checks {
					t.Fatalf("found %v after the last marker with %d checks, want at most %v and %d", late, calls, tc.late, tc.checks)
				}
			})
		})
	}
}
