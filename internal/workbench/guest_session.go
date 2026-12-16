package workbench

import (
	"bufio"
	"context"
	_ "embed"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

//go:embed guest-session.py
var guestSessionServer string

const (
	guestSessionReady   = "CAGE-GUEST-SESSION 1"
	guestSessionIdle    = 120 * time.Second
	guestSessionRetry   = 5 * time.Second
	guestSessionStartup = 10 * time.Second
	// guestSessionTimeouts consecutive timed-out requests, with no reply in
	// between, mark the transport as stalled: the connection is closed and
	// callers use connections of their own until guestSessionRetry passes.
	guestSessionTimeouts = 3
)

// guestSessionOutputMaximum matches OUTPUT_MAXIMUM in guest-session.py.
const guestSessionOutputMaximum = (4 << 20) + 256

var errGuestSessionEnded = errors.New("guest control session ended")

type guestSessionReply struct {
	code           int
	stdout, stderr []byte
}

// guestSession carries control scripts to a Linux guest over one SSH
// connection. Opening a connection per script costs a key exchange, a login
// shell and several processes on both sides, while status polls and display
// changes arrive every second or two. It closes after a short idle period.
type guestSession struct {
	mu      sync.Mutex
	conn    *guestSessionConn
	retryAt time.Time
	idle    *time.Timer
	// opening ends when the connection being opened is ready or failed.
	// The opening runs outside mu: callers that do not need the connection
	// being opened do not wait for it. close cancels it with openCancel and
	// waits for its process to be reaped.
	opening    chan struct{}
	openCancel context.CancelFunc
	// openErr is why the last opening failed; it is given until retryAt.
	openErr error
	// epoch counts close calls: a connection opened across one is not kept.
	epoch uint64
}

type guestSessionConn struct {
	cancel    context.CancelFunc
	stdin     io.WriteCloser
	stdout    io.Closer
	closeOnce sync.Once
	// writing holds one frame writer at a time; a writer waiting for it
	// leaves when its context ends.
	writing chan struct{}
	mu      sync.Mutex
	waiting map[uint64]chan guestSessionReply
	next    uint64
	// ended closes after the process was reaped.
	ended chan struct{}
	// timeouts counts requests that timed out since the last reply.
	timeouts atomic.Int32
}

func (c *guestSessionConn) close() {
	c.closeOnce.Do(func() {
		c.cancel()
		_ = c.stdin.Close()
		_ = c.stdout.Close()
	})
}

func (c *guestSessionConn) alive() bool {
	select {
	case <-c.ended:
		return false
	default:
		return true
	}
}

func (c *guestSessionConn) receive(output *bufio.Reader, done func()) {
	defer close(c.ended)
	defer done()
	defer c.close()
	for {
		line, err := output.ReadString('\n')
		if err != nil {
			return
		}
		fields := strings.Fields(line)
		if len(fields) != 5 || fields[0] != "D" {
			return
		}
		id, idErr := strconv.ParseUint(fields[1], 10, 64)
		code, codeErr := strconv.Atoi(fields[2])
		outSize, outErr := strconv.Atoi(fields[3])
		errSize, errErr := strconv.Atoi(fields[4])
		if idErr != nil || codeErr != nil || outErr != nil || errErr != nil || outSize < 0 || outSize > guestSessionOutputMaximum || errSize < 0 || errSize > 1<<16 {
			return
		}
		data := make([]byte, outSize+errSize)
		if _, err = io.ReadFull(output, data); err != nil {
			return
		}
		c.timeouts.Store(0)
		c.mu.Lock()
		waiter := c.waiting[id]
		delete(c.waiting, id)
		c.mu.Unlock()
		if waiter != nil {
			waiter <- guestSessionReply{code: code, stdout: data[:outSize], stderr: data[outSize:]}
		}
	}
}

// openGuestSession starts the server on the guest. The command's stdin and
// stdout belong to the returned connection.
func openGuestSession(parent context.Context, command func(context.Context) *exec.Cmd) (*guestSessionConn, error) {
	ctx, cancel := context.WithCancel(parent)
	cmd := command(ctx)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		cancel()
		return nil, err
	}
	// The read end is ours, so closing it ends a blocked read even when
	// another process inherited the child's end.
	stdout, childOut, err := os.Pipe()
	if err != nil {
		_ = stdin.Close()
		cancel()
		return nil, err
	}
	cmd.Stdout = childOut
	err = cmd.Start()
	_ = childOut.Close()
	if err != nil {
		_ = stdin.Close()
		_ = stdout.Close()
		cancel()
		return nil, err
	}
	conn := &guestSessionConn{
		cancel: cancel, stdin: stdin, stdout: stdout, writing: make(chan struct{}, 1),
		waiting: map[uint64]chan guestSessionReply{}, ended: make(chan struct{}),
	}
	output := bufio.NewReaderSize(stdout, 64<<10)
	ready, readerDone := make(chan error, 1), make(chan struct{})
	go func() {
		defer close(readerDone)
		// A login shell may print before the server starts.
		for skipped := 0; skipped < 64; skipped++ {
			line, err := output.ReadString('\n')
			if err != nil {
				ready <- err
				return
			}
			if strings.TrimSpace(line) == guestSessionReady {
				ready <- nil
				return
			}
		}
		ready <- errors.New("guest control session did not start")
	}()
	select {
	case err = <-ready:
	case <-time.After(guestSessionStartup):
		err = errors.New("guest control session start timed out")
	case <-ctx.Done():
		err = ctx.Err()
	}
	if err != nil {
		conn.close()
		<-readerDone
		_ = cmd.Wait()
		return nil, err
	}
	go conn.receive(output, func() { _ = cmd.Wait() })
	return conn, nil
}

