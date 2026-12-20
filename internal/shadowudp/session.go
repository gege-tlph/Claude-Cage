// Package shadowudp speaks the UDP part of Shadowsocks 2022
// (2022-blake3-aes-128-gcm, SIP022) with a server of several users (SIP023):
// every datagram carries the identity of its user.
package shadowudp

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/subtle"
	"encoding/binary"
	"net/netip"
	"sync/atomic"
	"time"
)

const (
	addressSize = 1 + 4 + 2 // an IPv4 address
	// Overhead is what Seal adds to a payload.
	Overhead = 16 + 16 + 1 + 8 + 2 + addressSize + 16

	fromClient = 0
	fromServer = 1
)

// Session is one client session, which the server keeps apart from others as
// it would a socket. Seal may run beside Open and itself, Open not beside
// itself.
type Session struct {
	id       [8]byte
	packet   atomic.Uint64
	server   cipher.Block // the entry's key
	user     cipher.Block
	identity [16]byte
	key      [16]byte
	send     cipher.AEAD
	peer     [8]byte // the server's session, and its cipher
	receive  cipher.AEAD
}

// NewSession starts a session of the user whose key it is.
func NewSession(server, user [16]byte) *Session {
	s := &Session{server: block(server[:]), user: block(user[:]), identity: Identity(user), key: user}
	_, _ = rand.Read(s.id[:]) // never fails
	s.send = SessionCipher(user, s.id)
	return s
}

func block(key []byte) cipher.Block {
	b, err := aes.NewCipher(key)
	if err != nil {
		panic(err) // the key is 16 bytes
	}
	return b
}

// Identity names the user with key in a datagram.
func Identity(key [16]byte) [16]byte {
	sum := blake3Sum(key[:])
	return [16]byte(sum[:16])
}

// SessionCipher is the cipher of the datagrams of one side's session.
func SessionCipher(key [16]byte, session [8]byte) cipher.AEAD {
	sub := blake3DeriveKey("shadowsocks 2022 session subkey", append(key[:], session[:]...))
	aead, err := cipher.NewGCM(block(sub[:16]))
	if err != nil {
		panic(err)
	}
	return aead
}

// Seal is the datagram that has the server send payload to destination, an
// IPv4 address.
func (s *Session) Seal(destination netip.AddrPort, payload []byte) []byte {
	packet := make([]byte, 32, Overhead+len(payload))
	header := packet[:16]
	copy(header, s.id[:])
	binary.BigEndian.PutUint64(header[8:], s.packet.Add(1)-1)
	subtle.XORBytes(packet[16:32], s.identity[:], header)
	s.server.Encrypt(packet[16:32], packet[16:32])
	body := make([]byte, 0, Overhead-48+len(payload))
	body = append(body, fromClient)
	body = binary.BigEndian.AppendUint64(body, uint64(time.Now().Unix()))
	body = append(body, 0, 0) // no padding
	body = AppendAddress(body, destination)
	packet = s.send.Seal(packet, header[4:16], append(body, payload...), nil)
	s.server.Encrypt(header, header)
	return packet
}

// Open returns a received datagram and the address it came from. It
// overwrites packet.
func (s *Session) Open(packet []byte) (from netip.AddrPort, payload []byte, ok bool) {
	if len(packet) < 16+1+8+8+2+addressSize+16 {
		return from, nil, false
	}
	header := packet[:16]
	s.user.Decrypt(header, header)
	peer := [8]byte(header[:8])
	aead := s.receive
	if aead == nil || peer != s.peer {
		aead = SessionCipher(s.key, peer)
	}
	plain, err := aead.Open(nil, header[4:16], packet[16:], nil)
	if err != nil {
		return from, nil, false
	}
	s.peer, s.receive = peer, aead // a core that started again has another
	if plain[0] != fromServer || [8]byte(plain[9:17]) != s.id {
		return from, nil, false
	}
	padding := int(binary.BigEndian.Uint16(plain[17:19]))
	if len(plain) < 19+padding {
		return from, nil, false
	}
	return CutAddress(plain[19+padding:])
}

// AppendAddress appends an IPv4 destination as the protocol writes it.
func AppendAddress(b []byte, to netip.AddrPort) []byte {
	ip := to.Addr().Unmap().As4()
	return binary.BigEndian.AppendUint16(append(append(b, 1), ip[:]...), to.Port())
}

// CutAddress splits an IPv4 address off b.
func CutAddress(b []byte) (address netip.AddrPort, rest []byte, ok bool) {
	if len(b) < addressSize || b[0] != 1 {
		return address, nil, false
	}
	return netip.AddrPortFrom(netip.AddrFrom4([4]byte(b[1:5])), binary.BigEndian.Uint16(b[5:7])), b[addressSize:], true
}
