package workbench

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"runtime"
	"sync"
	"testing"
	"time"

	"github.com/Lee-xeo/Claude-Cage/internal/cage"
	"github.com/Lee-xeo/Claude-Cage/internal/managedproxy"
)

// runTestAccountLink is the SSH process of an account's link: "ready" is the
// relay that started, "hang" one that never answers, "fail" a connection that
// ends at once.
func runTestAccountLink(mode string) {
	switch mode {
	case "fail":
		os.Exit(1)
	case "ready":
		in := bufio.NewReader(os.Stdin)
		// startAccountNetworkBridge's token. The relay's own source, one of the
		// arguments, names --stdin-auth everywhere.
		if runtime.GOOS == "windows" {
			_, _ = in.ReadString('\n')
		}
		fmt.Println("ready 4242")
	}
	_, _ = io.Copy(io.Discard, os.Stdin)
}

// ferryAccountServer runs an environment whose own exit and routeAccountA's
// are the same Ferry exit, which the next update replaces by qb. Links are
// processes of the test binary.
type ferryAccountServer struct {
	*Server
	gate     *cage.EgressGate
	source   string
	old, new string

	mu       sync.Mutex
	mode     string
	attempts int
}

func newFerryAccountServer(t *testing.T) *ferryAccountServer {
	t.Helper()
	s, gate, _, source := quietFerryServer(t, `proxies: [{name: qb, type: socks5, server: 192.0.2.3, port: 1}]`)
	f := &ferryAccountServer{Server: s, gate: gate, source: source, mode: "ready"}
	p, err := managedproxy.Load(s.profile)
	if err != nil {
		t.Fatal(err)
	}
	f.old = p.Selected
	changeStore(t, s, func(p *managedproxy.Store) { p.ViaRelaySources = []string{source} })
	f.setAccounts(t, claudeAccount{ID: routeAccountA, Source: "managed", ProxyNodeID: f.old, Enabled: true})
	s.accountNetworks.command = func(ctx context.Context, args ...string) *exec.Cmd {
		f.mu.Lock()
		defer f.mu.Unlock()
		f.attempts++
		cmd := exec.CommandContext(ctx, os.Args[0], append([]string{"--"}, args...)...)
		cmd.Env = append(os.Environ(), "TEST_ACCOUNT_LINK="+f.mode)
		return cmd
	}
	check := safetyCheckAfterApply
	safetyCheckAfterApply = func(*Server) error { s.publishGate(reopenGate(t, gate)); return nil }
	t.Cleanup(func() {
		safetyCheckAfterApply = check
		s.closeBackground()
		f.waitForRound(t)
		awaitLink(t, "a link outlived the workbench", func() bool { return !s.accountNetworks.live(routeAccountA) })
	})
	return f
}

func (f *ferryAccountServer) setAccounts(t *testing.T, accounts ...claudeAccount) {
	t.Helper()
	if err := f.saveClaudeAccounts(claudeAccountList{Accounts: append([]claudeAccount{}, accounts...)}); err != nil {
		t.Fatal(err)
	}
}

func (f *ferryAccountServer) setMode(mode string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.mode = mode
}

func (f *ferryAccountServer) attempted() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.attempts
}

func awaitLink(t *testing.T, failure string, done func() bool) {
	t.Helper()
	for deadline := time.Now().Add(10 * time.Second); !done(); time.Sleep(5 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal(failure)
		}
	}
}

func (f *ferryAccountServer) waitForRound(t *testing.T) {
	t.Helper()
	awaitLink(t, "a round did not end", func() bool {
		f.accountMoves.mu.Lock()
		defer f.accountMoves.mu.Unlock()
		return f.accountMoves.cancel == nil
	})
}

// round is one tick of the network monitor and what it started.
func (f *ferryAccountServer) round(t *testing.T) {
	t.Helper()
	f.moveAccountLinks()
	f.waitForRound(t)
}

func (f *ferryAccountServer) link(id string) *accountNetworkLink {
	f.accountNetworks.mu.Lock()
	defer f.accountNetworks.mu.Unlock()
	return f.accountNetworks.links[id]
}

func (f *ferryAccountServer) move(id string) *accountMove {
	f.accountMoves.mu.Lock()
	defer f.accountMoves.mu.Unlock()
	return f.accountMoves.byID[id]
}

func (f *ferryAccountServer) open(t *testing.T, id string) *accountNetworkLink {
	t.Helper()
	exit, via, err := f.savedAccountExit(id)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.ensureAccountNetwork(t.Context(), id, exit, via); err != nil {
		t.Fatal(err)
	}
	return f.link(id)
}

func (f *ferryAccountServer) update(t *testing.T) {
	t.Helper()
	runFerryUpdate(t, f.Server, f.source, false)
	exit, _, err := f.savedAccountExit(routeAccountA)
	if err != nil {
		t.Fatal(err)
	}
	if exit == f.old {
		t.Fatal("the account did not follow Ferry's exit")
	}
	f.new = exit
}

func ended(link *accountNetworkLink) bool {
	select {
	case <-link.done:
		return true
	default:
		return false
	}
}

