package managedproxy

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"testing"

	"go.yaml.in/yaml/v3"
)

// Nodes of a store written by any version say udp: false; the rules of the
// account routes must take them all the same.
func TestAccountUDPEntryNamesEveryRoute(t *testing.T) {
	store, profile, ids := accountRouteStore(t)
	rendered, err := store.Runtime(profile)
	if err != nil {
		t.Fatal(err)
	}
	var parsed struct {
		Proxies   []map[string]any
		Listeners []struct {
			Name, Cipher, Password, Proxy string
			Port                          int
			Users                         map[string]string
		}
	}
	if err := yaml.Unmarshal(store.addUDPEntry(profile, rendered), &parsed); err != nil {
		t.Fatal(err)
	}
	if len(parsed.Listeners) != 2 || parsed.Listeners[1].Proxy != "" || parsed.Listeners[1].Cipher != AccountUDPCipher {
		t.Fatalf("%+v", parsed.Listeners)
	}
	for _, proxy := range parsed.Proxies {
		if proxy["udp"] != true {
			t.Errorf("%v is passed over for UDP", proxy["name"])
		}
	}
	accounts := parsed.Listeners[1]
	seen := map[string]bool{}
	for name, id := range ids {
		entry, err := store.AccountUDPEntry(profile, id)
		if err != nil {
			t.Fatal(name, err)
		}
		key := base64.StdEncoding.EncodeToString(entry.Key[:])
		if entry.Port != accounts.Port || base64.StdEncoding.EncodeToString(entry.Server[:]) != accounts.Password || accounts.Users[nodeUser(id)] != key || seen[key] {
			t.Errorf("%s: %+v", name, entry)
		}
		seen[key] = true
	}
	if _, err := store.AccountUDPEntry(profile, "000000000000000000000000"); err == nil {
		t.Error("an entry for an unknown route")
	}
	// A core of an earlier version recorded no such port.
	data, _ := json.Marshal(UDPEntry{Port: 20000, Password: "p"})
	if err := Write(filepath.Join(Dir(profile), UDPEntryFile), data); err != nil {
		t.Fatal(err)
	}
	if _, err := store.AccountUDPEntry(profile, ids["vps"]); !errors.Is(err, ErrNoUDPEntry) {
		t.Errorf("%v", err)
	}
}

func TestUDPEntryOfACoreStart(t *testing.T) {
	profile := t.TempDir()
	s, err := Load(profile)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := LoadUDPEntry(profile); !errors.Is(err, ErrNoUDPEntry) {
		t.Fatalf("an entry before any start: %v", err)
	}
	rendered := []byte("mixed-port: 17896\nproxies: []\nrules:\n    - MATCH,REJECT\n")
	read := func(config []byte) map[string]any {
		t.Helper()
		var parsed struct {
			Port      int              `yaml:"mixed-port"`
			Rules     []string         `yaml:"rules"`
			Listeners []map[string]any `yaml:"listeners"`
		}
		if err := yaml.Unmarshal(config, &parsed); err != nil {
			t.Fatal(err)
		}
		if parsed.Port != 17896 || len(parsed.Rules) != 1 || parsed.Rules[0] != "MATCH,REJECT" || len(parsed.Listeners) != 1 {
			t.Fatalf("%+v", parsed)
		}
		return parsed.Listeners[0]
	}
	listener := read(s.addUDPEntry(profile, rendered))
	entry, err := LoadUDPEntry(profile)
	if err != nil {
		t.Fatal(err)
	}
	for key, want := range map[string]any{"type": "shadowsocks", "listen": "127.0.0.1", "port": entry.Port, "cipher": UDPEntryCipher, "password": entry.Password, "udp": true, "proxy": Group} {
		if listener[key] != want {
			t.Errorf("%s = %v, want %v", key, listener[key], want)
		}
	}
	if entry.Password == s.Auth || entry.Port == s.Port {
		t.Fatal("the entry shares the mixed port's credential or port")
	}
	// The next start keeps the port while it is free, and takes another when
	// either side of it is in use.
	read(s.addUDPEntry(profile, rendered))
	if again, err := LoadUDPEntry(profile); err != nil || again != entry {
		t.Fatalf("%+v %v", again, err)
	}
	taken, err := net.ListenPacket("udp4", fmt.Sprintf("127.0.0.1:%d", entry.Port))
	if err != nil {
		t.Fatal(err)
	}
	defer taken.Close()
	read(s.addUDPEntry(profile, rendered))
	if moved, err := LoadUDPEntry(profile); err != nil || moved.Port == entry.Port {
		t.Fatalf("%+v %v", moved, err)
	}
	// The store's own config never has the entry: neither a preflight core
	// nor a comparison of two stores sees it.
	path := filepath.Join(Dir(profile), UDPEntryFile)
	if err := os.WriteFile(path, []byte("{"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadUDPEntry(profile); err == nil {
		t.Fatal("read a damaged record")
	}
}
