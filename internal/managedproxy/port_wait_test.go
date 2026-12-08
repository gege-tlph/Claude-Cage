package managedproxy

import (
	"context"
	"net"
	"testing"
	"time"
)

// #1612: a port the stopped core still holds is waited for; one that stays
// taken is reported after the wait.
func TestWaitPortFree(t *testing.T) {
	l, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := l.Addr().(*net.TCPAddr).Port
	go func() {
		time.Sleep(300 * time.Millisecond)
		l.Close()
	}()
	if err := waitPortFree(context.Background(), port, 3*time.Second); err != nil {
		t.Fatalf("port freed during the wait: %v", err)
	}
	taken, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer taken.Close()
	start := time.Now()
	if err := waitPortFree(context.Background(), taken.Addr().(*net.TCPAddr).Port, 300*time.Millisecond); err == nil || time.Since(start) < 300*time.Millisecond {
		t.Fatalf("a taken port: %v after %v", err, time.Since(start))
	}
}
