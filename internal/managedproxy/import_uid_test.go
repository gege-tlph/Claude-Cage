package managedproxy

import "testing"

// Upstream issue #1599: a VLESS or VMess node whose user ID is written as uid.
func TestImportReadsUIDAsUUID(t *testing.T) {
	const id = "00000000-0000-4000-8000-000000000000"
	for _, tc := range []struct{ name, yaml, want string }{
		{"vless uid", `proxies: [{name: a, type: vless, server: example.com, port: 443, uid: "` + id + `", tls: true, servername: example.com}]`, id},
		{"vmess uid", `proxies: [{name: a, type: vmess, server: example.com, port: 443, uid: "` + id + `", alterId: 0, cipher: auto}]`, id},
		{"uuid kept", `proxies: [{name: a, type: vless, server: example.com, port: 443, uuid: "` + id + `", uid: "11111111-1111-4111-8111-111111111111", tls: true, servername: example.com}]`, id},
	} {
		nodes, err := Parse([]byte(tc.yaml), "local")
		if err != nil || len(nodes) != 1 {
			t.Fatalf("%s: %v %v", tc.name, nodes, err)
		}
		if got, _ := nodes[0].Config["uuid"].(string); got != tc.want {
			t.Errorf("%s: uuid = %q, want %q (%v)", tc.name, got, tc.want, nodes[0].Config)
		}
	}
	// Other types keep a uid as they had it.
	nodes, err := Parse([]byte(`proxies: [{name: a, type: trojan, server: example.com, port: 443, password: x, uid: kept}]`), "local")
	if err != nil || len(nodes) != 1 {
		t.Fatal(nodes, err)
	}
	if _, ok := nodes[0].Config["uuid"]; ok {
		t.Fatalf("trojan got a uuid: %v", nodes[0].Config)
	}
}
