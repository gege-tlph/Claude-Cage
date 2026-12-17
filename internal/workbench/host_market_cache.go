package workbench

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/Lee-xeo/Claude-Cage/internal/diagnostics"
	"github.com/Lee-xeo/Claude-Cage/internal/hostbridge"
	"github.com/Lee-xeo/Claude-Cage/internal/usererror"
)

// The plugin market list and its pictures are kept on this computer, so the
// market opens with the last list at once, also after a restart, and a list
// past hostMarketMaxAge is read again in the background (the market page
// shows it once it is in). 刷新 still waits for the list. While the
// environment is ready, the list and new pictures are also read ahead
// (preReadHostMarket), so the market opens with the latest at once.

// hostMarketWait: how long a request with a stale list waits for the
// background read before it answers with the kept list.
var hostMarketWait = 1200 * time.Millisecond

// hostMarketRetry: after a failed read, the page and its pictures read a
// stale list again only this much later, twice as long after each further
// failure, up to hostMarketMaxAge. 刷新 and installs read at once.
var hostMarketRetry = 30 * time.Second

// hostMarketAsk is what a market page request asks for.
type hostMarketAsk int

const (
	// hostMarketOpen: the kept list, read again in the background when it
	// is stale.
	hostMarketOpen hostMarketAsk = iota
	// hostMarketPoll: the page asking again after an answer that said a read
	// runs; it waits for that read and never starts one.
	hostMarketPoll
	// hostMarketRefresh: 刷新, a read of its own, waited for.
	hostMarketRefresh
)

type hostMarketFile struct {
	Fetched time.Time       `json:"fetched"`
	Index   json.RawMessage `json:"index"`
}

// The kept list and pictures have a folder of their own under state: state
// can be a junction to the environment's storage, and private files are
// written only into a real directory (host.EnsurePrivateDir).
func (s *Server) hostMarketDir() string {
	return filepath.Join(s.profile, "state", "plugin-market")
}

func (s *Server) hostMarketFilePath() string {
	return filepath.Join(s.hostMarketDir(), "index.json")
}

func (s *Server) hostMarketIconDir() string {
	return filepath.Join(s.hostMarketDir(), "icons")
}

// loadHostMarketLocked fills an empty cache from the kept list, once.
// cache.mu is held.
func (s *Server) loadHostMarketLocked() {
	cache := &s.hostMarket
	if cache.diskRead || !cache.fetched.IsZero() || s.profile == "" {
		cache.diskRead = true
		return
	}
	cache.diskRead = true
	data, err := os.ReadFile(s.hostMarketFilePath())
	if err != nil {
		return
	}
	var kept hostMarketFile
	if json.Unmarshal(data, &kept) != nil || kept.Fetched.IsZero() {
		return
	}
	entries, err := hostbridge.CommunityMarket.Parse(kept.Index)
	if err != nil {
		return
	}
	cache.entries, cache.fetched = entries, kept.Fetched
}

// storeHostMarketLocked takes the result of read n: a good list replaces
// the kept one and the pictures of plugins no longer listed are removed; a
// failed read keeps the last good list. A read that ends after one started
// later changes nothing, neither the list, its error nor the kept pictures.
// cache.mu is held.
func (s *Server) storeHostMarketLocked(n uint64, raw []byte, entries []hostbridge.MarketEntry, err error) {
	cache := &s.hostMarket
	if n < cache.shown {
		return
	}
	cache.shown = n
	cache.err = err
	if err != nil {
		cache.failures++
		cache.retryAt = time.Now().Add(hostMarketBackoff(cache.failures))
		return
	}
	cache.failures, cache.retryAt = 0, time.Time{}
	cache.entries, cache.fetched = entries, time.Now()
	if s.profile == "" {
		return
	}
	if err := writePrivate(s.hostMarketFilePath(), hostMarketFile{Fetched: cache.fetched, Index: json.RawMessage(raw)}); err != nil {
		diagnostics.Log("warn", "host-tools", fmt.Sprintf("market list not kept: %v", err))
	}
	keep := map[string]bool{}
	for _, entry := range entries {
		keep[hostMarketIconKey(entry)] = true
	}
	if names, err := os.ReadDir(s.hostMarketIconDir()); err == nil {
		for _, name := range names {
			if !keep[name.Name()] {
				_ = os.Remove(filepath.Join(s.hostMarketIconDir(), name.Name()))
			}
		}
	}
}

