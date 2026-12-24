package workbench

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"sync"
	"time"

	"github.com/Lee-xeo/Claude-Cage/internal/cage"
	"github.com/Lee-xeo/Claude-Cage/internal/diagnostics"
)

const (
	// templateSpaceDelay leaves the programs of an environment that just
	// came up time to start.
	templateSpaceDelay = 2 * time.Minute
	// templateSpaceRetry: a job ran, the template was in use, or the
	// computer was on battery.
	templateSpaceRetry = 10 * time.Minute
)

// templateSpace has the base template compressed in the background
// (cage.CompressTemplate) after an environment came up: a new template, one
// kept from an earlier version, one built or moved since. The disk itself
// says whether that was done. A failure is only logged: the environment does
// not use the template, and the next start tries again.
type templateSpace struct {
	mu      sync.Mutex
	planned bool
	running chan struct{} // closed when the compression ends; nil without one
	// Tests replace these.
	compress func(state string) (before, after int64, err error)
	later    func(time.Duration, func())
}

// planTemplateCompression has compressTemplate run once the delay is over,
// unless that is planned already.
func (s *Server) planTemplateCompression(delay time.Duration) {
	t := &s.templateSpace
	if !cage.TemplateCompression && t.compress == nil || !s.localVMStorage() {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.planned {
		return
	}
	t.planned = true
	if t.later != nil {
		t.later(delay, s.compressTemplate)
		return
	}
	time.AfterFunc(delay, s.compressTemplate)
}

func (s *Server) compressTemplate() {
	t := &s.templateSpace
	compress := t.compress
	if compress == nil {
		compress = cage.CompressTemplate
	}
	done := make(chan struct{})
	t.mu.Lock()
	t.planned = false
	if t.running != nil {
		t.mu.Unlock()
		return
	}
	t.running = done
	t.mu.Unlock()
	finished := func() {
		t.mu.Lock()
		t.running = nil
		t.mu.Unlock()
		close(done)
	}
	s.mu.Lock()
	up := s.ready && !s.closing
	s.mu.Unlock()
	if !up {
		// The next start plans it again.
		finished()
		return
	}
	// Asked once running is set: a job that starts after this finds it
	// (awaitTemplate).
	if s.busy() {
		finished()
		s.planTemplateCompression(templateSpaceRetry)
		return
	}
	before, after, err := compress(filepath.Join(s.profile, "state"))
	finished()
	switch {
	case errors.Is(err, cage.ErrTemplateLater):
		s.planTemplateCompression(templateSpaceRetry)
	case err != nil:
		diagnostics.Log("warn", "storage", "the base template stays uncompressed: "+diagnostics.Redact(err.Error()))
	case before > 0:
		diagnostics.Log("info", "storage", fmt.Sprintf("the base template takes %d MiB, before %d MiB", after>>20, before>>20))
	}
}

// awaitTemplate waits for a compression that runs to end. Until then Windows
// refuses to rename the folders the template is in.
func (s *Server) awaitTemplate(ctx context.Context) error {
	t := &s.templateSpace
	t.mu.Lock()
	running := t.running
	t.mu.Unlock()
	if running == nil {
		return nil
	}
	s.setMessage("正在等待基础模板压缩完成…")
	select {
	case <-running:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}
