package workbench

import (
	"encoding/json"
	"net/http"
	"testing"
)

// Without a running core the counters are unknown: the reply says so, so the
// status bar shows — instead of a 0 B/s rate.
func TestProxyConnectionsMarksUnknownCounters(t *testing.T) {
	s := testServer(t)
	resp := request(s, http.MethodGet, "/api/proxy/connections", s.origin, "", true)
	if resp.Code != http.StatusOK {
		t.Fatalf("status %d: %s", resp.Code, resp.Body.String())
	}
	var reply struct {
		Available   *bool `json:"available"`
		Connections []any `json:"connections"`
	}
	if err := json.Unmarshal(resp.Body.Bytes(), &reply); err != nil {
		t.Fatal(err)
	}
	if reply.Available == nil || *reply.Available || reply.Connections == nil {
		t.Fatalf("unavailable core reported as known counters: %s", resp.Body.String())
	}
}
