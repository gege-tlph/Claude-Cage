package workbench

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/Lee-xeo/Claude-Cage/internal/managedproxy"
)

// The binding check resolves node domains only for the environment's route
// and the account routes in use now (review 1203b B2, user 2026-12-03): an
// account's new exit is checked at the next round without an apply, the
// apply saves the routes for core starts, and an unreadable account list
// falls back to those.
func TestBindingCheckResolvesForTheAccountRoutesInUse(t *testing.T) {
	running := true
	s, ids := routeApplyServer(t, &running)
	hk, jp, au := ids["hk"], ids["jp"], ids["🇦🇺 AU"]
	if err := s.saveClaudeAccounts(claudeAccountList{
		Accounts: []claudeAccount{
			{ID: routeAccountA, Source: "managed", Email: "a@example.test", Status: "ready", Enabled: true, ProxyNodeID: jp},
			{ID: routeAccountB, Source: "managed", Email: "b@example.test", Status: "ready", Enabled: true, ProxyNodeID: jp, ProxyViaID: hk},
			{ID: "dddddddddddddddddddddddd", Source: "managed", Email: "d@example.test", Status: "ready", Enabled: true},
		},
		PendingLogin:     routePending,
		PendingProxyNode: au,
	}); err != nil {
		t.Fatal(err)
	}
	var got []string
	var gotCtx context.Context
	old := proxyBindingMatches
	t.Cleanup(func() { proxyBindingMatches = old })
	proxyBindingMatches = func(ctx context.Context, _, _ string, routes []string) bool {
		gotCtx, got = ctx, routes
		return true
	}
	want := []string{jp, managedproxy.AccountRouteID(jp, hk), au}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	s.bindingMatches(ctx, filepath.Join(managedproxy.Dir(s.profile), "config.yaml"), "en0")
	if !slices.Equal(got, want) || gotCtx != ctx {
		t.Fatalf("routes %v, want %v; the caller's context passed: %v", got, want, gotCtx == ctx)
	}

	// The apply saves them with the store.
	if err := s.changeProxy("restart", proxyInput{}, nil); err != nil {
		t.Fatal(err)
	}
	p, err := managedproxy.Load(s.profile)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(p.AccountRoutes, want) {
		t.Fatalf("saved routes %v, want %v", p.AccountRoutes, want)
	}

	// An account list that cannot be read now: the routes of the last apply.
	if err := os.WriteFile(filepath.Join(s.profile, "claude-accounts.json"), []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	got = nil
	s.bindingMatches(ctx, filepath.Join(managedproxy.Dir(s.profile), "config.yaml"), "en0")
	if !slices.Equal(got, want) {
		t.Fatalf("unreadable list: routes %v, want the saved %v", got, want)
	}
	if err := s.changeProxy("restart", proxyInput{}, nil); err != nil {
		t.Fatal(err)
	}
	if p, _ := managedproxy.Load(s.profile); !slices.Equal(p.AccountRoutes, want) {
		t.Fatalf("an apply with the list unreadable dropped the routes: %v", p.AccountRoutes)
	}
}
