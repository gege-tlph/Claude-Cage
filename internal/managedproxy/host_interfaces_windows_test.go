package managedproxy

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"slices"
	"testing"

	"golang.org/x/sys/windows"
)

// describeInterfaces writes down what callers of hostInterfaces read.
func describeInterfaces(t *testing.T, list func() ([]net.Interface, func(net.Interface) ([]net.Addr, error), error)) []string {
	t.Helper()
	interfaces, addrsOf, err := list()
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, iface := range interfaces {
		addrs, err := addrsOf(iface)
		if err != nil {
			t.Fatal(err)
		}
		// Anycast addresses are left out: they are no *net.IPNet.
		addrs = slices.DeleteFunc(addrs, func(a net.Addr) bool { _, ok := a.(*net.IPNet); return !ok })
		out = append(out, fmt.Sprintf("%d %q %v %v", iface.Index, iface.Name, iface.Flags&(net.FlagUp|net.FlagRunning|net.FlagLoopback), addrs))
	}
	slices.Sort(out)
	return out
}

func requireStandardInterfaces(t *testing.T) {
	t.Helper()
	var got, want []string
	// The network can change between the two reads; a real difference persists.
	for range 5 {
		if got, want = describeInterfaces(t, hostInterfaces), describeInterfaces(t, netHostInterfaces); slices.Equal(got, want) {
			return
		}
	}
	t.Fatalf("interfaces %v\nwant %v", got, want)
}

func TestHostInterfacesMatchStandardList(t *testing.T) {
	requireStandardInterfaces(t)
}

func TestHostInterfaceChecksReadAdaptersOnce(t *testing.T) {
	origAdapters, origList := getAdaptersAddresses, listNetInterfaces
	t.Cleanup(func() { getAdaptersAddresses, listNetInterfaces = origAdapters, origList })
	reads := 0
	getAdaptersAddresses = func(family, flags uint32, reserved uintptr, first *windows.IpAdapterAddresses, size *uint32) error {
		err := origAdapters(family, flags, reserved, first, size)
		if err == nil { // Not a call that only asked for a larger buffer.
			reads++
		}
		return err
	}
	listNetInterfaces = func() ([]net.Interface, error) {
		t.Error("read the adapters again through net.Interfaces")
		return origList()
	}
	const loopback = "Loopback Pseudo-Interface 1"
	for name, check := range map[string]func(){
		"systemHostInterfaces": func() { _, _ = systemHostInterfaces() },
		"InterfaceAvailable":   func() { InterfaceAvailable(loopback) },
		"BindRelayNetwork":     func() { BindRelayNetwork(loopback) },
	} {
		reads = 0
		if check(); reads != 1 {
			t.Errorf("%s read the adapters %d times, want 1", name, reads)
		}
	}
}

func TestHostInterfacesWithoutFastList(t *testing.T) {
	orig := getAdaptersAddresses
	t.Cleanup(func() { getAdaptersAddresses = orig })
	getAdaptersAddresses = func(uint32, uint32, uintptr, *windows.IpAdapterAddresses, *uint32) error {
		return windows.ERROR_NOT_SUPPORTED
	}
	requireStandardInterfaces(t)
}

func TestReadWindowsAdaptersWhenDNSFlagRefused(t *testing.T) {
	orig := getAdaptersAddresses
	t.Cleanup(func() { getAdaptersAddresses = orig })
	refused := 0
	getAdaptersAddresses = func(family, flags uint32, reserved uintptr, first *windows.IpAdapterAddresses, size *uint32) error {
		if flags&skipAdapterDNSInfo != 0 {
			refused++
			*size = 0
			return windows.ERROR_INVALID_PARAMETER
		}
		return orig(family, flags, reserved, first, size)
	}
	first, err := readWindowsAdapters(context.Background())
	if err != nil || first == nil || refused != 1 {
		t.Fatalf("adapters read: %v, error %v, flag refused %d times", first != nil, err, refused)
	}
}

// A node on this machine must stay blocked when the address table is missing.
func TestLocalNodeBlockedWithoutAddressTable(t *testing.T) {
	orig := unicastAddrs
	t.Cleanup(func() { unicastAddrs = orig })
	addrs, err := net.InterfaceAddrs()
	if err != nil {
		t.Fatal(err)
	}
	for _, addr := range addrs {
		p, err := netip.ParsePrefix(addr.String())
		if err != nil || p.Addr().IsLoopback() {
			continue
		}
		for name, table := range map[string]func() ([]net.Addr, error){
			"read":   orig,
			"failed": func() ([]net.Addr, error) { return nil, errors.New("table unavailable") },
			"empty":  func() ([]net.Addr, error) { return nil, nil },
		} {
			unicastAddrs = table
			if local := newLocalServers(); !local.contains(p.Addr().String()) {
				t.Errorf("address table %s: accepted a node on this machine", name)
			}
		}
		return
	}
	t.Skip("no address beyond loopback")
}
