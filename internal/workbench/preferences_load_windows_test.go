package workbench

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"testing"
	"time"
)

// holdFile opens path as a program that shares it with nobody.
func holdFile(t *testing.T, path string) (release func()) {
	t.Helper()
	name, err := syscall.UTF16PtrFromString(path)
	if err != nil {
		t.Fatal(err)
	}
	handle, err := syscall.CreateFile(name, syscall.GENERIC_READ, 0, nil, syscall.OPEN_EXISTING, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	return func() { _ = syscall.CloseHandle(handle) }
}

// A program that holds workbench.json for a moment does not cost its settings.
func TestPreferencesReadWaitsForAnotherProgram(t *testing.T) {
	s := testServer(t)
	path := filepath.Join(s.profile, "workbench.json")
	if err := os.WriteFile(path, []byte(savedSettings), 0o600); err != nil {
		t.Fatal(err)
	}
	release := holdFile(t, path)
	time.AfterFunc(150*time.Millisecond, release)
	s.loadPreferences()
	if s.preferencesUnread != nil || s.preferences.DebianMirror != "ustc" || s.preferences.HostPluginsOff != "notes,mail" {
		t.Fatalf("read %+v, %v", s.preferences, s.preferencesUnread)
	}
}

// A start goes on while another program keeps workbench.json to itself.
func TestStartWithHeldPreferences(t *testing.T) {
	shortPreferencesRead(t)
	remote := maintenanceRemote(t, t.TempDir(), func(s *Server) {
		path := filepath.Join(s.profile, "workbench.json")
		if err := os.WriteFile(path, []byte(savedSettings), 0o600); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(holdFile(t, path))
	})
	if remote == "" {
		t.Fatal("the start sent nothing")
	}
}

// Another program opens the file while the workbench runs: what Cage sets
// itself holds without it, and is in the file with the next save.
func TestSettledPreferencesOutliveAFailedSave(t *testing.T) {
	s := testServer(t)
	path := filepath.Join(s.profile, "workbench.json")
	if err := os.WriteFile(path, []byte(savedSettings), 0o600); err != nil {
		t.Fatal(err)
	}
	s.loadPreferences()
	release := holdFile(t, path)
	if err := s.prepareEnvironment(); err != nil {
		t.Errorf("the start failed over a file in use: %v", err)
	}
	next, err := s.settlePreferences(func(p *Preferences) (bool, error) { p.Workspace = "project"; return true, nil })
	if err != nil || next.Workspace != "project" || s.workspace() != "project" {
		t.Errorf("current project of this run: %+v, %v", next, err)
	}
	if _, err := s.updatePreferences(func(p *Preferences) (bool, error) { p.Clock12Hour = true; return true, nil }); err == nil {
		t.Error("a user's change that was not saved was reported as saved")
	}
	release()
	if _, err := s.updatePreferences(func(p *Preferences) (bool, error) { p.Clock12Hour = true; return true, nil }); err != nil {
		t.Fatal(err)
	}
	if saved := storedPreferences(t, s); saved.Workspace != "project" || !saved.Clock12Hour {
		t.Errorf("saved: %+v", saved)
	}
}

// Serve itself, in a process of its own (TestServeKeepsHeldPreferences).
func TestServeWithHeldPreferencesChild(t *testing.T) {
	config := os.Getenv("SERVE_HELD_PREFERENCES")
	if config == "" {
		t.Skip("child only")
	}
	preferencesReadWait = 200 * time.Millisecond
	if err := Serve(config); err != nil {
		t.Fatal(err)
	}
}

// Held for longer than the start waits and released during it, the file
// still holds the user's settings once the workbench runs.
func TestServeKeepsHeldPreferences(t *testing.T) {
	profile := filepath.Join(settledTempDir(t), "profile")
	if err := os.MkdirAll(profile, 0o700); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(profile, "workbench.json")
	if err := os.WriteFile(file, []byte(savedSettings), 0o600); err != nil {
		t.Fatal(err)
	}
	release := holdFile(t, file)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestServeWithHeldPreferencesChild$", "-test.timeout=40s")
	cmd.Env = append(os.Environ(), "SERVE_HELD_PREFERENCES="+filepath.Join(profile, "config.json"), "AGENT_VM_QEMU_DIR="+t.TempDir())
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &out
	if err := cmd.Start(); err != nil {
		release()
		t.Fatal(err)
	}
	await := func(name string) {
		for ctx.Err() == nil {
			if _, err := os.Stat(filepath.Join(profile, name)); err == nil {
				return
			}
			time.Sleep(2 * time.Millisecond)
		}
	}
	// Written after the settings are read and before they were saved again.
	await("environment.json")
	release()
	await("control.json")
	_ = cmd.Process.Kill()
	_ = cmd.Wait()
	if ctx.Err() != nil {
		t.Fatalf("the workbench did not start: %.600s", out.String())
	}
	if got, err := os.ReadFile(file); err != nil || string(got) != savedSettings {
		t.Fatalf("workbench.json was replaced: %s, %v", got, err)
	}
}
