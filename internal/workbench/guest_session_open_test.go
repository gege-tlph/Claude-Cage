package workbench

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// A connection still being opened holds up neither the callers whose time
// runs out, nor close, nor a second opening (upstream #1743).
func TestGuestSessionOpeningHoldsNoLock(t *testing.T) {
	lifetime, end := context.WithCancel(context.Background())
	var starts atomic.Int32
	command := func(ctx context.Context) *exec.Cmd {
		starts.Add(1)
		cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^$")
		cmd.Env = append(os.Environ(), "TEST_GUEST_SESSION_HANG=1")
		return cmd
	}
	g := &guestSession{}
	t.Cleanup(func() {
		end()
		for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
			g.mu.Lock()
			opening := g.opening
			g.mu.Unlock()
			if opening == nil {
				return
			}
		}
		t.Error("the opening did not end with its lifetime")
	})

	var wg sync.WaitGroup
	for range 3 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
			defer cancel()
			began := time.Now()
			_, sent, err := g.run(ctx, lifetime, command, "true")
			if sent || !errors.Is(err, context.DeadlineExceeded) {
				t.Errorf("a caller whose time ran out: sent %v, %v", sent, err)
			}
			if waited := time.Since(began); waited > 2*time.Second {
				t.Errorf("a caller waited %v for an opening past its own time", waited)
			}
		}()
	}
	wg.Wait()
	if n := starts.Load(); n != 1 {
		t.Fatalf("%d connections opened for callers at once, want 1", n)
	}
	began := time.Now()
	g.close()
	if waited := time.Since(began); waited > time.Second {
		t.Fatalf("close waited %v for the opening", waited)
	}
}
