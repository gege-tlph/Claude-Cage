package managedproxy

import (
	"context"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"syscall"
	"testing"
)

// TestMain lets the test binary stand in for cage.exe as the relay process.
func TestMain(m *testing.M) {
	if len(os.Args) == 3 && os.Args[1] == "proxy-bind-relay" {
		ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
		defer stop()
		if err := RunBindRelay(ctx, os.Args[2]); err != nil {
			os.Exit(1)
		}
		os.Exit(0)
	}
	os.Exit(m.Run())
}

func TestBindRelayProcessStartsChecksAndStops(t *testing.T) {
	if runtime.GOOS != "windows" && runtime.GOOS != "linux" {
		t.Skip("the relay runs on Windows and Linux only")
	}
	profile := t.TempDir()
	cfg := BindRelayConfig{Username: "u-" + randomRelaySecret(), Password: randomRelaySecret(), Interface: "test0", Allow: []string{"192.0.2.1:443"}}
	record, err := startBindRelay(context.Background(), profile, cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = stopBindRelay(profile) })
	if record.Port == 0 || !bindRelayProcessRunning(record.Process) {
		t.Fatalf("record %+v", record)
	}
	if err := checkBindRelay(context.Background(), profile, record.Port); err != nil {
		t.Fatal(err)
	}
	if err := checkBindRelay(context.Background(), profile, record.Port+1); err == nil {
		t.Fatal("a different port passed")
	}
	if err := bindRelayHandshake(context.Background(), record.Port, cfg.Username, "wrong"); err == nil {
		t.Fatal("wrong password accepted")
	}
	// Starting again replaces the relay: the old process is gone.
	again, err := startBindRelay(context.Background(), profile, cfg)
	if err != nil {
		t.Fatal(err)
	}
	if bindRelayProcessRunning(record.Process) {
		t.Fatal("the earlier relay still runs")
	}
	if err := stopBindRelay(profile); err != nil {
		t.Fatal(err)
	}
	if bindRelayProcessRunning(again.Process) {
		t.Fatal("stop left the relay running")
	}
	if _, err := os.Stat(filepath.Join(Dir(profile), "bind-relay.json")); !os.IsNotExist(err) {
		t.Fatal("record left behind", err)
	}
	if err := checkBindRelay(context.Background(), profile, again.Port); err == nil {
		t.Fatal("a stopped relay passed")
	}
	if err := stopBindRelay(profile); err != nil {
		t.Fatal("stopping twice", err)
	}
}
