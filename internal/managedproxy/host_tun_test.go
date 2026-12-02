package managedproxy

import (
	"slices"
	"testing"
)

func TestTUNRouteInterfacesSkipsUplinks(t *testing.T) {
	uplinks := map[uint32]windowsPhysicalAdapter{
		7:  {name: "WLAN"},
		12: {name: "vEthernet (External)"}, // Hyper-V external switch: an uplink
	}
	got := tunRouteInterfaces(uplinks, []uint32{7, 12, 31, 31, 0, 44})
	if want := []uint32{31, 44}; !slices.Equal(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}
	if got := tunRouteInterfaces(uplinks, []uint32{7, 12}); len(got) != 0 {
		t.Fatalf("only uplinks: got %v", got)
	}
}
