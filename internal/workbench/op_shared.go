package workbench

import (
	"context"
	"time"
)

// The environment operation lock s.op is a sync.RWMutex. Every operation and
// job takes it exclusively, as before, with two exceptions (方案 2,
// notes/desktop-lane-1212/lock-design.md, cage-6d 12-12):
//
//   - The Claude Desktop install's job holds it shared for its whole run
//     (sharedJobKind). It touches only the guest's package system and the
//     Desktop's own files, nothing the short operations below touch.
//   - A few short operations the user may start meanwhile hold it shared too,
//     one at a time (opShared): 新建终端 (POST /api/terminals, but no sign-in
//     of an account with its own browser, which rewrites the Desktop's files),
//     添加项目, 编辑项目 and 重命名 (projects/save, projects/open), 移除项目,
//     打开文件 and 恢复编辑器 (browser editor, editor-restart), closing a
//     Claude Code terminal (setSessionArchived), and a session's 置顶 and
//     重命名 (updateSessionMetadata; button audit, cage-6d 12-12).
//
// So a shared operation still excludes every other operation and job, and
// every other shared operation, but runs beside the install. Shared holders
// only ever try: an RWMutex is not reentrant, and once a writer waits (a job's
// worker, a stop) it lets no new reader in.
func sharedJobKind(kind string) bool { return kind == "claude-desktop-install" }

// tryLockShared takes the operation lock shared, for an operation that may
// run beside the install. Both steps only try, so their order cannot
// deadlock with anything.
func (s *Server) tryLockShared() bool {
	if !s.opShared.TryLock() {
		return false
	}
	if !s.op.TryRLock() {
		s.opShared.Unlock()
		return false
	}
	return true
}

func (s *Server) unlockShared() {
	s.op.RUnlock()
	s.opShared.Unlock()
}

// busyForShared is busy() for a shared operation: a running job other than
// the install. Checked, like busy(), once the lock is held.
func (s *Server) busyForShared() bool {
	job := s.jobs.snapshot()
	return job.Running && !sharedJobKind(job.Kind)
}

// opLock is one way to hold s.op: exclusive, or shared.
type opLock struct {
	s      *Server
	shared bool
}

func (s *Server) opLock(shared bool) opLock { return opLock{s: s, shared: shared} }

func (l opLock) tryLock() bool {
	if l.shared {
		return l.s.tryLockShared()
	}
	return l.s.op.TryLock()
}

func (l opLock) unlock() {
	if l.shared {
		l.s.unlockShared()
		return
	}
	l.s.op.Unlock()
}

// busy: a job runs that this hold must not run beside.
func (l opLock) busy() bool {
	if l.shared {
		return l.s.busyForShared()
	}
	return l.s.busy()
}

const opLockPoll = 25 * time.Millisecond

// waitOpLock takes s.op by trying every 25 ms until ctx ends, as
// lockCompletion does, for what used to wait in a blocking Lock(). A blocking
// Lock() issued while the install holds the lock shared would queue as a
// writer and shut every shared operation out until the install ends; trying
// never queues. The meaning of the hold is unchanged. It tries once even when
// ctx has already ended. The error is ctx's cause; the caller keeps the
// outcome it has for a request whose client is gone, or skips background
// work (see each caller).
func (s *Server) waitOpLock(ctx context.Context, shared bool) error {
	lock := s.opLock(shared)
	if lock.tryLock() {
		return nil
	}
	tick := time.NewTicker(opLockPoll)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return context.Cause(ctx)
		case <-tick.C:
		}
		if lock.tryLock() {
			return nil
		}
	}
}
