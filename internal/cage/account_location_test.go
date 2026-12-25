package cage

import (
	"context"
	"errors"
	"net"
	"net/http"
	"path/filepath"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/Lee-xeo/Claude-Cage/internal/exitpolicy"
)

const fixtureExit = "203.0.113.9"

type locationOutage struct{ slow bool }

func (o locationOutage) RoundTrip(r *http.Request) (*http.Response, error) {
	if o.slow {
		<-r.Context().Done()
		return nil, r.Context().Err()
	}
	return nil, errors.New("no answer")
}

// accountExitFixture is an account's route whose exit address and location
// providers a test sets, checked as verifyNodeExit does.
type accountExitFixture struct {
	node    *nodeHandler
	last    *verifiedExit
	ip      string
	country string
	policy  exitpolicy.Policy
	options exitpolicy.LookupOptions
	outage  http.RoundTripper // nil: the providers answer
	lookups int
}

func newAccountExitFixture(t *testing.T) *accountExitFixture {
	g := fixtureGate(t)
	report := fixtureGrant(t, g)
	f := &accountExitFixture{last: &verifiedExit{}, ip: fixtureExit, country: "US", policy: exitpolicy.Policy{Mode: "dynamic", Scope: "any"}}
	file := filepath.Join(t.TempDir(), "policy.json")
	f.node = &nodeHandler{parent: g, life: t.Context(), fingerprint: g.Status().Configuration, verify: func(ctx context.Context) error {
		// The environment's own lease is not what these tests are about.
		_ = g.Renew(report.ID)
		return verifyExitAddress(ctx, f.ip, f.policy, file, f.options, f.last, func() (exitpolicy.Location, error) {
			f.lookups++
			if f.outage != nil {
				return exitpolicy.LookupWithOptions(ctx, &http.Client{Transport: f.outage, Timeout: 8 * time.Second}, net.ParseIP(f.ip), f.options)
			}
			return exitpolicy.Location{IP: f.ip, CountryCode: f.country, Timezone: "Etc/UTC", Source: "GeoJS", CheckedAt: time.Now()}, nil
		})
	}}
	return f
}

// keepAlive checks the route every 30 seconds for the duration, as open
// connections do.
func (f *accountExitFixture) keepAlive(t *testing.T, duration time.Duration) {
	t.Helper()
	for end := time.Now().Add(duration); time.Now().Before(end); {
		time.Sleep(nodeVerifyInterval)
		if got := accountReady(f.node); got != http.StatusNoContent {
			t.Fatalf("the route closed: HTTP %d", got)
		}
	}
}

func TestAccountExitKeepsItsLocationForAnHour(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newAccountExitFixture(t)
		if accountReady(f.node) != http.StatusNoContent {
			t.Fatal("initial check failed")
		}
		active := f.node.permit
		f.keepAlive(t, 59*time.Minute)
		if f.lookups != 1 || active.Err() != nil {
			t.Fatalf("%d lookups of an unchanged exit in an hour, permit %v", f.lookups, active.Err())
		}
		// Reusing it does not make it newer.
		f.keepAlive(t, 2*time.Minute)
		if f.lookups != 2 {
			t.Fatalf("%d lookups after an hour, want 2", f.lookups)
		}
		// The providers a lookup may ask are part of its answer.
		f.options.IPInfoFallback = true
		f.keepAlive(t, time.Minute)
		if f.lookups != 3 {
			t.Fatalf("%d lookups after the fallback changed, want 3", f.lookups)
		}
	})
}

