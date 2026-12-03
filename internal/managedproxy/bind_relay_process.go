package managedproxy

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"github.com/Lee-xeo/Claude-Cage/internal/diagnostics"
	"io"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Lee-xeo/Claude-Cage/internal/host"
)

// The relay runs as its own process, `cage proxy bind-relay`, started and
// stopped with the core (review of design item 3): the core outlives the
// workbench, and so must its first hop.

func bindRelayConfigPath(profile string) string {
	return filepath.Join(Dir(profile), "bind-relay.conf")
}
func bindRelayRecordPath(profile string) string {
	return filepath.Join(Dir(profile), "bind-relay.json")
}
func bindRelayPortPath(profile string) string { return filepath.Join(Dir(profile), "bind-relay.port") }

// bindRelayRecord names a running relay. Process is the platform's process
// record, checked as strictly as the core's before the relay is stopped.
type bindRelayRecord struct {
	Protocol  int             `json:"protocol"`
	Port      int             `json:"port"`
	Username  string          `json:"username"`
	Interface string          `json:"interface"`
	Process   json.RawMessage `json:"process"`
}

func randomRelaySecret() string {
	b := make([]byte, 18)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return hex.EncodeToString(b)
}

// RunBindRelay is the relay process's body: it reads its config once (review
// C1), listens on a free loopback port, tells the starter that port, and
// serves until ctx ends.
func RunBindRelay(ctx context.Context, profile string) error {
	path := bindRelayConfigPath(profile)
	if err := host.CheckPrivateFile(path); err != nil {
		return err
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	var cfg BindRelayConfig
	if len(data) > 1<<20 || json.Unmarshal(data, &cfg) != nil {
		return errors.New("bind relay: config invalid")
	}
	relay, err := newBindRelay(cfg)
	if err != nil {
		return err
	}
	// The relay's failed dials go where the core's do, classified and
	// redacted the same way (M777-1b, D2).
	log := CoreLogStream(diagnostics.New(profile), profile, "warn")
	defer log.Close()
	var logMu sync.Mutex
	relay.failure = func(line string) {
		logMu.Lock()
		defer logMu.Unlock()
		_, _ = log.Write([]byte(line + "\n"))
	}
	l, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		return err
	}
	port := l.Addr().(*net.TCPAddr).Port
	if err := Write(bindRelayPortPath(profile), []byte(strconv.Itoa(port))); err != nil {
		_ = l.Close()
		return err
	}
	return relay.Serve(ctx, l)
}

func readBindRelayRecord(profile string) (bindRelayRecord, error) {
	var record bindRelayRecord
	path := bindRelayRecordPath(profile)
	if err := host.CheckPrivateFile(path); err != nil {
		return record, err
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return record, err
	}
	if len(data) > 8192 || json.Unmarshal(data, &record) != nil || len(record.Process) == 0 {
		return record, errors.New("网卡绑定转发的进程记录无效")
	}
	return record, nil
}

// stopBindRelay ends the recorded relay, of any protocol version, and
// forgets it. No record is nothing to stop.
func stopBindRelay(profile string) error {
	path := bindRelayRecordPath(profile)
	if _, err := os.Lstat(path); os.IsNotExist(err) {
		return nil
	}
	record, err := readBindRelayRecord(profile)
	if err == nil {
		err = stopBindRelayProcess(record.Process)
	}
	if err != nil && !errors.Is(err, errBindRelayRecordInvalid) {
		return &coreError{stage: "bind-relay.stop", err: err}
	}
	_ = os.Remove(bindRelayPortPath(profile))
	if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
		return &coreError{stage: "bind-relay.record", err: err}
	}
	return nil
}

var errBindRelayRecordInvalid = errors.New("bind relay record invalid")

