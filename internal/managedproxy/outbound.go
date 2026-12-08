package managedproxy

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"

	"github.com/Lee-xeo/Claude-Cage/internal/usererror"
)

// PhysicalNIC is one network card the core may be bound to, as the
// interface list in the network settings shows it (D31).
type PhysicalNIC struct {
	Name string `json:"name"`
	// IPv4 is the card's first usable IPv4 address, empty without one.
	IPv4 string `json:"ipv4"`
	// DefaultRoute: the card carries an IPv4 default route.
	DefaultRoute bool `json:"default_route"`
	// Up: the card is connected.
	Up bool `json:"up"`
}

var listOutboundCards = ListPhysicalInterfaces

var outbound struct {
	sync.Mutex
	name string
}

// SetOutboundInterface chooses the card the core binds to: empty is the
// automatic choice (PhysicalInterface as before), a name binds to that card
// only. The workbench sets it from its preferences.
func SetOutboundInterface(name string) {
	outbound.Lock()
	outbound.name = strings.TrimSpace(name)
	outbound.Unlock()
}

// LoadOutboundInterface sets the card from the workbench's saved
// preferences in profile, for a process that does not run the workbench
// (the cage command). An unreadable file means automatic.
func LoadOutboundInterface(profile string) {
	var prefs struct {
		OutboundInterface string `json:"outbound_interface"`
	}
	data, err := os.ReadFile(filepath.Join(profile, "workbench.json"))
	if err != nil || len(data) > 1<<20 || json.Unmarshal(data, &prefs) != nil {
		prefs.OutboundInterface = ""
	}
	SetOutboundInterface(prefs.OutboundInterface)
}

// OutboundInterface is the card chosen by hand, or empty for automatic.
func OutboundInterface() string {
	outbound.Lock()
	defer outbound.Unlock()
	return outbound.name
}

// The causes of a card chosen by hand that cannot be used. A new value each
// time: the workbench completes a failure for the job it ends.
func errOutboundMissing(name string) error {
	return outboundFailure("原因是找不到出口网卡「" + name + "」")
}

func errOutboundDown(name string) error {
	return outboundFailure("原因是出口网卡「" + name + "」未连接")
}

func errOutboundNoIPv4(name string) error {
	return outboundFailure("原因是出口网卡「" + name + "」没有 IPv4 地址")
}

// outboundFailure is not a route failure (no Route): the node and the
// Ferry chain are fine, only the card is not there. It never falls back to
// another card.
func outboundFailure(reason string) error {
	return usererror.Because(reason, "把出口网卡改回自动，或换一张网卡", nil, usererror.ToolInterfaceAuto, usererror.ToolSettingsNetwork)
}

// ErrOutboundInterface reports whether err is a card chosen by hand that is
// not usable now.
func ErrOutboundInterface(err error) bool {
	f, ok := usererror.AsFailure(err)
	return ok && len(f.Tools) > 0 && f.Tools[0] == usererror.ToolInterfaceAuto
}

// manualInterface is name when that card can carry the core's traffic now.
func manualInterface(ctx context.Context, name string) (string, error) {
	cards, err := listOutboundCards(ctx)
	if err != nil {
		return "", err
	}
	return pickManualInterface(cards, name)
}

func pickManualInterface(cards []PhysicalNIC, name string) (string, error) {
	for _, card := range cards {
		if card.Name != name {
			continue
		}
		switch {
		case !card.Up:
			return "", errOutboundDown(name)
		case card.IPv4 == "":
			return "", errOutboundNoIPv4(name)
		}
		return name, nil
	}
	return "", errOutboundMissing(name)
}

// ListPhysicalInterfaces lists the cards the automatic choice considers
// physical, connected or not, by name. It only reads the system's state.
func ListPhysicalInterfaces(ctx context.Context) ([]PhysicalNIC, error) {
	var cards []PhysicalNIC
	var err error
	switch runtime.GOOS {
	case "windows":
		cards, err = listWindowsInterfaces(ctx)
	case "linux":
		cards, err = listLinuxInterfaces(ctx)
	case "darwin":
		cards, err = listDarwinInterfaces(ctx)
	default:
		return nil, errors.New("物理网卡识别当前支持 macOS")
	}
	if err != nil {
		return nil, err
	}
	sort.SliceStable(cards, func(i, j int) bool { return cards[i].Name < cards[j].Name })
	return cards, nil
}

// firstIPv4 is the first address in addresses traffic can leave from.
func firstIPv4(addresses []net.Addr) string {
	for _, address := range addresses {
		ip, _, err := net.ParseCIDR(address.String())
		if err == nil && ip.To4() != nil && !ip.IsLinkLocalUnicast() && !ip.IsUnspecified() && !ip.IsLoopback() {
			return ip.To4().String()
		}
	}
	return ""
}