// The address is the one that passed, only its location cannot be read now:
// the permit goes on to its own end and no further.
func TestAccountLocationOutageKeepsThePermitToItsEnd(t *testing.T) {
	for name, outage := range map[string]locationOutage{"no answer": {}, "slow": {slow: true}} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				f := newAccountExitFixture(t)
				if accountReady(f.node) != http.StatusNoContent {
					t.Fatal("initial check failed")
				}
				active, checked := f.node.permit, f.node.checked
				left, right := net.Pipe()
				defer right.Close()
				c, err := f.node.track(left, f.node.epoch, active)
				if err != nil {
					t.Fatal(err)
				}
				defer c.Close()
				// Older than its reuse, so the next check asks the providers.
				f.last.mu.Lock()
				f.last.loc.CheckedAt = time.Now().Add(-2 * nodeLocationReuse)
				f.last.mu.Unlock()
				f.outage = outage
				time.Sleep(31 * time.Second)
				if got := accountReady(f.node); got != http.StatusNoContent || active.Err() != nil || f.lookups != 2 {
					t.Fatalf("one outage cut the open connections: HTTP %d, permit %v, %d lookups", got, active.Err(), f.lookups)
				}
				time.Sleep(time.Until(checked.Add(GateLease - time.Second)))
				synctest.Wait()
				f.node.mu.Lock()
				kept := f.node.checked
				f.node.mu.Unlock()
				if active.Err() != nil || !kept.Equal(checked) {
					t.Fatal("the permit did not keep its own end")
				}
				time.Sleep(time.Second)
				synctest.Wait()
				if active.Err() == nil {
					t.Fatal("an outage made the permit longer")
				}
				if got := accountReady(f.node); got != http.StatusForbidden {
					t.Fatalf("a route without a permit opened without a location: HTTP %d", got)
				}
				f.node.mu.Lock()
				failure := f.node.failure
				f.node.mu.Unlock()
				if failure == nil || failure.Reason == "" {
					t.Fatal("the failure has no reason")
				}
				f.outage = nil
				time.Sleep(nodeFailureRetryDelay)
				if accountReady(f.node) != http.StatusNoContent {
					t.Fatal("the route did not come back with the providers")
				}
			})
		})
	}
}

func TestAccountExitNeedsALocationForANewAddress(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newAccountExitFixture(t)
		f.outage = locationOutage{}
		if accountReady(f.node) != http.StatusForbidden {
			t.Fatal("a first use opened without a location")
		}
		f.outage = nil
		time.Sleep(nodeFailureRetryDelay)
		if accountReady(f.node) != http.StatusNoContent {
			t.Fatal("initial check failed")
		}
		active := f.node.permit
		f.ip, f.outage = "203.0.113.10", locationOutage{}
		time.Sleep(31 * time.Second)
		if got := accountReady(f.node); got != http.StatusForbidden || active.Err() == nil {
			t.Fatalf("another address passed on the earlier one's location: HTTP %d", got)
		}
	})
}

func TestAccountExitPolicyIsEvaluatedOnTheKeptLocation(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newAccountExitFixture(t)
		if accountReady(f.node) != http.StatusNoContent {
			t.Fatal("initial check failed")
		}
		active := f.node.permit
		f.policy = exitpolicy.Policy{Mode: "dynamic", Scope: "country", CountryCode: "JP"}
		time.Sleep(31 * time.Second)
		if got := accountReady(f.node); got != http.StatusForbidden || active.Err() == nil || f.lookups != 1 {
			t.Fatalf("a location outside the policy passed: HTTP %d, %d lookups", got, f.lookups)
		}
		// A refused exit is looked up again.
		f.country = "JP"
		time.Sleep(nodeFailureRetryDelay)
		if got := accountReady(f.node); got != http.StatusNoContent || f.lookups != 2 {
			t.Fatalf("HTTP %d after %d lookups", got, f.lookups)
		}
	})
}

// A check of an earlier opening of the gate can still run beside the new one.
func TestVerifiedExitTakesOverlappingChecks(t *testing.T) {
	last := &verifiedExit{}
	file := filepath.Join(t.TempDir(), "policy.json")
	var wait sync.WaitGroup
	for range 4 {
		wait.Go(func() {
			for range 20 {
				if err := verifyExitAddress(t.Context(), fixtureExit, exitpolicy.Policy{Mode: "dynamic", Scope: "any"}, file, exitpolicy.LookupOptions{}, last, func() (exitpolicy.Location, error) {
					return exitpolicy.Location{IP: fixtureExit, CountryCode: "US", CheckedAt: time.Now()}, nil
				}); err != nil {
					t.Error(err)
				}
			}
		})
	}
	wait.Wait()
}
