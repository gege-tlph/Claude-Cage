package main

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/Lee-xeo/Claude-Cage/internal/cage"
	"github.com/Lee-xeo/Claude-Cage/internal/managedproxy"
)

// H777-1: after proxy-stop in the interface-binding compatibility mode the
// runtime config still dials through the stopped relay. proxy-start must
// start the core again, not report a local proxy node and refuse.
func TestProxyStartAfterStopInBindRelayMode(t *testing.T) {
	profile := t.TempDir()
	t.Setenv(cage.ConfigEnv, filepath.Join(profile, "config.json"))
	p, _ := managedproxy.Load(profile)
	if err := p.Import("qa", "", []byte(`proxies: [{name: qa, type: ss, server: 203.0.113.10, port: 8388, cipher: aes-128-gcm, password: x}]`), "qa", 0, ""); err != nil {
		t.Fatal(err)
	}
	p.Revision = "applied"
	p.Selected = p.Sources[0].Nodes[0].ID
	if err := p.Save(profile); err != nil {
		t.Fatal(err)
	}
	relayed := "proxies:\n" +
		"  - {name: " + managedproxy.BindRelayName + ", type: socks5, server: 127.0.0.1, port: 41234, username: cage-0123456789ab, password: s, udp: true}\n" +
		"  - {name: " + p.Selected + ", type: ss, server: 203.0.113.10, port: 8388, dialer-proxy: " + managedproxy.BindRelayName + "}\n"
	if err := managedproxy.Write(filepath.Join(managedproxy.Dir(profile), "config.yaml"), []byte(relayed)); err != nil {
		t.Fatal(err)
	}
	physical, start := physicalProxyInterface, startManagedProxy
	t.Cleanup(func() { physicalProxyInterface, startManagedProxy = physical, start })
	physicalProxyInterface = func(context.Context) (string, error) { return "test-nic0", nil }
	started := 0
	startManagedProxy = func(context.Context, string, managedproxy.Store) error { started++; return nil }

	cfg := cage.Config{ProxyURL: p.Endpoint(), ProxyRevision: p.Revision}
	if err := proxyCommand("proxy-stop", profile, cfg); err != nil {
		t.Fatalf("proxy-stop: %v", err)
	}
	if err := proxyCommand("proxy-start", profile, cfg); err != nil {
		t.Fatalf("proxy-start: %v", err)
	}
	if started != 1 {
		t.Fatalf("core started %d times", started)
	}
}
