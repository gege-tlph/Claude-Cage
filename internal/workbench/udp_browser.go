package workbench

import (
	"context"
	"time"

	"github.com/Lee-xeo/Claude-Cage/internal/cage"
	"github.com/Lee-xeo/Claude-Cage/internal/diagnostics"
)

// The environment's browser reads this policy again by itself when the file
// changes, without a restart. guest-services.sh writes the TCP-only one, so
// WebRTC sends no UDP until the gate lets it out.
const browserWebRTCPolicyFile = "/etc/chromium/policies/managed/cage-webrtc.json"

const (
	webRTCNoUDP = "disable_non_proxied_udp"
	// webRTCUDP uses the default route only and names no local address.
	webRTCUDP = "default_public_interface_only"
)

// syncBrowserUDP lets pages use WebRTC over UDP while the gate carries it.
// The gate decides what leaves; the policy only keeps pages from waiting on
// UDP that cannot. A failure changes nothing else, and the exit monitor
// tries again.
func (s *Server) syncBrowserUDP() {
	if _, written := s.browserWebRTC(); written {
		return
	}
	ctx, done, err := s.beginActivity(context.Background())
	if err != nil {
		return
	}
	go func() {
		defer done()
		// One write at a time, each of the state at that moment.
		s.udpRoute.policyOp.Lock()
		defer s.udpRoute.policyOp.Unlock()
		policy, written := s.browserWebRTC()
		if written {
			return
		}
		ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
		defer cancel()
		write := s.writeBrowserWebRTC
		if write == nil {
			write = s.writeBrowserWebRTCPolicy
		}
		if err := write(ctx, policy.handling); err != nil {
			if ctx.Err() == nil {
				_ = diagnostics.New(s.profile).Record("warn", "browser", "浏览器 WebRTC 策略没有写入，保留原来的："+err.Error())
			}
			return
		}
		s.mu.Lock()
		s.udpRoute.policy = policy
		s.mu.Unlock()
	}()
}

// webRTCPolicy is a policy value and the environment's run it is for.
type webRTCPolicy struct{ run, handling string }

// browserWebRTC is the policy the open gate asks for now. written: nothing
// to do, as it is in place or no gate is open.
func (s *Server) browserWebRTC() (policy webRTCPolicy, written bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	gate := s.safety.Gate
	if gate == nil || gate.Mode != cage.GateOpen || !gate.SupportsUDP {
		return policy, true
	}
	policy = webRTCPolicy{run: gate.RunID, handling: webRTCNoUDP}
	if gate.UDP {
		policy.handling = webRTCUDP
	}
	return policy, policy == s.udpRoute.policy
}

func (s *Server) writeBrowserWebRTCPolicy(ctx context.Context, handling string) error {
	// Replaced in one step, from outside the directory: Chromium reads every
	// file in it.
	_, err := s.guestQuick(ctx, `f=`+browserWebRTCPolicyFile+`
[ -d "${f%/*}" ] || exit 0
new=/etc/chromium/policies/.cage-webrtc.new
printf '%s\n' '{"WebRtcIPHandling":"`+handling+`"}' | sudo -n tee "$new" >/dev/null && sudo -n chmod 0644 "$new" && sudo -n mv -f "$new" "$f"`)
	return err
}
