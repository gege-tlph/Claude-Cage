package cage

import (
	"context"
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
	"os"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Lee-xeo/Claude-Cage/internal/managedproxy"
	"github.com/Lee-xeo/Claude-Cage/internal/shadowudp"
	"github.com/containers/gvisor-tap-vsock/pkg/types"
)

// udpRelay sends guest datagrams to the core's UDP entry
// (managedproxy.UDPEntry), and nowhere else: a core that does not answer
// loses them. Shadowsocks UDP has no session, so a flow costs no handshake
// and survives a restart of the core.
//
// shared sends every destination of one guest socket out of one host socket,
// so peers see one mapped port. Some routes deliver all datagrams of one
// socket to its first destination; with shared off, each destination gets a
// socket of its own, which every route handles.
type udpRelay struct {
	entry netip.AddrPort
	key   []byte
	// account is set instead of key for the entry of an account's route. It
	// keeps sessions: one for each host socket.
	account *managedproxy.AccountUDPEntry
	shared  bool
	watch   *udpWatch // nil: nobody watches (a probe's own relay)
	mu      sync.Mutex
	assocs  map[udpAssocKey]*udpAssoc
}

type udpAssocKey struct {
	source      netip.AddrPort
	destination netip.AddrPort // zero when shared
}

// udpAssoc is one host socket to the entry.
type udpAssoc struct {
	relay *udpRelay
	key   udpAssocKey
	conn  *net.UDPConn
	// session is nil for the environment's entry, which has none.
	session *shadowudp.Session
	flows   map[netip.AddrPort]*udpFlow // relay.mu
}

// udpFlow is one guest socket's exchange with one destination.
type udpFlow struct {
	assoc       *udpAssoc
	destination netip.AddrPort
	in          chan []byte
	closed      chan struct{}
	once        sync.Once
	deadline    atomic.Int64 // Unix nanoseconds, 0 for none
}

const (
	udpSaltSize = 16
	udpTagSize  = 16
	// udpAddressSize is the Shadowsocks address of an IPv4 destination.
	udpAddressSize = 1 + 4 + 2
	udpMaxPayload  = 65507 - shadowudp.Overhead // the larger of the two entries'
	// udpFlowQueue holds received datagrams the guest has not taken yet;
	// further ones are dropped, as a full socket buffer would.
	udpFlowQueue = 256
	// udpSocketBuffer is asked for on the sockets to the entry: the system's
	// own (64 KiB on Windows) loses part of the bursts a QUIC server sends.
	udpSocketBuffer = 4 << 20
)

func newUDPRelay(entry managedproxy.UDPEntry, shared bool) *udpRelay {
	return &udpRelay{entry: entry.Address(), key: shadowsocksKey(entry.Password), shared: shared, assocs: map[udpAssocKey]*udpAssoc{}}
}

// newAccountUDPRelay sends to the core's entry for one account route.
func newAccountUDPRelay(entry managedproxy.AccountUDPEntry, shared bool) *udpRelay {
	return &udpRelay{entry: entry.Address(), account: &entry, shared: shared, assocs: map[udpAssocKey]*udpAssoc{}}
}

// shadowsocksKey is the key of a password (EVP_BytesToKey with MD5, as the
// protocol defines it).
func shadowsocksKey(password string) []byte {
	sum := md5.Sum([]byte(password))
	return sum[:]
}

// datagramCipher is the one-datagram cipher of salt (AES-128-GCM).
func (r *udpRelay) datagramCipher(salt []byte) (cipher.AEAD, error) {
	sub, err := hkdf.Key(sha1.New, r.key, salt, "ss-subkey", 16)
	if err != nil {
		return nil, err
	}
	block, err := aes.NewCipher(sub)
	if err != nil {
		return nil, err
	}
	return cipher.NewGCM(block)
}

// zeroNonce: every datagram has its own salt, so its own key.
var zeroNonce [12]byte

func (a *udpAssoc) seal(destination netip.AddrPort, payload []byte) ([]byte, error) {
	if a.session != nil {
		return a.session.Seal(destination, payload), nil
	}
	r := a.relay
	packet := make([]byte, udpSaltSize, udpSaltSize+udpAddressSize+len(payload)+udpTagSize)
	if _, err := rand.Read(packet); err != nil {
		return nil, err
	}
	aead, err := r.datagramCipher(packet)
	if err != nil {
		return nil, err
	}
	ip := destination.Addr().Unmap().As4()
	plain := make([]byte, 0, udpAddressSize+len(payload))
	plain = append(append(plain, 1), ip[:]...)
	plain = append(binary.BigEndian.AppendUint16(plain, destination.Port()), payload...)
	return aead.Seal(packet, zeroNonce[:], plain, nil), nil
}