func TestRunningSessionsFollowFerrysNewExit(t *testing.T) {
	f := newFerryAccountServer(t)
	f.setAccounts(t,
		claudeAccount{ID: routeAccountA, Source: "managed", ProxyNodeID: f.old, Enabled: true},
		claudeAccount{ID: routeAccountB, Source: "managed", ProxyNodeID: f.old, Enabled: true})
	before := f.open(t, routeAccountA)
	f.update(t)
	// The network monitor is what starts a round, also while an operation
	// holds the environment. Held here, it keeps the monitor from closing the
	// network of a fixture whose core does not run.
	skipped := 0
	f.op.Lock()
	f.runNetworkMonitorTick(t.Context(), &skipped)
	f.op.Unlock()
	f.waitForRound(t)
	link := f.link(routeAccountA)
	if !ended(before) || link == nil || ended(link) || link.node != f.new {
		t.Fatalf("the running sessions stayed on the old exit: %+v", link)
	}
	if f.link(routeAccountB) != nil || f.attempted() != 2 {
		t.Fatalf("an account with nothing running was connected: %d attempts", f.attempted())
	}
	if f.accountMoves.waiting() {
		t.Fatal("a finished move is still kept")
	}
	f.round(t)
	if f.link(routeAccountA) != link || f.attempted() != 2 {
		t.Fatal("a finished move ran again")
	}
}

// The update went in, and only the network check after it failed: the old exit
// is gone all the same. The link follows once the network opens again.
func TestRunningSessionsFollowOnceTheNetworkOpens(t *testing.T) {
	f := newFerryAccountServer(t)
	before := f.open(t, routeAccountA)
	safetyCheckAfterApply = func(*Server) error { return errors.New("出口检测超时") }
	f.update(t)
	if f.jobs.snapshot().Error == "" {
		t.Fatal("the failed check was not reported")
	}
	for range 3 {
		f.round(t)
	}
	if f.attempted() != 1 || ended(before) {
		t.Fatal("a link was replaced while the network was closed")
	}
	f.publishGate(reopenGate(t, f.gate))
	f.round(t)
	if link := f.link(routeAccountA); link == nil || link.node != f.new {
		t.Fatalf("the sessions did not follow: %+v", link)
	}
}

func TestFailedAccountLinkMoveBacksOff(t *testing.T) {
	f := newFerryAccountServer(t)
	f.open(t, routeAccountA)
	f.setMode("fail")
	f.update(t)
	f.round(t)
	if f.attempted() != 2 || f.accountNetworks.live(routeAccountA) {
		t.Fatalf("%d attempts", f.attempted())
	}
	for range 3 {
		f.round(t)
	}
	if f.attempted() != 2 {
		t.Fatal("a failed move was repeated in every round")
	}
	move := f.move(routeAccountA)
	due := func() {
		f.accountMoves.mu.Lock()
		move.next = time.Now().Add(-time.Second)
		f.accountMoves.mu.Unlock()
	}
	for _, want := range []time.Duration{2, 4, 8, 16, 20, 20} {
		due()
		f.round(t)
		if move.delay != want*accountMoveRetryDelay {
			t.Fatalf("delay %s, want %s", move.delay, want*accountMoveRetryDelay)
		}
	}
	// The network opened anew: at once, although the old link is gone.
	f.setMode("ready")
	f.publishGate(reopenGate(t, f.gate))
	f.round(t)
	if link := f.link(routeAccountA); link == nil || link.node != f.new || f.move(routeAccountA) != nil {
		t.Fatalf("not tried again when the network opened: %+v", link)
	}
}

// Whatever ends the need for the link while it is replaced leaves neither a
// process nor a round behind, and nothing connects it again.
func TestAccountLinkMoveEndsWithItsReason(t *testing.T) {
	for name, tc := range map[string]struct {
		end     func(*testing.T, *ferryAccountServer)
		running bool // the round is connecting when it happens
	}{
		"environment stops": {func(t *testing.T, f *ferryAccountServer) {
			if err := f.stopEnvironmentContext(t.Context()); err != nil {
				t.Fatal(err)
			}
		}, true},
		"workbench closes": {func(_ *testing.T, f *ferryAccountServer) { f.beginClose(); f.activities.Wait() }, true},
		"account deleted": {func(t *testing.T, f *ferryAccountServer) {
			f.setAccounts(t)
			f.stopAccountNetworkLink(routeAccountA)
		}, false},
		"account goes out with the environment": {func(t *testing.T, f *ferryAccountServer) {
			f.setAccounts(t, claudeAccount{ID: routeAccountA, Source: "managed", Enabled: true})
		}, false},
		"another run of the environment": {func(_ *testing.T, f *ferryAccountServer) {
			f.accountMoves.mu.Lock()
			f.accountMoves.byID[routeAccountA].run = "earlier"
			f.accountMoves.mu.Unlock()
		}, false},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFerryAccountServer(t)
			f.open(t, routeAccountA)
			if tc.running {
				f.setMode("hang")
			} else {
				f.setMode("fail")
			}
			f.update(t)
			f.moveAccountLinks()
			awaitLink(t, "no attempt", func() bool { return f.attempted() == 2 })
			if !tc.running {
				f.waitForRound(t)
			}
			tc.end(t, f)
			f.waitForRound(t)
			f.setMode("ready")
			f.publishGate(reopenGate(t, f.gate))
			f.round(t)
			if f.attempted() != 2 || f.link(routeAccountA) != nil {
				t.Fatalf("connected again: %d attempts, %+v", f.attempted(), f.link(routeAccountA))
			}
			if name != "workbench closes" && f.move(routeAccountA) != nil {
				t.Fatal("the move is still kept")
			}
		})
	}
}

// Deleting an account waits for the link lock. A move that read the account
// before must not connect it afterwards.
func TestAccountLinkMoveRefusesAnAccountDeletedMeanwhile(t *testing.T) {
	f := newFerryAccountServer(t)
	f.open(t, routeAccountA)
	f.update(t)
	f.setAccounts(t)
	f.stopAccountNetworkLink(routeAccountA)
	err := f.connectAccountNetwork(t.Context(), routeAccountA, f.new, "", func() error { return f.accountExitIs(routeAccountA, f.new, "") })
	if !errors.Is(err, errAccountMoved) || f.attempted() != 1 {
		t.Fatalf("%v, %d attempts", err, f.attempted())
	}
}