// hostMarketBackoff is how long a stale list waits for its next read for
// the page after that many reads failed one after another.
func hostMarketBackoff(failures int) time.Duration {
	wait := hostMarketRetry
	for ; failures > 1 && wait < hostMarketMaxAge; failures-- {
		wait *= 2
	}
	return min(wait, hostMarketMaxAge)
}

// startHostMarketReadLocked starts a read of the list. It runs to its end
// when the request that started it goes away, so others can wait for it;
// the application closing cuts it off and then it changes nothing.
// cache.mu is held.
func (s *Server) startHostMarketReadLocked() *hostMarketRead {
	cache := &s.hostMarket
	cache.started++
	read := &hostMarketRead{n: cache.started, done: make(chan struct{})}
	cache.reading = read
	go func() {
		defer close(read.done)
		// Taken before cache.mu: lifetimeContext takes s.mu.
		life := s.lifetimeContext()
		ctx, cancel := context.WithTimeout(life, 30*time.Second)
		defer cancel()
		raw, entries, err := hostbridge.CommunityMarket.FetchIndex(ctx, s.hostMarketClient())
		cache.mu.Lock()
		defer cache.mu.Unlock()
		if cache.reading == read {
			cache.reading = nil
		}
		if life.Err() != nil {
			return
		}
		s.storeHostMarketLocked(read.n, raw, entries, err)
	}()
	return read
}

// awaitHostMarketLocked lets cache.mu go until read ends, ctx ends or give
// fires (never when nil), and returns the list as it then is. Without a list
// it returns why there is none. cache.mu is held on entry and on return.
func (s *Server) awaitHostMarketLocked(ctx context.Context, read *hostMarketRead, give <-chan time.Time) ([]hostbridge.MarketEntry, time.Time, error) {
	cache := &s.hostMarket
	cache.mu.Unlock()
	select {
	case <-read.done:
	case <-give:
	case <-ctx.Done():
	}
	cache.mu.Lock()
	if cache.fetched.IsZero() {
		err := cache.err
		if err == nil {
			err = ctx.Err()
		}
		if err == nil {
			err = context.Canceled
		}
		return nil, time.Time{}, err
	}
	return cache.entries, cache.fetched, cache.err
}

// hostMarketList is the list for the market page and its pictures: the kept
// list at once when there is one, read again in the background when it is
// older than hostMarketMaxAge and no failed read asks to wait
// (hostMarketBackoff); refreshing says a read still runs. A failed read
// leaves the kept list with the failure. With no list it reads and waits;
// 刷新 starts a read of its own and waits.
func (s *Server) hostMarketList(ctx context.Context, ask hostMarketAsk) (entries []hostbridge.MarketEntry, fetched time.Time, err error, refreshing bool) {
	cache := &s.hostMarket
	cache.mu.Lock()
	defer cache.mu.Unlock()
	s.loadHostMarketLocked()
	read := cache.reading
	kept := !cache.fetched.IsZero()
	switch {
	case ask == hostMarketRefresh:
		read = s.startHostMarketReadLocked()
	case read != nil:
	case ask == hostMarketPoll || kept && (time.Since(cache.fetched) < hostMarketMaxAge || time.Now().Before(cache.retryAt)):
		return cache.entries, cache.fetched, cache.err, false
	default:
		read = s.startHostMarketReadLocked()
	}
	var give <-chan time.Time
	if kept && ask != hostMarketRefresh {
		give = time.After(hostMarketWait)
	}
	entries, fetched, err = s.awaitHostMarketLocked(ctx, read, give)
	return entries, fetched, err, cache.reading != nil
}

// hostMarketFailure is a failed read as the market page shows it: what the
// market answered, that it did not answer in time or could not be reached,
// or that the list it gave does not read as one. The page adds which list
// it still shows; the error itself goes to the log.
func hostMarketFailure(err error) *usererror.Failure {
	var status *hostbridge.StatusError
	var list *hostbridge.ListError
	var timeout interface{ Timeout() bool }
	switch {
	case errors.As(err, &status):
		return usererror.Fail("读取插件市场", fmt.Sprintf("原因是插件市场返回 HTTP %d", status.Code), "稍后重试", err)
	case errors.As(err, &list):
		return usererror.Fail("读取插件市场", "原因是插件列表无法识别", "稍后重试", err)
	case errors.Is(err, context.DeadlineExceeded) || errors.As(err, &timeout) && timeout.Timeout():
		return usererror.Fail("读取插件市场", "原因是插件市场 30 秒内没有响应", "检查主机网络或代理后重试", err)
	default:
		return usererror.Fail("读取插件市场", "原因是连不上插件市场", "检查主机网络或代理后重试", err)
	}
}