// run sends one script. sent reports whether the guest may have started it:
// when false, the caller can safely use a connection of its own instead.
func (g *guestSession) run(ctx context.Context, lifetime context.Context, command func(context.Context) *exec.Cmd, script string) (reply guestSessionReply, sent bool, err error) {
	return g.runInput(ctx, lifetime, command, script, nil, 0)
}

// runInput also passes standard input; a positive limit replaces the
// default 64 KiB output bound (the guest stops a script that exceeds it).
func (g *guestSession) runInput(ctx context.Context, lifetime context.Context, command func(context.Context) *exec.Cmd, script string, input []byte, limit int) (reply guestSessionReply, sent bool, err error) {
	header := ""
	if input != nil || limit > 0 {
		if limit <= 0 {
			limit = (64 << 10) + 256
		}
		if limit > guestSessionOutputMaximum || len(input) > 1<<20 {
			return reply, false, errors.New("guest control request exceeded its limit")
		}
		header = fmt.Sprintf(" %d %d", len(input), limit)
	}
	g.mu.Lock()
	conn := g.conn
	if conn == nil || !conn.alive() {
		g.conn = nil
		if time.Now().Before(g.retryAt) {
			err = g.openErr
			g.openErr = nil
			g.mu.Unlock()
			if err == nil {
				err = errGuestSessionEnded
			}
			return reply, false, err
		}
		if g.opening == nil {
			g.open(lifetime, command)
		}
		opening := g.opening
		g.mu.Unlock()
		select {
		case <-opening:
		case <-ctx.Done():
			return reply, false, ctx.Err()
		}
		// One opening per call: a connection that failed, ended at once or
		// was closed meanwhile leaves the caller to a connection of its own.
		g.mu.Lock()
		if conn = g.conn; conn == nil || !conn.alive() {
			err = g.openErr
			g.openErr = nil
			g.mu.Unlock()
			if err == nil {
				err = errGuestSessionEnded
			}
			return reply, false, err
		}
	}
	if g.idle != nil {
		g.idle.Stop()
	}
	conn.mu.Lock()
	conn.next++
	id, waiter := conn.next, make(chan guestSessionReply, 1)
	conn.waiting[id] = waiter
	conn.mu.Unlock()
	g.mu.Unlock()
	defer g.release(conn)
	forget := func() { conn.mu.Lock(); delete(conn.waiting, id); conn.mu.Unlock() }
	sent, err = g.writeFrame(ctx, conn, fmt.Sprintf("R %d %d%s\n%s%s", id, len(script), header, script, input))
	if err != nil {
		forget()
		return reply, sent, err
	}
	select {
	case reply = <-waiter:
		return reply, true, nil
	case <-ctx.Done():
		forget()
		if errors.Is(ctx.Err(), context.DeadlineExceeded) && conn.timeouts.Add(1) >= guestSessionTimeouts {
			// A half-dead transport would make every later request wait for
			// its full timeout. Drop it; callers fall back to SSH of their own.
			g.abandon(conn)
			return reply, true, ctx.Err()
		}
		// The cancel write must not hold up the caller when the transport
		// stops reading. It is bounded too, as polls that keep coming would
		// keep the connection from closing when idle.
		go func() {
			ctx, cancel := context.WithTimeout(lifetime, guestSessionIdle)
			defer cancel()
			_, _ = g.writeFrame(ctx, conn, fmt.Sprintf("C %d\n", id))
		}()
		return reply, true, ctx.Err()
	case <-conn.ended:
		forget()
		return reply, true, errGuestSessionEnded
	}
}

