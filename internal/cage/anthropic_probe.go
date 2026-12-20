package cage

import (
	"context"
	"crypto/tls"
	"errors"
	"net"
	"time"

	"github.com/miekg/dns"
)

// anthropicHost is where Claude Code and Claude Desktop send their requests.
const anthropicHost = "api.anthropic.com"

const (
	anthropicProbeAttempts = 2
	anthropicProbeTimeout  = 10 * time.Second // each attempt
	anthropicProbePause    = time.Second
)

// AnthropicFailure names the step at which the line did not reach Anthropic.
type AnthropicFailure string

const (
	AnthropicNoAddress   AnthropicFailure = "no_address"  // its name did not resolve through the line
	AnthropicNoConnect   AnthropicFailure = "no_connect"  // the proxy refused the connection
	AnthropicCut         AnthropicFailure = "cut"         // accepted, then closed before TLS was up
	AnthropicNoReply     AnthropicFailure = "no_reply"    // nothing came back in time
	AnthropicCertificate AnthropicFailure = "certificate" // something else answered for it
)

// ProbeAnthropic reports whether the configured line reaches Anthropic: ""
// when it does. It goes the way a guest connection goes, an address from the
// encrypted DNS and then the proxy, and ends after the TLS handshake: no
// request is sent. The caller runs it only on a network that is open, so the
// exit has passed its rule.
func ProbeAnthropic(ctx context.Context, cfg Config) (AnthropicFailure, error) {
	e, err := NewEgress(cfg)
	if err != nil {
		return AnthropicNoConnect, err
	}
	defer e.client.CloseIdleConnections()
	return probeAnthropic(ctx, e, &tls.Config{ServerName: anthropicHost, MinVersion: tls.VersionTLS12}, anthropicProbePause)
}

func probeAnthropic(ctx context.Context, e *Egress, config *tls.Config, pause time.Duration) (failure AnthropicFailure, err error) {
	for attempt := 1; ; attempt++ {
		failure, err = reachAnthropic(ctx, e, config)
		if err == nil || ctx.Err() != nil || attempt == anthropicProbeAttempts {
			return failure, err
		}
		select {
		case <-ctx.Done():
			return failure, err
		case <-time.After(pause):
		}
	}
}

func reachAnthropic(ctx context.Context, e *Egress, config *tls.Config) (AnthropicFailure, error) {
	ctx, cancel := context.WithTimeout(ctx, anthropicProbeTimeout)
	defer cancel()
	reply, err := e.ExchangeDNS(ctx, new(dns.Msg).SetQuestion(dns.Fqdn(config.ServerName), dns.TypeA))
	if err != nil {
		return AnthropicNoAddress, err
	}
	address := ""
	for _, record := range reply.Answer {
		if a, ok := record.(*dns.A); ok {
			address = a.A.String()
			break
		}
	}
	if address == "" {
		return AnthropicNoAddress, errors.New("no IPv4 address in the answer: " + dns.RcodeToString[reply.Rcode])
	}
	conn, err := e.DialContext(ctx, "tcp", net.JoinHostPort(address, "443"))
	if err != nil {
		if timedOut(ctx, err) {
			return AnthropicNoReply, err
		}
		return AnthropicNoConnect, err
	}
	defer conn.Close()
	err = tls.Client(conn, config).HandshakeContext(ctx)
	var certificate *tls.CertificateVerificationError
	switch {
	case err == nil:
		return "", nil
	case errors.As(err, &certificate):
		return AnthropicCertificate, err
	case timedOut(ctx, err):
		return AnthropicNoReply, err
	}
	// The bundled core grants a connection before it dials the node, so an
	// unreachable node and an exit refused by the target end here too.
	return AnthropicCut, err
}

func timedOut(ctx context.Context, err error) bool {
	var timeout net.Error
	return ctx.Err() != nil || errors.Is(err, context.DeadlineExceeded) || errors.As(err, &timeout) && timeout.Timeout()
}
