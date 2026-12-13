package cage

import (
	"strings"
	"testing"
)

// Login sessions (the host's SSH connections) must not hold a power off for
// systemd's default 90 s: the component update installs a stop timeout for
// every session scope, before the daemon reload that makes systemd read it.
func TestGuestServicesBoundSessionScopeStop(t *testing.T) {
	const dropIn = "sudo tee /etc/systemd/system/session-.scope.d/stop-timeout.conf >/dev/null <<'UNIT'\n[Scope]\nTimeoutStopSec=10s\nUNIT\n"
	at := strings.Index(guestServices, dropIn)
	if at < 0 {
		t.Fatal("guest-services.sh does not install the session scope stop timeout")
	}
	if !strings.Contains(guestServices[:at], "sudo install -d -m 0755 /etc/systemd/system/session-.scope.d\n") {
		t.Fatal("the drop-in directory is not created before the drop-in is written")
	}
	if !strings.Contains(guestServices[at:], "sudo systemctl daemon-reload\n") {
		t.Fatal("no daemon reload after the drop-in: systemd would not read it until the next boot")
	}
	if !strings.Contains(componentStartScript(), dropIn) {
		t.Fatal("the component update does not carry the drop-in")
	}
}
