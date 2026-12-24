package managedproxy

import (
	"encoding/json"
	"errors"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/Lee-xeo/Claude-Cage/internal/host"
	"go.yaml.in/yaml/v3"
)

// bindRelayVerdict is the program's finding that the core's binding fails on
// an interface and a bound source address works there (design: 判定). The
// workbench writes it when its A/B dials agree and removes it when the user
// turns the compatibility mode off; the core starts in relay mode only while
// it names the interface the core binds.
type BindRelayVerdict struct {
	Interface string    `json:"interface"`
	Network   string    `json:"network,omitempty"`
	Decided   time.Time `json:"decided"`
}

func bindRelayVerdictPath(profile string) string {
	return filepath.Join(Dir(profile), "bind-relay-verdict.json")
}

// SaveBindRelayVerdict records that the relay is needed on v.Interface.
func SaveBindRelayVerdict(profile string, v BindRelayVerdict) error {
	if v.Interface == "" {
		return errors.New("bind relay verdict without an interface")
	}
	data, err := json.Marshal(v)
	if err != nil {
		return err
	}
	return Write(bindRelayVerdictPath(profile), data)
}

// ClearBindRelayVerdict forgets the finding: the next core start binds the
// interface directly again.
func ClearBindRelayVerdict(profile string) error {
	if err := os.Remove(bindRelayVerdictPath(profile)); err != nil && !os.IsNotExist(err) {
		return err
	}
	return nil
}

// LoadBindRelayVerdict reads the finding; ok is false without one.
func LoadBindRelayVerdict(profile string) (BindRelayVerdict, bool) {
	var v BindRelayVerdict
	path := bindRelayVerdictPath(profile)
	if host.CheckPrivateFile(path) != nil {
		return v, false
	}
	data, err := os.ReadFile(path)
	if err != nil || len(data) > 4096 || json.Unmarshal(data, &v) != nil || v.Interface == "" {
		return BindRelayVerdict{}, false
	}
	return v, true
}

// bindRelayWanted: the core binding iface starts in relay mode. A verdict
// holds for the network it was made on: on another one the default binding
// comes back, and a failure there is checked anew (design: 收回).
func bindRelayWanted(profile, iface string) bool {
	v, ok := LoadBindRelayVerdict(profile)
	return ok && bindRelaySupported && v.Interface == iface && v.Network == BindRelayNetwork(iface)
}

// BindRelayNetwork names the IPv4 network iface is on ("192.168.1.0/24"),
// or "" without one.
func BindRelayNetwork(iface string) string {
	if iface == "" {
		return ""
	}
	interfaces, addrsOf, err := hostInterfaces()
	if err != nil {
		return ""
	}
	i := slices.IndexFunc(interfaces, func(i net.Interface) bool { return i.Name == iface })
	if i < 0 {
		return ""
	}
	addrs, err := addrsOf(interfaces[i])
	if err != nil {
		return ""
	}
	for _, a := range addrs {
		prefix, err := netip.ParsePrefix(a.String())
		if err != nil {
			continue
		}
		if addr := prefix.Addr().Unmap(); addr.Is4() && !addr.IsLoopback() && !addr.IsLinkLocalUnicast() && !addr.IsUnspecified() {
			return netip.PrefixFrom(addr, prefix.Bits()).Masked().String()
		}
	}
	return ""
}

// runtimeBindRelay finds the relay node in a runtime config's proxies. A
// node of the reserved name counts as the relay only when its address, port
// and user name are those of the relay recorded beside configPath (review
// A3); any other node of that name is a local proxy node. Runtime node names
// are the program's own, so a node of the relay's exact shape is one this
// program wrote: without a matching record its relay has stopped (the core
// was stopped in relay mode, H777-1), which is not a local proxy node.
func runtimeBindRelay(configPath string, proxies []map[string]any) (*bindRelayRecord, error) {
	for _, proxy := range proxies {
		if name, _ := proxy["name"].(string); name != BindRelayName {
			continue
		}
		typ, _ := proxy["type"].(string)
		server, _ := proxy["server"].(string)
		user, _ := proxy["username"].(string)
		if typ != "socks5" || server != localRelayHost || !bindRelayUserName(user) {
			return nil, ErrLocalProxyNode
		}
		record, err := readBindRelayRecord(filepath.Dir(filepath.Dir(configPath)))
		if err != nil || record.Protocol != bindRelayProtocol || user != record.Username || strconv.Itoa(record.Port) != portString(proxy["port"]) {
			return nil, errBindRelayNotRunning
		}
		return &record, nil
	}
	return nil, nil
}

// errBindRelayNotRunning: the runtime config dials through a relay that is
// no longer recorded; starting the core again starts a new one.
var errBindRelayNotRunning = &coreError{stage: "readiness.bind-relay", err: errors.New("网卡绑定转发没有在运行")}

// bindRelayUserName: the user names startCoreBindRelay gives a relay.
func bindRelayUserName(user string) bool {
	hexPart, ok := strings.CutPrefix(user, "cage-")
	if !ok || len(hexPart) != 12 {
		return false
	}
	for _, c := range hexPart {
		if !strings.ContainsRune("0123456789abcdef", c) {
			return false
		}
	}
	return true
}

// BindRelayInUse: the runtime config at configPath dials through its
// recorded relay.
func BindRelayInUse(configPath string) bool {
	record, err := configBindRelay(configPath)
	return err == nil && record != nil
}

// configBindRelay is the relay the runtime config at configPath dials
// through, or nil in the default mode.
func configBindRelay(configPath string) (*bindRelayRecord, error) {
	data, err := os.ReadFile(configPath)
	if err != nil {
		return nil, err
	}
	var config struct {
		Proxies []map[string]any `yaml:"proxies"`
	}
	if err := yaml.Unmarshal(data, &config); err != nil {
		return nil, err
	}
	return runtimeBindRelay(configPath, config.Proxies)
}

func portString(v any) string {
	switch p := v.(type) {
	case int:
		return strconv.Itoa(p)
	case int64:
		return strconv.FormatInt(p, 10)
	case uint64:
		return strconv.FormatUint(p, 10)
	case float64:
		return strconv.Itoa(int(p))
	case string:
		return p
	}
	return ""
}

// BindRelayPort is the loopback port of the running bind relay, for the
// boundary check that the environment cannot reach it (design D1).
func BindRelayPort(profile string) (int, bool) {
	record, err := readBindRelayRecord(profile)
	if err != nil || record.Port <= 0 || !bindRelayProcessRunning(record.Process) {
		return 0, false
	}
	return record.Port, true
}
