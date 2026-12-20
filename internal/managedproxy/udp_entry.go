package managedproxy

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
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
	// Accounts is the port of the entry for account routes (AccountUDPEntry),
	// 0 when the core has none.
	Accounts int `json:"accounts,omitempty"`
}

// AccountUDPCipher is the Shadowsocks method of the account entry. Its
// datagrams name their user, so one port serves every route.
const AccountUDPCipher = "2022-blake3-aes-128-gcm"

// AccountUDPEntry is the core's entry for the datagrams of one account route.
// The core matches them to the route by the user the key belongs to, with the
// rule TCP has (NodeEndpoint): they leave from that route's exit or, when it
// carries no UDP, are refused. No other route is ever tried.
type AccountUDPEntry struct {
	Port        int
	Server, Key [16]byte
}

func (e AccountUDPEntry) Address() netip.AddrPort {
	return netip.AddrPortFrom(netip.MustParseAddr("127.0.0.1"), uint16(e.Port))
}

// AccountUDPEntry returns the entry of route id (AccountRouteID) in the core's
// last start.
func (s Store) AccountUDPEntry(profile, id string) (AccountUDPEntry, error) {
	if _, err := s.NodeEndpoint(id); err != nil {
		return AccountUDPEntry{}, err
	}
	entry, err := LoadUDPEntry(profile)
	if err != nil {
		return AccountUDPEntry{}, err
	}
	if entry.Accounts < 1024 || entry.Accounts > 65535 {
		return AccountUDPEntry{}, ErrNoUDPEntry
	}
	return AccountUDPEntry{Port: entry.Accounts, Server: s.accountUDPKey(""), Key: s.accountUDPKey(nodeUser(id))}, nil
}

// accountUDPKey is the key of user, or the entry's own for "".
func (s Store) accountUDPKey(user string) (key [16]byte) {
	mac := hmac.New(sha256.New, []byte(s.Auth))
	mac.Write([]byte("udp-accounts\x00" + user))
	copy(key[:], mac.Sum(nil))
	return key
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

// addUDPEntry appends the UDP entries to the config a start of the core is
// about to write, and records them. The ports of the last start are kept while
// they are free, so flows survive a restart of the core. Without a free port
// the core starts without the entry.
func (s Store) addUDPEntry(profile string, config []byte) []byte {
	path := filepath.Join(Dir(profile), UDPEntryFile)
	last, _ := LoadUDPEntry(profile)
	users := accountUsers(config)
	entry := UDPEntry{Port: s.entryPort(last.Port, 0), Password: s.udpEntryPassword()}
	if len(users) > 0 && entry.Port != 0 {
		entry.Accounts = s.entryPort(last.Accounts, entry.Port)
	}
	b, err := json.Marshal(entry)
	if err == nil && entry.Port == 0 {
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
	return s.appendUDPEntry(config, entry, users)
}

// entryPort is last while it can be bound, else a free port; 0 for none.
// taken is the port of the other entry.
func (s Store) entryPort(last, taken int) int {
	if last != 0 && last != s.Port && last != taken && loopbackPortFree(last) {
		return last
	}
	for range 3 {
		port, release, err := reserveMixedPort()
		if err != nil {
			return 0
		}
		release()
		if port != taken {
			return port
		}
	}
	return 0
}

// accountUsers are the users of the account routes a rendered config has
// rules for.
func accountUsers(config []byte) (users []string) {
	for line := range bytes.Lines(config) {
		rule, ok := bytes.CutPrefix(bytes.TrimSpace(line), []byte("- IN-USER,node-"))
		if !ok {
			continue
		}
		id, _, _ := bytes.Cut(rule, []byte(","))
		if _, err := hex.DecodeString(string(id)); err == nil && len(id) == 24 {
			users = append(users, nodeUser(string(id)))
		}
	}
	return users
}

// appendUDPEntry adds the listeners as a last top-level key: the rendered
// config has none, and large subscriptions make a re-parse slow.
func (s Store) appendUDPEntry(config []byte, e UDPEntry, users []string) []byte {
	if e.Accounts != 0 {
		// A rule passes over a node marked without UDP, and the importer marks
		// every node so. The mixed port gains nothing by it: its datagrams
		// name no user, so no rule but the last (REJECT) takes them.
		config = bytes.ReplaceAll(config, []byte("\n      udp: false\n"), []byte("\n      udp: true\n"))
	}
	out := bytes.NewBuffer(make([]byte, 0, len(config)+512+96*len(users)))
	out.Write(config)
	if len(config) > 0 && config[len(config)-1] != '\n' {
		out.WriteByte('\n')
	}
	fmt.Fprintf(out, "listeners:\n    - name: cage-udp\n      type: shadowsocks\n      listen: 127.0.0.1\n      port: %d\n      cipher: %s\n      password: %q\n      udp: true\n      proxy: %s\n",
		e.Port, UDPEntryCipher, e.Password, Group)
	if e.Accounts != 0 {
		// No proxy here: the rules send each user to its own route.
		key := func(user string) string {
			k := s.accountUDPKey(user)
			return base64.StdEncoding.EncodeToString(k[:])
		}
		fmt.Fprintf(out, "    - name: cage-udp-accounts\n      type: shadowsocks\n      listen: 127.0.0.1\n      port: %d\n      cipher: %s\n      password: %q\n      udp: true\n      users:\n",
			e.Accounts, AccountUDPCipher, key(""))
		for _, user := range users {
			fmt.Fprintf(out, "        %s: %q\n", user, key(user))
		}
	}
	return out.Bytes()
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
