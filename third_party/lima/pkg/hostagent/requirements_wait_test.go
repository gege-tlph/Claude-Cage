// SPDX-FileCopyrightText: Copyright The Lima Authors
// SPDX-License-Identifier: Apache-2.0

package hostagent

import (
	"context"
	"errors"
	"testing"
	"testing/synctest"
	"time"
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

// The ssh check comes back after a second for its first 30 tries, then every
// 3 seconds; the requirement still gets the 10 minutes 200 ordinary checks
// take before it fails.
func TestQuickChecksKeepTheRetryTime(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		start := time.Now()
		var at []time.Duration
		err := checkRequirements(t.Context(), "essential", []requirement{{description: "ssh", quickChecks: 30}}, 200, func(requirement) error {
			at = append(at, time.Since(start))
			return errors.New("connection reset")
		})
		if err == nil {
			t.Fatal("a requirement that never holds was satisfied")
		}
		if len(at) != 220 {
			t.Fatalf("%d checks, want 220", len(at))
		}
		if at[1] != time.Second || at[30] != 30*time.Second || at[31] != 33*time.Second {
			t.Fatalf("checks at %v, %v, %v; want 1s, 30s, 33s", at[1], at[30], at[31])
		}
		if last := at[len(at)-1]; last != at[0]+597*time.Second {
			t.Fatalf("last check at %v, want 9m57s as with 200 ordinary checks", last)
		}
	})
}
