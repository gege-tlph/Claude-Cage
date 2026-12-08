package managedproxy

import "testing"

func TestLinuxDefaultRoutedReadsActiveDefaultRoutes(t *testing.T) {
	routes := "Iface\tDestination\tGateway\tFlags\tRefCnt\tUse\tMetric\tMask\n" +
		"eth0\t00000000\t0101A8C0\t0003\t0\t0\t100\t00000000\n" +
		"wlan0\t00000000\t0100000A\t0203\t0\t0\t50\t00000000\n" +
		"eth1\t0001A8C0\t00000000\t0001\t0\t0\t0\t00FFFFFF\n"
	routed := linuxDefaultRouted(routes)
	if !routed["eth0"] || routed["wlan0"] || routed["eth1"] {
		t.Fatalf("routed %v", routed)
	}
}
