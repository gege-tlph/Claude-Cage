package workbench

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/Lee-xeo/Claude-Cage/internal/diagnostics"
)

// Ferry can move an account to another exit while its terminals, browser or
// Desktop run. Their network goes through the link made when they opened, to
// an exit that is gone by then. accountMoves are the accounts whose link is to
// follow; the network monitor connects them once the network is open. An exit
// the user changes needs none of this: the account's windows close first.
type accountMoves struct {
	mu     sync.Mutex
	byID   map[string]*accountMove
	cancel context.CancelFunc // of the round that runs now
}

// accountMove is one account that waits; accountMoves.mu guards it.
type accountMove struct {
	// asked counts the moves, so a round does not end a later one.
	asked int
	// linked: the account had a live link. A round replaces it and can fail
	// after that, so its absence later does not mean nothing needs one.
	linked bool
	// run is the environment's run the link belongs to. No session outlives it.
	run string
	// epoch is the opening of the network the last attempt was in. A later
	// opening is tried at once, the same one after delay.
	epoch uint64
	next  time.Time
	delay time.Duration
}

const (
	accountMoveRetryDelay    = 15 * time.Second
	accountMoveRetryMaxDelay = 5 * time.Minute
)

// add has the links of these accounts follow their saved exit.
func (m *accountMoves) add(ids ...string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.byID == nil {
		m.byID = map[string]*accountMove{}
	}
	for _, id := range ids {
		move := m.byID[id]
		if move == nil {
			move = &accountMove{}
			m.byID[id] = move
		}
		move.asked++
		move.epoch, move.delay = 0, 0
	}
}

func (m *accountMoves) forget(id string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.byID, id)
}

// stop drops every move and ends the round that runs.
func (m *accountMoves) stop() {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.byID = nil
	if m.cancel != nil {
		m.cancel()
	}
}

func (m *accountMoves) waiting() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return len(m.byID) > 0 && m.cancel == nil
}

// moveAccountLinks starts a round for the moves that are due. The caller holds
// no lock and does not wait: a connection can take as long as SSH does.
func (s *Server) moveAccountLinks() {
	m := &s.accountMoves
	if !m.waiting() {
		return
	}
	now := time.Now()
	s.mu.Lock()
	open := s.ready && !s.networkMonitorBlockedLocked() && s.networkOpenLocked(now)
	gate := s.safety.Gate
	s.mu.Unlock()
	if !open {
		return
	}
	// Closing the workbench ends the round and waits for it.
	ctx, done, err := s.beginActivity(context.Background())
	if err != nil {
		return
	}
	ctx, cancel := context.WithCancel(ctx)
	m.mu.Lock()
	var due []string
	for id, move := range m.byID {
		if move.run != "" && move.run != gate.RunID {
			delete(m.byID, id)
			continue
		}
		move.run = gate.RunID
		if move.epoch == gate.Epoch && now.Before(move.next) {
			continue
		}
		if move.epoch != gate.Epoch {
			move.delay = 0
		}
		move.epoch = gate.Epoch
		due = append(due, id)
	}
	if len(due) == 0 || m.cancel != nil {
		m.mu.Unlock()
		cancel()
		done()
		return
	}
	m.cancel = cancel
	m.mu.Unlock()
	go func() {
		defer done()
		defer func() {
			m.mu.Lock()
			m.cancel = nil
			m.mu.Unlock()
			cancel()
		}()
		for _, id := range due {
			if ctx.Err() != nil {
				return
			}
			s.moveAccountLink(ctx, id)
		}
	}()
}

// errAccountMoved: the account changed while its link waited to be replaced.
var errAccountMoved = errors.New("the account's exit changed meanwhile")

func (s *Server) moveAccountLink(ctx context.Context, id string) {
	m := &s.accountMoves
	exit, via, err := s.savedAccountExit(id)
	live := s.accountNetworks.live(id)
	m.mu.Lock()
	move := m.byID[id]
	if move == nil {
		m.mu.Unlock()
		return
	}
	move.linked = move.linked || live
	if err == nil && (exit == "" || !move.linked) {
		delete(m.byID, id)
		m.mu.Unlock()
		return
	}
	asked := move.asked
	m.mu.Unlock()
	if err == nil {
		// Read again under the link lock: deleting the account saves the list
		// first and ends the link under that lock afterwards.
		err = s.connectAccountNetwork(ctx, id, exit, via, func() error {
			if err := ctx.Err(); err != nil {
				return err
			}
			return s.accountExitIs(id, exit, via)
		})
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.byID[id] != move || ctx.Err() != nil {
		return
	}
	if err == nil {
		if move.asked == asked {
			delete(m.byID, id)
		}
		diagnostics.Log("info", "account-network", "running sessions follow the account to its new exit")
		return
	}
	if move.asked != asked {
		return // Moved again meanwhile: due at once.
	}
	move.delay = min(max(2*move.delay, accountMoveRetryDelay), accountMoveRetryMaxDelay)
	move.next = time.Now().Add(move.delay)
	diagnostics.Log("warn", "account-network", fmt.Sprintf("running sessions could not follow the account to its new exit; next attempt in %s err=%v", move.delay, err))
}

// savedAccountExit is the exit and 前置 of an account, or of the account being
// added, as saved now; none without the account or an exit of its own. It
// takes no lock: the list is replaced atomically.
func (s *Server) savedAccountExit(id string) (exit, via string, err error) {
	list, err := s.loadClaudeAccounts()
	if err != nil {
		return "", "", err
	}
	if a := list.find(id); a != nil {
		return a.ProxyNodeID, a.ProxyViaID, nil
	}
	if id == list.PendingLogin {
		return list.PendingProxyNode, list.PendingProxyVia, nil
	}
	return "", "", nil
}

// accountExitIs fails unless the account still has this exit and 前置.
func (s *Server) accountExitIs(id, exit, via string) error {
	nowExit, nowVia, err := s.savedAccountExit(id)
	if err == nil && (nowExit != exit || nowVia != via) {
		return errAccountMoved
	}
	return err
}

// live says the account has a link that has not ended.
func (m *accountNetworks) live(id string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	link := m.links[id]
	if link == nil {
		return false
	}
	select {
	case <-link.done:
		return false
	default:
		return true
	}
}
