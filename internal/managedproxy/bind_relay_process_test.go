package managedproxy

import (
	"context"
	"encoding/json"
	"errors"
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

// The reserved node counts as the relay only with the recorded address,
// port and user (review A3); BoundInterface then names the relay's
// interface, and the core must bind none itself.
func TestBoundInterfaceRecognizesOnlyTheRecordedBindRelay(t *testing.T) {
	profile := t.TempDir()
	record := bindRelayRecord{Protocol: bindRelayProtocol, Port: 41234, Username: "u1", Interface: "WLAN", Process: []byte(`{}`)}
	data, _ := json.Marshal(record)
	if err := Write(bindRelayRecordPath(profile), data); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(Dir(profile), "config.yaml")
	write := func(global, port, user string) {
		t.Helper()
		config := "proxies:\n  - {name: " + BindRelayName + ", type: socks5, server: 127.0.0.1, port: " + port + ", username: " + user + ", password: p, udp: true}\n  - {name: n1, type: ss, server: 192.0.2.1, port: 443, dialer-proxy: " + BindRelayName + "}\n"
		if global != "" {
			config = "interface-name: " + global + "\n" + config
		}
		if err := Write(path, []byte(config)); err != nil {
			t.Fatal(err)
		}
	}
	write("", "41234", "u1")
	if bound, err := BoundInterface(path); err != nil || bound != "WLAN" {
		t.Fatalf("relay mode: %q %v", bound, err)
	}
	if record, err := configBindRelay(path); err != nil || record == nil || record.Port != 41234 {
		t.Fatalf("configBindRelay: %+v %v", record, err)
	}
	write("WLAN", "41234", "u1")
	if _, err := BoundInterface(path); err == nil {
		t.Fatal("relay mode with a global interface-name passed")
	}
	for _, c := range [][2]string{{"41235", "u1"}, {"41234", "u2"}} {
		write("", c[0], c[1])
		if _, err := BoundInterface(path); !errors.Is(err, ErrLocalProxyNode) {
			t.Fatalf("%v: %v, want a local proxy node", c, err)
		}
	}
	write("", "41234", "u1")
	_ = os.Remove(bindRelayRecordPath(profile))
	if _, err := BoundInterface(path); !errors.Is(err, ErrLocalProxyNode) {
		t.Fatalf("without a record: %v", err)
	}
}
