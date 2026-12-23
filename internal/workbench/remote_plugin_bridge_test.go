package workbench

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/Lee-xeo/Claude-Cage/internal/hostbridge"
)

// What the user saved on the plugin page reaches the plugin when it is shared
// with a remote host, by the rules of this computer's own use.
func TestSharedPluginGetsSavedSettings(t *testing.T) {
	s := &Server{profile: t.TempDir()}
	if err := s.writePluginSettings(map[string]pluginSettingsRecord{"notes": {Values: map[string]string{"url": "http://127.0.0.1:1", "readonly": "true", "mode": "gone"}}}); err != nil {
		t.Fatal(err)
	}
	m := &clientPluginBridgeManager{profileDir: s.profile}
	manifest := hostbridge.Manifest{Name: "notes", Kind: hostbridge.KindHost, Contributes: &hostbridge.Contributes{Settings: []hostbridge.Setting{
		{ID: "readonly", Title: "Read only", Type: hostbridge.SettingBoolean, Env: "READONLY", Default: "false"},
		{ID: "url", Title: "Address", Type: hostbridge.SettingString, Env: "NOTES_URL", Required: true},
		{ID: "mode", Title: "Mode", Type: hostbridge.SettingChoice, Env: "NOTES_MODE", Choices: []string{"a", "b"}, Default: "a"},
		{ID: "debug", Title: "Debug", Type: hostbridge.SettingBoolean, Env: "NOTES_DEBUG"},
	}}}
	want := []string{"READONLY=true", "NOTES_URL=http://127.0.0.1:1", "NOTES_MODE=a", "NOTES_DEBUG=false"}
	env, err := m.pluginEnv(manifest)
	local, localErr := s.pluginSettingsEnv(context.Background(), manifest)
	if err != nil || localErr != nil || !slices.Equal(env, want) || !slices.Equal(env, local) {
		t.Fatalf("shared %q (%v), on this computer %q (%v)", env, err, local, localErr)
	}

	// An optional secret is left out, a required one is not shared at all.
	settings := manifest.Contributes.Settings
	manifest.Contributes.Settings = append(slices.Clone(settings), hostbridge.Setting{ID: "token", Title: "Token", Type: hostbridge.SettingSecret, Env: "NOTES_TOKEN"})
	if env, err = m.pluginEnv(manifest); err != nil || !slices.Equal(env, want) {
		t.Fatalf("with an optional secret: %q (%v)", env, err)
	}
	manifest.Contributes.Settings[len(settings)].Required = true
	if _, err = m.pluginEnv(manifest); !errors.Is(err, errBridgeNeedsSecret) {
		t.Fatalf("with a required secret: %v", err)
	}

	// Without a value for a required setting the user is told which.
	manifest.Contributes.Settings = settings
	if err := s.writePluginSettings(nil); err != nil {
		t.Fatal(err)
	}
	if _, err = m.pluginEnv(manifest); err == nil || bridgePluginProblem(err).Error() != pluginSettingsMissingMessage([]string{"Address"}) {
		t.Fatalf("without the address: %v", err)
	}

	// Settings that are there but cannot be read are not taken for none.
	unread := &clientPluginBridgeManager{profileDir: t.TempDir()}
	if err := os.Mkdir(filepath.Join(unread.profileDir, pluginSettingsFile), 0o700); err != nil {
		t.Fatal(err)
	}
	if env, err = unread.pluginEnv(manifest); !errors.Is(err, errBridgeSettingsRead) {
		t.Fatalf("with an unreadable file: %q (%v)", env, err)
	}
}
