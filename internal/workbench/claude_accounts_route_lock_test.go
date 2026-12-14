package workbench

import (
	"context"
	"strings"
	"testing"
	"time"
)

// A route change waits for the account's usage lookup without the
// operation lock, so other operations go on meanwhile (upstream #1743).
func TestRouteChangeWaitsForUsageWithoutTheOperationLock(t *testing.T) {
	s := testServer(t)
	account := claudeAccount{ID: strings.Repeat("a", 24), Source: "default", Email: "a@example.org"}
	if err := s.saveClaudeAccounts(claudeAccountList{Accounts: []claudeAccount{account}}); err != nil {
		t.Fatal(err)
	}
	lookup := &claudeUsageCall{done: make(chan struct{})}
	m := &s.claudeAccounts
	m.mu.Lock()
	m.usageActive = map[string]*claudeUsageCall{claudeIdentityHash(account.Email, account.Organization): lookup}
	m.mu.Unlock()

	took := make(chan error, 1)
	go func() { took <- s.waitOpLockUsageIdle(context.Background(), account.ID) }()
	time.Sleep(100 * time.Millisecond)
	if !s.op.TryLock() {
		t.Fatal("the operation lock was held while the usage lookup ran")
	}
	s.op.Unlock()
	select {
	case err := <-took:
		t.Fatalf("the route change went ahead during the lookup: %v", err)
	default:
	}

	m.mu.Lock()
	delete(m.usageActive, claudeIdentityHash(account.Email, account.Organization))
	m.mu.Unlock()
	close(lookup.done)
	select {
	case err := <-took:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the route change did not take the lock after the lookup")
	}
	if s.op.TryLock() {
		t.Fatal("the route change returned without the operation lock")
	}
	s.op.Unlock()

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := s.waitOpLockUsageIdle(ctx, account.ID); err != nil {
		t.Fatalf("no lookup and a free lock: %v", err)
	}
	s.op.Unlock()
}
