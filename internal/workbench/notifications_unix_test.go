//go:build !windows

package workbench

import (
	"bufio"
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
)

// The host sends the composed watcher to the guest's python3 on standard
// input. Run that exact source the same way: it must reach its first event,
// not stop at a name the ROOT line borrowed from cli_channel.py.
func TestNotificationWatcherRunsAsSent(t *testing.T) {
	python, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("python3 unavailable")
	}
	home := t.TempDir()
	connection := uuid.NewString()
	state := filepath.Join(home, ".local/share/workbench/cli-channels", connection)
	if err := os.MkdirAll(state, 0o700); err != nil {
		t.Fatal(err)
	}
	record, _ := json.Marshal(map[string]any{"cli_id": uuid.NewString(), "turn_done": 1, "updated_at": time.Now().Unix()})
	if err := os.WriteFile(filepath.Join(state, "state.json"), record, 0o600); err != nil {
		t.Fatal(err)
	}
	payload, _ := json.Marshal(map[string]any{"connections": []string{connection}, "max_age": notificationMaxAge.Seconds()})
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, python, "-I", "-", string(payload))
	cmd.Env = []string{"HOME=" + home, "PATH=/usr/bin:/bin"}
	cmd.Stdin = strings.NewReader(cliEventsWatchSource())
	var stderr strings.Builder
	cmd.Stderr = &stderr
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		cancel()
		_ = cmd.Wait()
	}()
	line, err := bufio.NewReader(stdout).ReadString('\n')
	var event struct {
		ID    string `json:"id"`
		Event string `json:"event"`
	}
	if err != nil || json.Unmarshal([]byte(line), &event) != nil || event.ID != connection+":turn:1" || event.Event != "turn_completed" {
		t.Fatalf("watcher did not report the completed turn: %q %v\n%s", line, err, stderr.String())
	}
}