// startBindRelay writes cfg, starts a relay and waits for its port. Any
// earlier relay is stopped first.
func startBindRelay(ctx context.Context, profile string, cfg BindRelayConfig) (bindRelayRecord, error) {
	if err := stopBindRelay(profile); err != nil {
		return bindRelayRecord{}, err
	}
	cfg.Protocol = bindRelayProtocol
	data, err := json.Marshal(cfg)
	if err != nil {
		return bindRelayRecord{}, err
	}
	if err := Write(bindRelayConfigPath(profile), data); err != nil {
		return bindRelayRecord{}, err
	}
	_ = os.Remove(bindRelayPortPath(profile))
	process, err := spawnBindRelay(profile)
	if err != nil {
		return bindRelayRecord{}, &coreError{stage: "bind-relay.start", err: err}
	}
	record := bindRelayRecord{Protocol: bindRelayProtocol, Username: cfg.Username, Interface: cfg.Interface, Process: process}
	// Recorded before it is ready, so a failure below still stops it.
	if data, err := json.Marshal(record); err == nil {
		err = Write(bindRelayRecordPath(profile), data)
		if err != nil {
			_ = stopBindRelayProcess(process)
			return bindRelayRecord{}, err
		}
	}
	deadline := time.NewTimer(10 * time.Second)
	defer deadline.Stop()
	tick := time.NewTicker(50 * time.Millisecond)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			_ = stopBindRelay(profile)
			return bindRelayRecord{}, ctx.Err()
		case <-deadline.C:
			_ = stopBindRelay(profile)
			return bindRelayRecord{}, &coreError{stage: "bind-relay.ready"}
		case <-tick.C:
			text, err := os.ReadFile(bindRelayPortPath(profile))
			if err != nil {
				continue
			}
			port, err := strconv.Atoi(strings.TrimSpace(string(text)))
			if err != nil || port <= 0 || port > 65535 {
				continue
			}
			record.Port = port
			data, _ := json.Marshal(record)
			if err := Write(bindRelayRecordPath(profile), data); err != nil {
				_ = stopBindRelay(profile)
				return bindRelayRecord{}, err
			}
			if err := bindRelayHandshake(ctx, port, cfg.Username, cfg.Password); err != nil {
				_ = stopBindRelay(profile)
				return bindRelayRecord{}, &coreError{stage: "bind-relay.ready", err: err}
			}
			return record, nil
		}
	}
}

// checkBindRelay: the recorded relay is of this protocol, listens on port,
// and accepts its credentials (review A1).
func checkBindRelay(ctx context.Context, profile string, port int) error {
	record, err := readBindRelayRecord(profile)
	if err != nil {
		return &coreError{stage: "readiness.bind-relay", err: err}
	}
	if record.Protocol != bindRelayProtocol || record.Port != port {
		return &coreError{stage: "readiness.bind-relay"}
	}
	data, err := os.ReadFile(bindRelayConfigPath(profile))
	if err != nil {
		return &coreError{stage: "readiness.bind-relay", err: err}
	}
	var cfg BindRelayConfig
	if json.Unmarshal(data, &cfg) != nil || cfg.Username != record.Username {
		return &coreError{stage: "readiness.bind-relay"}
	}
	if err := bindRelayHandshake(ctx, port, cfg.Username, cfg.Password); err != nil {
		return &coreError{stage: "readiness.bind-relay", err: err}
	}
	return nil
}

// bindRelayHandshake authenticates to the relay and ends there.
func bindRelayHandshake(ctx context.Context, port int, user, pass string) error {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	var d net.Dialer
	c, err := d.DialContext(ctx, "tcp4", "127.0.0.1:"+strconv.Itoa(port))
	if err != nil {
		return err
	}
	defer c.Close()
	deadline, _ := ctx.Deadline()
	_ = c.SetDeadline(deadline)
	if _, err := c.Write([]byte{socksVersion, 1, socksAuthPassword}); err != nil {
		return err
	}
	reply := make([]byte, 2)
	if _, err := io.ReadFull(c, reply); err != nil || reply[1] != socksAuthPassword {
		return errors.New("bind relay: no password method")
	}
	msg := append([]byte{1, byte(len(user))}, user...)
	msg = append(append(msg, byte(len(pass))), pass...)
	if _, err := c.Write(msg); err != nil {
		return err
	}
	if _, err := io.ReadFull(c, reply); err != nil || reply[1] != 0 {
		return errors.New("bind relay: credentials refused")
	}
	return nil
}