// hostMarketIconKey names a picture by its address and the plugin version,
// so a new version reads its picture again.
func hostMarketIconKey(entry hostbridge.MarketEntry) string {
	sum := sha256.Sum256([]byte(entry.Icon + "\n" + entry.Version))
	return hex.EncodeToString(sum[:12])
}

// hostMarketIcon serves a listed plugin's picture from this computer,
// reading and keeping it the first time.
func (s *Server) hostMarketIcon(ctx context.Context, entry hostbridge.MarketEntry) ([]byte, string, error) {
	if entry.Icon == "" {
		return nil, "", os.ErrNotExist
	}
	kind := hostbridge.IconType(entry.Icon)
	path := filepath.Join(s.hostMarketIconDir(), hostMarketIconKey(entry))
	if s.profile != "" {
		if data, err := os.ReadFile(path); err == nil && len(data) > 0 && len(data) <= hostbridge.IconLimit {
			return data, kind, nil
		}
	}
	fetch, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	data, kind, err := hostbridge.CommunityMarket.FetchIcon(fetch, s.hostMarketClient(), entry)
	if err != nil {
		return nil, "", err
	}
	if len(data) == 0 {
		return nil, "", errors.New("empty plugin picture")
	}
	if s.profile != "" {
		if err := writePrivateBytes(path, data); err != nil {
			diagnostics.Log("warn", "host-tools", fmt.Sprintf("market picture not kept: %v", err))
		}
	}
	return data, kind, nil
}

// hostMarketPreReadTick: how often preReadHostMarket looks; it reads the list
// once it is this close to hostMarketMaxAge, so an open finds it fresh.
// hostMarketIconRetry: a picture that failed to read is read ahead again
// only this much later (the page still reads it when shown).
var (
	hostMarketPreReadTick = time.Minute
	hostMarketIconRetry   = time.Hour
)

// preReadHostMarket reads the market ahead until done closes
// (preReadHostMarketOnce each tick).
func (s *Server) preReadHostMarket(done <-chan struct{}) {
	ticker := time.NewTicker(hostMarketPreReadTick)
	defer ticker.Stop()
	failed := map[string]time.Time{}
	for {
		select {
		case <-done:
			return
		case <-ticker.C:
			s.preReadHostMarketOnce(failed)
		}
	}
}

// preReadHostMarketOnce, only while the environment is ready: the list when
// it is within a tick of its max age and no failed read asks to wait
// (hostMarketBackoff), the way the page reads it, then one by one the
// pictures of listed plugins not kept yet. failed holds when a picture that
// failed may be read again.
func (s *Server) preReadHostMarketOnce(failed map[string]time.Time) {
	if ready, _ := s.isReady(); !ready || s.profile == "" {
		return
	}
	// Taken before cache.mu: lifetimeContext takes s.mu.
	life := s.lifetimeContext()
	cache := &s.hostMarket
	cache.mu.Lock()
	s.loadHostMarketLocked()
	read := cache.reading
	if read == nil && (cache.fetched.IsZero() || time.Since(cache.fetched) >= hostMarketMaxAge-hostMarketPreReadTick) && !time.Now().Before(cache.retryAt) {
		read = s.startHostMarketReadLocked()
	}
	cache.mu.Unlock()
	if read != nil {
		select {
		case <-read.done:
		case <-life.Done():
			return
		}
	}
	cache.mu.Lock()
	entries := cache.entries
	cache.mu.Unlock()
	listed := map[string]bool{}
	for _, entry := range entries {
		if entry.Icon == "" {
			continue
		}
		key := hostMarketIconKey(entry)
		listed[key] = true
		if info, err := os.Stat(filepath.Join(s.hostMarketIconDir(), key)); err == nil && info.Size() > 0 || time.Now().Before(failed[key]) {
			continue
		}
		if ready, _ := s.isReady(); !ready || life.Err() != nil {
			return
		}
		if _, _, err := s.hostMarketIcon(life, entry); err != nil {
			failed[key] = time.Now().Add(hostMarketIconRetry)
		} else {
			delete(failed, key)
		}
	}
	for key := range failed {
		if !listed[key] {
			delete(failed, key)
		}
	}
}
