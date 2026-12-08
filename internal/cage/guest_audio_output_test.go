package cage

import (
	"os/exec"
	"strings"
	"testing"
)

func TestGuestAudioOutputScript(t *testing.T) {
	py := findPythonForTest(t)
	cmd := exec.CommandContext(t.Context(), py, "-I", "guest-audio-output.test.py")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("guest-audio-output.test.py failed: %v\n%s", err, out)
	}
}

// The script reaches the guest over SSH stdin, not through the installed
// components, so it must not change what "更新环境组件" compares.
func TestGuestAudioOutputScriptIsNotAComponent(t *testing.T) {
	if !strings.Contains(GuestAudioOutputScript(), "class AudioOutputBridge") {
		t.Fatal("audio output bridge is not embedded")
	}
	payload := strings.Join([]string{guestDependencies, guestEnv, componentStartScript(), ToolInstallPrelude()}, "\x00")
	if strings.Contains(payload, "AudioOutputBridge") {
		t.Fatal("the audio output bridge became part of the guest components")
	}
}
