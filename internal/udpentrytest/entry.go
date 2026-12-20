// Package udpentrytest stands in for the proxy core's UDP entry, and for a
// Shadowsocks server behind it, in tests.
package udpentrytest

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/hkdf"
	"crypto/md5"
	"crypto/rand"
	"crypto/sha1"
	"encoding/binary"
	"errors"
	"net"
	"net/netip"
	"sync"
	"testing"
	"time"
)

// Datagram is one datagram an entry received.
type Datagram struct {
	Client  netip.AddrPort // the socket it came from
	To      netip.AddrPort
	Payload []byte
}

// Reply is what the entry sends back to Client, as from From.
type Reply struct {
	From    netip.AddrPort
	Payload []byte
}

// Entry is a Shadowsocks (aes-128-gcm) UDP server on this machine's loopback.
type Entry struct {
	Port     int
	Password string
	conn     *net.UDPConn
	mu       sync.Mutex
	seen     []Datagram
}

// Start listens on port (0: any) and answers each datagram with answer's
// replies. It runs until the test ends or Close.
func Start(t testing.TB, port int, password string, answer func(Datagram) []Reply) *Entry {
	t.Helper()
	conn, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: port})
	if err != nil {
		t.Fatal(err)
	}
	e := &Entry{Port: conn.LocalAddr().(*net.UDPAddr).Port, Password: password, conn: conn}
	done := make(chan struct{})
	go func() {
		defer close(done)
		buf := make([]byte, 65535)
		for {
			n, client, err := conn.ReadFromUDPAddrPort(buf)
			if err != nil {
				if errors.Is(err, net.ErrClosed) {
					return
				}
				continue // an ICMP error of a socket that went away
			}
			if n < 16+7+16 {
				continue
			}
			plain, err := e.cipher(buf[:16]).Open(nil, make([]byte, 12), buf[16:n], nil)
			if err != nil || plain[0] != 1 {
				continue
			}
			d := Datagram{Client: client, To: netip.AddrPortFrom(netip.AddrFrom4([4]byte(plain[1:5])), binary.BigEndian.Uint16(plain[5:7])), Payload: plain[7:]}
			e.mu.Lock()
			e.seen = append(e.seen, d)
			e.mu.Unlock()
			if answer == nil {
				continue
			}
			for _, r := range answer(d) {
				_, _ = conn.WriteToUDPAddrPort(e.seal(r), client)
			}
		}
	}()
	t.Cleanup(func() { e.Close(); <-done })
	return e
}

func (e *Entry) cipher(salt []byte) cipher.AEAD {
	key := md5.Sum([]byte(e.Password))
	sub, err := hkdf.Key(sha1.New, key[:], salt, "ss-subkey", 16)
	if err != nil {
		panic(err)
	}
	block, err := aes.NewCipher(sub)
	if err != nil {
		panic(err)
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		panic(err)
	}
	return aead
}

func (e *Entry) seal(r Reply) []byte {
	salt := make([]byte, 16)
	_, _ = rand.Read(salt)
	ip := r.From.Addr().As4()
	plain := append([]byte{1}, ip[:]...)
	plain = append(binary.BigEndian.AppendUint16(plain, r.From.Port()), r.Payload...)
	return e.cipher(salt).Seal(salt, make([]byte, 12), plain, nil)
}

// Take returns the datagrams received since the last Take.
func (e *Entry) Take() []Datagram {
	e.mu.Lock()
	defer e.mu.Unlock()
	seen := e.seen
	e.seen = nil
	return seen
}

func (e *Entry) Close() { _ = e.conn.Close() }

// Echo answers every datagram with itself, from the address it was sent to.
func Echo(d Datagram) []Reply { return []Reply{{From: d.To, Payload: d.Payload}} }

// STUN is the answer of a STUN server that sees the datagram come from ip;
// nil when d is no binding request.
func STUN(d Datagram, ip netip.Addr) []Reply {
	if len(d.Payload) < 20 || binary.BigEndian.Uint16(d.Payload) != 1 {
		return nil
	}
	cookie := d.Payload[4:8]
	address := ip.As4()
	for i := range address {
		address[i] ^= cookie[i]
	}
	packet := []byte{0x01, 0x01, 0, 12}
	packet = append(packet, d.Payload[4:20]...)
	packet = append(packet, 0, 0x20, 0, 8, 0, 1, 0x30, 0x39)
	return []Reply{{From: d.To, Payload: append(packet, address[:]...)}}
}

// Client sends datagrams to an entry, as one socket.
type Client struct {
	entry *Entry
	conn  *net.UDPConn
}

func Dial(t testing.TB, port int, password string) *Client {
	t.Helper()
	conn, err := net.DialUDP("udp4", nil, &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: port})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	return &Client{entry: &Entry{Password: password}, conn: conn}
}

// Send writes payload to the address to, through the entry.
func (c *Client) Send(to netip.AddrPort, payload []byte) {
	_, _ = c.conn.Write(c.entry.seal(Reply{From: to, Payload: payload}))
}

// Receive returns the next reply that arrives within wait.
func (c *Client) Receive(wait time.Duration) (r Reply, ok bool) {
	deadline := time.Now().Add(wait)
	buf := make([]byte, 65535)
	for time.Now().Before(deadline) {
		_ = c.conn.SetReadDeadline(deadline)
		n, err := c.conn.Read(buf)
		if err != nil {
			time.Sleep(5 * time.Millisecond)
			continue
		}
		if n < 16+7+16 {
			continue
		}
		plain, err := c.entry.cipher(buf[:16]).Open(nil, make([]byte, 12), buf[16:n], nil)
		if err != nil || plain[0] != 1 {
			continue
		}
		return Reply{From: netip.AddrPortFrom(netip.AddrFrom4([4]byte(plain[1:5])), binary.BigEndian.Uint16(plain[5:7])), Payload: plain[7:]}, true
	}
	return r, false
}
