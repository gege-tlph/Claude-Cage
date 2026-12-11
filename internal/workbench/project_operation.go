package workbench

import (
	"context"
	"time"
)

const (
	projectNetworkWait    = 15 * time.Second
	projectOperationRetry = 10 * time.Millisecond
)

// Permit a project request to wait out a periodic network check. Other
// operation conflicts keep their immediate busy response.
func (s *Server) lockProjectOperation(ctx context.Context) bool {
	return s.lockProjectOperationWith(ctx, s.opLock(false))
}

// lockProjectOperationShared: the same, holding the lock shared, beside the
// Claude Desktop install (op_shared.go); release with lock.unlock().
func (s *Server) lockProjectOperationShared(ctx context.Context) (opLock, bool) {
	lock := s.opLock(true)
	return lock, s.lockProjectOperationWith(ctx, lock)
}

func (s *Server) lockProjectOperationWith(ctx context.Context, lock opLock) bool {
	epoch, _ := ctx.Value(accountEpochKey{}).(context.Context)
	if ctx.Err() != nil || (epoch != nil && epoch.Err() != nil) {
		return false
	}
	s.mu.Lock()
	if lock.tryLock() {
		s.mu.Unlock()
		if ctx.Err() != nil || (epoch != nil && epoch.Err() != nil) {
			lock.unlock()
			return false
		}
		return true
	}
	done := s.networkMonitorDone
	if done == nil || !s.ready || s.closing || lock.busy() {
		s.mu.Unlock()
		return false
	}
	s.projectOperationWaiters++
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		s.projectOperationWaiters--
		s.mu.Unlock()
	}()

	wait, cancel := context.WithTimeout(ctx, projectNetworkWait)
	defer cancel()
	var accountDone <-chan struct{}
	if epoch != nil {
		accountDone = epoch.Done()
	}
	select {
	case <-wait.Done():
		return false
	case <-accountDone:
		return false
	case <-done:
	}
	// A peer project request or the environment monitor may acquire the lock
	// first. Retry within the original deadline, without extending the wait.
	retry := time.NewTicker(projectOperationRetry)
	defer retry.Stop()
	for {
		if wait.Err() != nil || (epoch != nil && epoch.Err() != nil) {
			return false
		}
		s.mu.Lock()
		eligible := s.ready && !s.closing && !lock.busy()
		acquired := eligible && lock.tryLock()
		s.mu.Unlock()
		if !eligible {
			return false
		}
		if acquired {
			if wait.Err() != nil || (epoch != nil && epoch.Err() != nil) {
				lock.unlock()
				return false
			}
			return true
		}
		select {
		case <-wait.Done():
			return false
		case <-accountDone:
			return false
		case <-retry.C:
		}
	}
}
