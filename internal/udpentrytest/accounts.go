package udpentrytest

import (
	"crypto/aes"
	"crypto/rand"
	"crypto/subtle"
	"encoding/binary"
	"errors"
	"net"
	"net/netip"
	"sync"
	"testing"
	"time"

	"github.com/Lee-xeo/Claude-Cage/internal/shadowudp"
)

// Accounts stands in for the proxy core's UDP entry for account routes
// (Shadowsocks 2022 with users).
type Accounts struct {
	Port   int
	Server [16]byte
	mu     sync.Mutex
	seen   []Datagram
	mute   bool
}

// StartAccounts serves users (name by key) and answers each datagram with
// answer's replies.
func StartAccounts(t testing.TB, users map[[16]byte]string, answer func(user string, d Datagram) []Reply) *Accounts {
	t.Helper()
	conn, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	e := &Accounts{Port: conn.LocalAddr().(*net.UDPAddr).Port, Server: [16]byte{1, 2, 3}}
	server, _ := aes.NewCipher(e.Server[:])
	done := make(chan struct{})
	go func() {
		defer close(done)
		buf := make([]byte, 65535)
		var own [8]byte
		_, _ = rand.Read(own[:])
		var number uint64
		for {
			n, client, err := conn.ReadFromUDPAddrPort(buf)
			if err != nil {
				if errors.Is(err, net.ErrClosed) {
					return
				}
				continue
			}
			if n < shadowudp.Overhead {
				continue
			}
			header, identity := buf[:16], buf[16:32]
			server.Decrypt(header, header)
			server.Decrypt(identity, identity)
			subtle.XORBytes(identity, identity, header)
			for key, user := range users {
				if shadowudp.Identity(key) != [16]byte(identity) {
					continue
				}
				plain, err := shadowudp.SessionCipher(key, [8]byte(header[:8])).Open(nil, header[4:16], buf[32:n], nil)
				if err != nil || plain[0] != 0 {
					break
				}
				to, payload, ok := shadowudp.CutAddress(plain[11+int(binary.BigEndian.Uint16(plain[9:11])):])
				if !ok {
					break
				}
				d := Datagram{Client: client, To: to, Payload: payload}
				e.mu.Lock()
				e.seen = append(e.seen, d)
				mute := e.mute
				e.mu.Unlock()
				if mute || answer == nil {
					break
				}
				for _, r := range answer(user, d) {
					reply := append([]byte(nil), own[:]...)
					reply = binary.BigEndian.AppendUint64(reply, number)
					number++
					body := binary.BigEndian.AppendUint64([]byte{1}, uint64(time.Now().Unix()))
					body = append(append(body, header[:8]...), 0, 0)
					body = append(shadowudp.AppendAddress(body, r.From), r.Payload...)
					reply = shadowudp.SessionCipher(key, own).Seal(reply, append([]byte(nil), reply[4:16]...), body, nil)
					userBlock, _ := aes.NewCipher(key[:])
					userBlock.Encrypt(reply[:16], reply[:16])
					_, _ = conn.WriteToUDPAddrPort(reply, client)
				}
				break
			}
		}
	}()
	t.Cleanup(func() { _ = conn.Close(); <-done })
	return e
}

// Mute has the entry take datagrams and answer none, as a dead route.
func (e *Accounts) Mute(on bool) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.mute = on
}

// Take returns the datagrams received since the last Take.
func (e *Accounts) Take() []Datagram {
	e.mu.Lock()
	defer e.mu.Unlock()
	seen := e.seen
	e.seen = nil
	return seen
}

// Sockets counts the sockets seen came from.
func Sockets(seen []Datagram) int {
	clients := map[netip.AddrPort]bool{}
	for _, d := range seen {
		clients[d.Client] = true
	}
	return len(clients)
}
