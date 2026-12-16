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
)

// The plugin market list and its pictures are kept on this computer, so the
// market opens with the last list at once, also after a restart, and a list
// past hostMarketMaxAge is read again in the background (the market page
// shows it once it is in). 刷新 still waits for the list.

// hostMarketWait: how long a request with a stale list waits for the
// background read before it answers with the kept list.
var hostMarketWait = 1200 * time.Millisecond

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

// storeHostMarketLocked takes the result of a read: a good list replaces
// the kept one and the pictures of plugins no longer listed are removed; a
// failed read keeps the last good list. cache.mu is held.
func (s *Server) storeHostMarketLocked(raw []byte, entries []hostbridge.MarketEntry, err error) {
	cache := &s.hostMarket
	cache.err = err
	if err != nil {
		return
	}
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

// fetchHostMarketLocked reads the list now. cache.mu is held.
func (s *Server) fetchHostMarketLocked(ctx context.Context) error {
	fetch, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	raw, entries, err := hostbridge.CommunityMarket.FetchIndex(fetch, s.hostMarketClient())
	s.storeHostMarketLocked(raw, entries, err)
	return err
}

// refreshHostMarketLocked starts a background read unless one runs, and
// returns when it is done. cache.mu is held.
func (s *Server) refreshHostMarketLocked() <-chan struct{} {
	cache := &s.hostMarket
	if cache.refreshing != nil {
		return cache.refreshing
	}
	done := make(chan struct{})
	cache.refreshing = done
	go func() {
		defer close(done)
		// Taken before cache.mu: lifetimeContext takes s.mu.
		life := s.lifetimeContext()
		ctx, cancel := context.WithTimeout(life, 30*time.Second)
		defer cancel()
		raw, entries, err := hostbridge.CommunityMarket.FetchIndex(ctx, s.hostMarketClient())
		cache.mu.Lock()
		defer cache.mu.Unlock()
		cache.refreshing = nil
		// A read cut off by the application closing changes nothing.
		if life.Err() != nil {
			return
		}
		s.storeHostMarketLocked(raw, entries, err)
	}()
	return done
}

// hostMarketList is the list for the market page and its pictures: the kept
// list at once when there is one, read again in the background when it is
// older than hostMarketMaxAge; refreshing says that read still runs. With no
// list, or with refresh, it reads and waits.
func (s *Server) hostMarketList(ctx context.Context, refresh bool) (entries []hostbridge.MarketEntry, fetched time.Time, err error, refreshing bool) {
	cache := &s.hostMarket
	cache.mu.Lock()
	s.loadHostMarketLocked()
	if refresh || cache.fetched.IsZero() {
		defer cache.mu.Unlock()
		if e := s.fetchHostMarketLocked(ctx); e != nil && cache.fetched.IsZero() {
			return nil, time.Time{}, e, false
		}
		return cache.entries, cache.fetched, cache.err, false
	}
	if time.Since(cache.fetched) < hostMarketMaxAge && cache.refreshing == nil {
		defer cache.mu.Unlock()
		return cache.entries, cache.fetched, cache.err, false
	}
	done := s.refreshHostMarketLocked()
	cache.mu.Unlock()
	select {
	case <-done:
	case <-time.After(hostMarketWait):
	case <-ctx.Done():
	}
	cache.mu.Lock()
	defer cache.mu.Unlock()
	return cache.entries, cache.fetched, cache.err, cache.refreshing != nil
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
