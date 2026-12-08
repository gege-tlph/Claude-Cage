package workbench

import (
	"context"
	"encoding/json"
	"errors"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Lee-xeo/Claude-Cage/internal/cage"
	"github.com/Lee-xeo/Claude-Cage/internal/managedproxy"
	"github.com/Lee-xeo/Claude-Cage/internal/usererror"
)

func TestNetworkInterfacesListsCardsAndCurrent(t *testing.T) {
	s := testServer(t)
	oldList, oldPhysical := listProxyInterfaces, physicalProxyInterface
	t.Cleanup(func() { listProxyInterfaces, physicalProxyInterface = oldList, oldPhysical })
	listProxyInterfaces = func(context.Context) ([]managedproxy.PhysicalNIC, error) {
		return []managedproxy.PhysicalNIC{
			{Name: "Ethernet", IPv4: "192.168.1.20", DefaultRoute: true, Up: true},
			{Name: "以太网 2"},
		}, nil
	}
	physicalProxyInterface = func(context.Context) (string, error) { return "Ethernet", nil }
	w := request(s, "GET", "/api/network/interfaces", "", "", true)
	if w.Code != 200 {
		t.Fatalf("status %d: %s", w.Code, w.Body)
	}
	var got struct {
		Current    string `json:"current"`
		Interfaces []struct {
			Name         string `json:"name"`
			IPv4         string `json:"ipv4"`
			DefaultRoute bool   `json:"default_route"`
			Up           bool   `json:"up"`
		} `json:"interfaces"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if got.Current != "Ethernet" || len(got.Interfaces) != 2 || got.Interfaces[0].IPv4 != "192.168.1.20" || !got.Interfaces[0].DefaultRoute || got.Interfaces[1].Up {
		t.Fatalf("view %+v", got)
	}
	// Nothing bound and nothing usable: an empty list, not null.
	listProxyInterfaces = func(context.Context) ([]managedproxy.PhysicalNIC, error) { return nil, nil }
	physicalProxyInterface = func(context.Context) (string, error) { return "", errors.New("none") }
	w = request(s, "GET", "/api/network/interfaces", "", "", true)
	if body := strings.TrimSpace(w.Body.String()); w.Code != 200 || body != `{"current":"","interfaces":[]}` {
		t.Fatalf("empty: %d %s", w.Code, body)
	}
	if w := request(s, "GET", "/api/network/interfaces", "", "", false); w.Code != 401 {
		t.Fatalf("unauthenticated: %d", w.Code)
	}
}

func TestOutboundInterfaceSettingAppliesTheNodeAgain(t *testing.T) {
	s := testServer(t)
	oldReapply, oldName := reapplyAfterSettings, managedproxy.OutboundInterface()
	t.Cleanup(func() {
		reapplyAfterSettings = oldReapply
		managedproxy.SetOutboundInterface(oldName)
	})
	var reapplied []string
	var reapplyErr error
	reapplyAfterSettings = func(*Server) error {
		reapplied = append(reapplied, managedproxy.OutboundInterface())
		return reapplyErr
	}
	s.mu.Lock()
	s.proxyNetworkFailures, s.proxyNetworkFailedOn, s.proxyNetworkRetry = 3, "Wi-Fi 2", time.Now().Add(time.Hour)
	s.mu.Unlock()
	cfg, _ := cage.Load(s.configPath)
	save := func(name string) error {
		input := settingsView(cfg, s.preferences)
		input.OutboundInterface = name
		_, p, err := proposedSettings(input, cfg, s.profile)
		if err != nil {
			return err
		}
		return s.apply(savedProfile{cfg, p}, true)
	}
	if err := save("  Ethernet "); err != nil {
		t.Fatal(err)
	}
	if len(reapplied) != 1 || reapplied[0] != "Ethernet" || s.preferences.OutboundInterface != "Ethernet" {
		t.Fatalf("reapplied %v, saved %q", reapplied, s.preferences.OutboundInterface)
	}
	s.mu.Lock()
	failures, failedOn, retry := s.proxyNetworkFailures, s.proxyNetworkFailedOn, s.proxyNetworkRetry
	s.mu.Unlock()
	if failures != 0 || failedOn != "" || !retry.IsZero() {
		t.Fatalf("rebind wait kept: %d %q %v", failures, failedOn, retry)
	}
	// The same card again: nothing to apply.
	if err := save("Ethernet"); err != nil || len(reapplied) != 1 {
		t.Fatalf("unchanged card applied again: %v %v", reapplied, err)
	}
	// A card that cannot be used: saved, and its failure is the job's.
	reapplyErr = usererror.Because("原因是找不到出口网卡「Gone」", "把出口网卡改回自动，或换一张网卡", nil, usererror.ToolInterfaceAuto, usererror.ToolSettingsNetwork)
	if f, ok := usererror.AsFailure(save("Gone")); !ok || f.Tools[0] != usererror.ToolInterfaceAuto {
		t.Fatalf("failure: %v", f)
	}
	data, _ := os.ReadFile(filepath.Join(s.profile, "workbench.json"))
	if !strings.Contains(string(data), `"outbound_interface": "Gone"`) {
		t.Fatalf("card not saved: %s", data)
	}
	// 改回自动.
	reapplyErr = nil
	err := save("")
	data, _ = os.ReadFile(filepath.Join(s.profile, "workbench.json"))
	if err != nil || reapplied[len(reapplied)-1] != "" || strings.Contains(string(data), "outbound_interface") {
		t.Fatalf("automatic: %v %v", reapplied, err)
	}
	for _, bad := range []string{"a\nb", strings.Repeat("x", 257)} {
		if err := save(bad); err == nil {
			t.Fatalf("accepted %q", bad)
		}
	}
}

// Clients predating D31 omit the field; the saved card stays.
func TestOlderSettingsClientKeepsOutboundInterface(t *testing.T) {
	s := testServer(t)
	s.preferences.OutboundInterface = "Ethernet"
	cfg, _ := cage.Load(s.configPath)
	view := settingsView(cfg, s.preferences)
	body, _ := json.Marshal(view)
	var fields map[string]any
	_ = json.Unmarshal(body, &fields)
	if fields["outbound_interface"] != "Ethernet" {
		t.Fatalf("view %v", fields["outbound_interface"])
	}
	delete(fields, "outbound_interface")
	body, _ = json.Marshal(fields)
	r := httptest.NewRequest("POST", "/api/settings", strings.NewReader(string(body)))
	r.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	v, ok := s.proposed(w, r)
	if !ok || v.Preferences.OutboundInterface != "Ethernet" {
		t.Fatalf("older client dropped the card: %q, %v %s", v.Preferences.OutboundInterface, ok, w.Body)
	}
}

// O-1: saving the compatibility mode off applies the node in the settings
// job; changing the card too applies it once.
func TestSettingsSaveAppliesNodeOnceForRelayAndCard(t *testing.T) {
	s := testServer(t)
	oldReapply, oldInUse, oldName := reapplyAfterSettings, bindRelayInUse, managedproxy.OutboundInterface()
	t.Cleanup(func() {
		reapplyAfterSettings, bindRelayInUse = oldReapply, oldInUse
		managedproxy.SetOutboundInterface(oldName)
	})
	reapplies := 0
	reapplyAfterSettings = func(*Server) error { reapplies++; return nil }
	bindRelayInUse = func(string) bool { return true }
	cfg, _ := cage.Load(s.configPath)
	save := func(relayOff bool, card string) {
		t.Helper()
		input := settingsView(cfg, s.preferences)
		input.BindRelayOff, input.OutboundInterface = relayOff, card
		_, p, err := proposedSettings(input, cfg, s.profile)
		if err != nil {
			t.Fatal(err)
		}
		if err = s.apply(savedProfile{cfg, p}, true); err != nil {
			t.Fatal(err)
		}
	}
	verdict := func() {
		t.Helper()
		if err := managedproxy.SaveBindRelayVerdict(s.profile, managedproxy.BindRelayVerdict{Interface: "test-nic0", Network: "10.0.0.0/24"}); err != nil {
			t.Fatal(err)
		}
	}
	verdict()
	save(true, "")
	if reapplies != 1 {
		t.Fatalf("compatibility mode off: %d applies", reapplies)
	}
	if _, ok := managedproxy.LoadBindRelayVerdict(s.profile); ok {
		t.Fatal("verdict kept")
	}
	save(false, "")
	if reapplies != 1 {
		t.Fatalf("turning the mode on applied the node: %d", reapplies)
	}
	verdict()
	save(true, "Ethernet")
	if reapplies != 2 {
		t.Fatalf("both changed: %d applies, want one more", reapplies)
	}
}
