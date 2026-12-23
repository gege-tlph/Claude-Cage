package workbench

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"
)

type networkIntent struct {
	Version      int    `json:"version"`
	Paused       bool   `json:"paused"`
	PauseVersion uint64 `json:"pause_version"`
	// PausedAt is when the user paused the network. A pause that comes with
	// stopping the environment has none, nor has one saved before this field.
	PausedAt time.Time `json:"paused_at,omitzero"`
}

// An absent record can belong to an older profile whose pause was memory-only.
// Keep it offline until an explicit user operation establishes a durable intent.
func (s *Server) restoreNetworkIntent() error {
	paused, generation, pausedAt := true, uint64(0), time.Time{}
	data, err := os.ReadFile(filepath.Join(s.profile, "network-intent.json"))
	if err == nil {
		var record struct {
			Version      int       `json:"version"`
			Paused       *bool     `json:"paused"`
			PauseVersion *uint64   `json:"pause_version"`
			PausedAt     time.Time `json:"paused_at"`
		}
		if json.Unmarshal(data, &record) != nil || record.Version != 1 || record.Paused == nil || record.PauseVersion == nil {
			err = errors.New("保存的网络暂停状态无效")
		} else {
			paused, generation = *record.Paused, *record.PauseVersion
			if paused {
				pausedAt = record.PausedAt
			}
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.networkPaused, s.networkPausedAt, s.safety.pauseVersion = paused, pausedAt, generation
	if err != nil && !os.IsNotExist(err) {
		s.networkIntentError = "无法读取网络暂停状态，请确认后手动恢复。"
		return errors.New(s.networkIntentError)
	}
	s.networkIntentError = ""
	return nil
}

// Caller holds mu so a later pause cannot be overwritten by a pending resume.
func (s *Server) saveNetworkIntentLocked(paused bool) error {
	at := s.networkPausedAt
	if !paused {
		at = time.Time{}
	}
	if err := writePrivate(filepath.Join(s.profile, "network-intent.json"), networkIntent{Version: 1, Paused: paused, PauseVersion: s.safety.pauseVersion, PausedAt: at}); err != nil {
		s.networkPaused = true
		s.networkIntentError = "无法保存网络暂停状态，请解决配置写入问题后重试。"
		return fmt.Errorf("无法保存网络暂停状态，请解决配置写入问题后重试：%w", err)
	}
	s.networkPaused, s.networkPausedAt = paused, at
	s.networkIntentError = ""
	return nil
}

func (s *Server) resumeNetworkIntentAt(generation uint64) error {
	s.mu.Lock()
	if generation != s.safety.pauseVersion {
		s.mu.Unlock()
		return nil
	}
	err := s.saveNetworkIntentLocked(false)
	s.mu.Unlock()
	if err != nil {
		_ = s.closeProxyGate("网络恢复意图无法保存")
	}
	return err
}
