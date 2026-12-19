package managedproxy

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"os"
	"path/filepath"

	"github.com/Lee-xeo/Claude-Cage/internal/diagnostics"
	"github.com/Lee-xeo/Claude-Cage/internal/host"
)

// UDPEntryFile, in Dir, records the UDP entry of the config the core was
// last started with.
const UDPEntryFile = "udp-entry.json"

// UDPEntryCipher is the Shadowsocks method of the UDP entry.
const UDPEntryCipher = "aes-128-gcm"

// UDPEntry is the core's entry for guest datagrams: a Shadowsocks listener on
// this machine's loopback whose traffic goes to the environment's route only.
//
// The mixed port cannot serve them: SOCKS5 authenticates the association, not
// the datagrams, so a rule that let them through would let every program on
// this machine use the route. The entry authenticates each datagram.
//
// It is no part of the store or of its rendered config: a core without it
// (one started by an earlier version, or whose port was taken) runs as
// before, and UDP stays off.
type UDPEntry struct {
	Port     int    `json:"port"`
	Password string `json:"password"`
}

// ErrNoUDPEntry: the core was started without a UDP entry.
var ErrNoUDPEntry = errors.New("代理核心没有 UDP 入口")

func (e UDPEntry) Address() netip.AddrPort {
	return netip.AddrPortFrom(netip.AddrFrom4([4]byte{127, 0, 0, 1}), uint16(e.Port))
}

// LoadUDPEntry reads the entry of the core's last start.
func LoadUDPEntry(profile string) (UDPEntry, error) {
	path := filepath.Join(Dir(profile), UDPEntryFile)
	if err := host.CheckPrivateFile(path); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return UDPEntry{}, ErrNoUDPEntry
		}
		return UDPEntry{}, err
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return UDPEntry{}, err
	}
	var e UDPEntry
	if len(b) > 4096 || json.Unmarshal(b, &e) != nil || e.Port < 1024 || e.Port > 65535 || e.Password == "" {
		return UDPEntry{}, ErrNoUDPEntry
	}
	return e, nil
}

func (s Store) udpEntryPassword() string {
	mac := hmac.New(sha256.New, []byte(s.Auth))
	mac.Write([]byte("udp-entry"))
	return hex.EncodeToString(mac.Sum(nil))
}

// addUDPEntry appends the UDP entry to the config a start of the core is
// about to write, and records it. The port of the last start is kept while it
// is free, so flows survive a restart of the core. Without a free port the
// core starts without the entry.
func (s Store) addUDPEntry(profile string, config []byte) []byte {
	path := filepath.Join(Dir(profile), UDPEntryFile)
	port := 0
	if last, err := LoadUDPEntry(profile); err == nil && last.Port != s.Port && loopbackPortFree(last.Port) {
		port = last.Port
	}
	if port == 0 {
		next, release, err := reserveMixedPort()
		if err == nil {
			release()
			port = next
		}
	}
	entry := UDPEntry{Port: port, Password: s.udpEntryPassword()}
	b, err := json.Marshal(entry)
	if err == nil && port == 0 {
		err = errors.New("本机没有可用端口")
	}
	if err == nil {
		err = Write(path, b)
	}
	if err != nil {
		_ = os.Remove(path)
		diagnostics.Log("warn", "proxy", "代理核心本次启动没有 UDP 入口，环境只使用 TCP："+err.Error())
		return config
	}
	return appendUDPEntry(config, entry)
}

// appendUDPEntry adds the listener as a last top-level key: the rendered
// config has no listeners, and large subscriptions make a re-parse slow.
func appendUDPEntry(config []byte, e UDPEntry) []byte {
	listener := fmt.Sprintf("listeners:\n    - name: cage-udp\n      type: shadowsocks\n      listen: 127.0.0.1\n      port: %d\n      cipher: %s\n      password: %q\n      udp: true\n      proxy: %s\n",
		e.Port, UDPEntryCipher, e.Password, Group)
	out := make([]byte, 0, len(config)+len(listener)+1)
	out = append(out, config...)
	if len(out) > 0 && out[len(out)-1] != '\n' {
		out = append(out, '\n')
	}
	return append(out, listener...)
}

// loopbackPortFree says both the TCP and the UDP side of port can be bound:
// the core's listener binds both.
func loopbackPortFree(port int) bool {
	address := fmt.Sprintf("127.0.0.1:%d", port)
	tcp, err := net.Listen("tcp4", address)
	if err != nil {
		return false
	}
	defer tcp.Close()
	udp, err := net.ListenPacket("udp4", address)
	if err != nil {
		return false
	}
	_ = udp.Close()
	return true
}