// open returns a received datagram and the address it came from.
func (a *udpAssoc) open(packet []byte) (from netip.AddrPort, payload []byte, ok bool) {
	if a.session != nil {
		return a.session.Open(packet)
	}
	r := a.relay
	if len(packet) < udpSaltSize+udpAddressSize+udpTagSize {
		return from, nil, false
	}
	aead, err := r.datagramCipher(packet[:udpSaltSize])
	if err != nil {
		return from, nil, false
	}
	plain, err := aead.Open(nil, zeroNonce[:], packet[udpSaltSize:], nil)
	if err != nil || plain[0] != 1 {
		return from, nil, false
	}
	from = netip.AddrPortFrom(netip.AddrFrom4([4]byte(plain[1:5])), binary.BigEndian.Uint16(plain[5:7]))
	return from, plain[udpAddressSize:], true
}

// dial opens a flow to destination for the guest socket ctx names.
func (r *udpRelay) dial(ctx context.Context, destination netip.AddrPort) (*udpFlow, error) {
	destination = netip.AddrPortFrom(destination.Addr().Unmap(), destination.Port())
	if !destination.Addr().Is4() {
		return nil, errors.New("guest UDP is IPv4 only")
	}
	key := udpAssocKey{source: types.GuestSource(ctx)}
	if !r.shared || !key.source.IsValid() {
		key.destination = destination
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	a := r.assocs[key]
	if a == nil {
		conn, err := net.DialUDP("udp4", nil, net.UDPAddrFromAddrPort(r.entry))
		if err != nil {
			return nil, err
		}
		_ = conn.SetReadBuffer(udpSocketBuffer)
		_ = conn.SetWriteBuffer(udpSocketBuffer)
		a = &udpAssoc{relay: r, key: key, conn: conn, flows: map[netip.AddrPort]*udpFlow{}}
		if r.account != nil {
			a.session = shadowudp.NewSession(r.account.Server, r.account.Key)
		}
		r.assocs[key] = a
		go a.read()
	}
	if old := a.flows[destination]; old != nil {
		old.end()
	}
	f := &udpFlow{assoc: a, destination: destination, in: make(chan []byte, udpFlowQueue), closed: make(chan struct{})}
	a.flows[destination] = f
	return f, nil
}

func (a *udpAssoc) read() {
	buf := make([]byte, 65535)
	for {
		n, err := a.conn.Read(buf)
		if errors.Is(err, net.ErrClosed) {
			return
		}
		if err != nil {
			// The entry's port refused a datagram while the core restarts.
			time.Sleep(10 * time.Millisecond)
			continue
		}
		from, payload, ok := a.open(buf[:n])
		if !ok || len(payload) == 0 {
			continue
		}
		a.relay.mu.Lock()
		f := a.flows[from]
		a.relay.mu.Unlock()
		if f == nil {
			continue // an address this guest socket has not written to
		}
		a.relay.watch.answered()
		select {
		case f.in <- payload:
		default:
		}
	}
}

func (f *udpFlow) Read(b []byte) (int, error) {
	for {
		// The forwarder moves the deadline from another goroutine on every
		// datagram the guest sends, so it is read again when it passes.
		var wait <-chan time.Time
		var timer *time.Timer
		if at := f.deadline.Load(); at != 0 {
			remaining := time.Until(time.Unix(0, at))
			if remaining <= 0 {
				return 0, os.ErrDeadlineExceeded
			}
			timer = time.NewTimer(remaining)
			wait = timer.C
		}
		select {
		case payload := <-f.in:
			if timer != nil {
				timer.Stop()
			}
			return copy(b, payload), nil
		case <-f.closed:
			if timer != nil {
				timer.Stop()
			}
			return 0, net.ErrClosed
		case <-wait:
		}
	}
}

func (f *udpFlow) Write(b []byte) (int, error) {
	select {
	case <-f.closed:
		return 0, net.ErrClosed
	default:
	}
	if len(b) > udpMaxPayload {
		return len(b), nil // too long for one datagram to the entry: lost
	}
	packet, err := f.assoc.seal(f.destination, b)
	if err != nil {
		return 0, err
	}
	f.assoc.relay.watch.sent()
	// A core that is restarting refuses the datagram; it is lost, as any
	// datagram may be, and the flow goes on.
	if _, err := f.assoc.conn.Write(packet); errors.Is(err, net.ErrClosed) {
		return 0, err
	}
	return len(b), nil
}

func (f *udpFlow) end() { f.once.Do(func() { close(f.closed) }) }

func (f *udpFlow) Close() error {
	f.end()
	a := f.assoc
	a.relay.mu.Lock()
	defer a.relay.mu.Unlock()
	if a.flows[f.destination] == f {
		delete(a.flows, f.destination)
	}
	if len(a.flows) == 0 && a.relay.assocs[a.key] == a {
		delete(a.relay.assocs, a.key)
		return a.conn.Close()
	}
	return nil
}

func (f *udpFlow) LocalAddr() net.Addr              { return f.assoc.conn.LocalAddr() }
func (f *udpFlow) RemoteAddr() net.Addr             { return net.UDPAddrFromAddrPort(f.destination) }
func (f *udpFlow) SetDeadline(t time.Time) error    { return f.SetReadDeadline(t) }
func (f *udpFlow) SetWriteDeadline(time.Time) error { return nil }
func (f *udpFlow) SetReadDeadline(t time.Time) error {
	if t.IsZero() {
		f.deadline.Store(0)
	} else {
		f.deadline.Store(t.UnixNano())
	}
	return nil
}