// writeFrame writes one whole frame. A writer still waiting for its turn
// leaves when ctx ends without touching the frame being written; once its
// own write has begun, ctx ending closes the connection, since anything
// after a partial frame would be read as part of it. sent reports whether
// the guest may have read the whole frame: such a request is never sent
// again.
func (g *guestSession) writeFrame(ctx context.Context, c *guestSessionConn, frame string) (sent bool, err error) {
	select {
	case <-ctx.Done():
		return false, ctx.Err()
	case <-c.ended:
		return false, errGuestSessionEnded
	case c.writing <- struct{}{}:
		defer func() { <-c.writing }()
	}
	if err := ctx.Err(); err != nil {
		return false, err
	}
	interrupted := make(chan struct{})
	stop := context.AfterFunc(ctx, func() { g.abandon(c); close(interrupted) })
	n, err := io.WriteString(c.stdin, frame)
	if !stop() {
		<-interrupted
		return true, ctx.Err()
	}
	if err != nil {
		c.close()
		// The server drops a frame shorter than its declared length.
		return n == len(frame), err
	}
	return true, nil
}

// open starts opening a connection in the background; g.mu is held. The
// connection outlives the caller that asked for it: it ends with lifetime
// or close.
func (g *guestSession) open(lifetime context.Context, command func(context.Context) *exec.Cmd) {
	ctx, cancel := context.WithCancel(lifetime)
	opening, epoch := make(chan struct{}), g.epoch
	g.opening, g.openCancel = opening, cancel
	go func() {
		defer close(opening)
		conn, err := openGuestSession(ctx, command)
		g.mu.Lock()
		g.opening, g.openCancel = nil, nil
		switch {
		case g.epoch != epoch:
			// Closed meanwhile: the callers waiting get errGuestSessionEnded.
			g.mu.Unlock()
			cancel()
			if conn != nil {
				conn.close()
				<-conn.ended
			}
			return
		case err != nil:
			g.retryAt, g.openErr = time.Now().Add(guestSessionRetry), err
			g.mu.Unlock()
			cancel()
			return
		}
		g.conn = conn
		g.mu.Unlock()
		// Closes after the idle period when no caller uses it.
		g.release(conn)
	}()
}

// abandon closes a stalled connection and holds off reopening it, so the
// callers use connections of their own meanwhile.
func (g *guestSession) abandon(conn *guestSessionConn) {
	g.mu.Lock()
	if g.conn == conn {
		g.conn = nil
		g.retryAt = time.Now().Add(guestSessionRetry)
	}
	g.mu.Unlock()
	conn.close()
}

func (g *guestSession) release(conn *guestSessionConn) {
	g.mu.Lock()
	defer g.mu.Unlock()
	conn.mu.Lock()
	busy := len(conn.waiting) > 0
	conn.mu.Unlock()
	if busy || g.conn != conn {
		return
	}
	if g.idle != nil {
		g.idle.Stop()
	}
	g.idle = time.AfterFunc(guestSessionIdle, func() {
		g.mu.Lock()
		defer g.mu.Unlock()
		conn.mu.Lock()
		busy := len(conn.waiting) > 0
		conn.mu.Unlock()
		if g.conn == conn && !busy {
			g.conn = nil
			conn.close()
		}
	})
}

// close ends the connection and an opening, and returns once their
// processes were reaped; a script still running on it reports an error.
func (g *guestSession) close() {
	g.mu.Lock()
	opening, cancel, conn := g.opening, g.openCancel, g.conn
	g.conn = nil
	if g.idle != nil {
		g.idle.Stop()
		g.idle = nil
	}
	g.retryAt, g.openErr = time.Time{}, nil
	g.epoch++
	g.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	if opening != nil {
		<-opening
	}
	if conn != nil {
		conn.close()
		<-conn.ended
	}
}

// guestShared runs a script on the shared connection. ok is false when the
// script was not sent and the caller should open a connection of its own.
func (s *Server) guestShared(ctx context.Context, script string) (reply guestSessionReply, ok bool, err error) {
	return s.link().shared(ctx, script, nil, 0)
}

// guestQuick is guest for idempotent scripts that run often or while the
// user waits: status polls and display changes share one SSH connection.
// The scripts must not depend on environment changed after it was opened.
func (s *Server) guestQuick(ctx context.Context, script string) ([]byte, error) {
	return s.link().Quick(ctx, script)
}

// guestSharedInput is guestQuick for a script that reads standard input and
// may answer with up to limit bytes: what runs once a minute should not open
// an SSH session each time.
func (s *Server) guestSharedInput(ctx context.Context, script string, input []byte, limit int) (stdout []byte, stderr string, err error) {
	return s.link().QuickInput(ctx, script, input, limit)
}
