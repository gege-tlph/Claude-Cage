package workbench

import (
	"context"
	"errors"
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

	type began struct {
		end func()
		err error
	}
	took := make(chan began, 1)
	go func() {
		end, err := s.beginAccountRouteSwitch(context.Background(), account.ID)
		took <- began{end, err}
	}()
	time.Sleep(100 * time.Millisecond)
	if !s.op.TryLock() {
		t.Fatal("the operation lock was held while the usage lookup ran")
	}
	s.op.Unlock()
	select {
	case got := <-took:
		t.Fatalf("the route change went ahead during the lookup: %v", got.err)
	default:
	}

	m.mu.Lock()
	delete(m.usageActive, claudeIdentityHash(account.Email, account.Organization))
	m.mu.Unlock()
	close(lookup.done)
	var end func()
	select {
	case got := <-took:
		if got.err != nil {
			t.Fatal(got.err)
		}
		end = got.end
	case <-time.After(5 * time.Second):
		t.Fatal("the route change did not take the lock after the lookup")
	}
	if s.op.TryLock() {
		t.Fatal("the route change returned without the operation lock")
	}
	end()
	if !s.op.TryLock() {
		t.Fatal("the end of the route change kept the operation lock")
	}
	s.op.Unlock()

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	end, err := s.beginAccountRouteSwitch(ctx, account.ID)
	if err != nil {
		t.Fatalf("no lookup and a free lock: %v", err)
	}
	end()
}

// While its route changes, the account's usage is not looked up: the
// change closes the account's windows holding the operation lock and does
// not wait for a lookup there. Another account's lookup goes on.
func TestRouteChangeHoldsOffTheAccountsUsageLookups(t *testing.T) {
	s := testServer(t)
	s.ready = true
	switching := claudeAccount{ID: strings.Repeat("a", 24), Source: "default", Email: "a@example.org"}
	other := claudeAccount{ID: strings.Repeat("b", 24), Source: "default", Email: "b@example.org"}
	if err := s.saveClaudeAccounts(claudeAccountList{Accounts: []claudeAccount{switching, other}}); err != nil {
		t.Fatal(err)
	}
	probed := make(chan string, 4)
	m := &s.claudeAccounts
	m.usageProbe = func(_ context.Context, _ string, subject string) (claudeGuestSnapshot, error) {
		probed <- subject
		return claudeGuestSnapshot{}, errors.New("fixture")
	}
	end, err := s.beginAccountRouteSwitch(context.Background(), switching.ID)
	if err != nil {
		t.Fatal(err)
	}
	subject := claudeIdentityHash(switching.Email, switching.Organization)
	target := claudeUsageTarget{switching.ID, switching.guestID(), subject}
	if err := s.checkClaudeUsage(context.Background(), target, usageManual); !errors.Is(err, errClaudeRouteSwitching) {
		t.Fatalf("a lookup during the route change: %v", err)
	}
	otherSubject := claudeIdentityHash(other.Email, other.Organization)
	_ = s.checkClaudeUsage(context.Background(), claudeUsageTarget{other.ID, other.guestID(), otherSubject}, usageManual)
	select {
	case got := <-probed:
		if got != otherSubject {
			t.Fatalf("probed %s", got)
		}
	default:
		t.Fatal("another account's lookup was held off")
	}
	end()
	_ = s.checkClaudeUsage(context.Background(), target, usageManual)
	select {
	case got := <-probed:
		if got != subject {
			t.Fatalf("probed %s", got)
		}
	default:
		t.Fatal("the account's lookup stayed held off after the route change")
	}
}
