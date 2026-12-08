package workbench

import (
	"context"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/Lee-xeo/Claude-Cage/internal/desktop"
	"github.com/Lee-xeo/Claude-Cage/internal/hostbridge"
)

// Upstream issue #1602: once a plugin is always allowed, no dialog opens, so
// a call longer than the dialog can show runs. Before the grant, and for a
// tool asked about every time, the limit stays.
func TestHostApprovalAlwaysAllowedPluginTakesLongArguments(t *testing.T) {
	var asked atomic.Int32
	approvals := approvalsAnswering(desktop.Always, true, &asked, nil)
	approvals.permissions = map[string][]string{"notes": {"files"}}
	approvals.grants = &hostGrants{path: filepath.Join(t.TempDir(), "host-grants.json")}
	long := `{"body":"` + strings.Repeat("长", hostApprovalCommandMax) + `"}`

	if err := approvals.approveTool(context.Background(), hostbridge.ToolRequest{Plugin: "notes", Tool: "write", Arguments: long}); err == nil || asked.Load() != 0 {
		t.Fatalf("before any grant a long call was not refused unasked (asked %d): %v", asked.Load(), err)
	}
	if err := approvals.approveTool(context.Background(), hostbridge.ToolRequest{Plugin: "notes", Tool: "write", Arguments: "{}"}); err != nil || asked.Load() != 1 {
		t.Fatalf("grant: asked %d, %v", asked.Load(), err)
	}
	if err := approvals.approveTool(context.Background(), hostbridge.ToolRequest{Plugin: "notes", Tool: "write", Arguments: long}); err != nil || asked.Load() != 1 {
		t.Fatalf("an always-allowed long call: asked %d, %v", asked.Load(), err)
	}
	if err := approvals.approveTool(context.Background(), hostbridge.ToolRequest{Plugin: "notes", Tool: "write", Arguments: "{\"a\":\"x\u0000\"}" + string(rune(0))}); err == nil {
		t.Fatal("a NUL went through")
	}

	// A tool asked about every time keeps the limit.
	approvals.neverAlways = map[string]bool{"notes/delete": true}
	if err := approvals.approveTool(context.Background(), hostbridge.ToolRequest{Plugin: "notes", Tool: "delete", Arguments: long}); err == nil || asked.Load() != 1 {
		t.Fatalf("a long call to an every-time tool was not refused unasked (asked %d): %v", asked.Load(), err)
	}

	// The remote bridge's path (decide) behaves the same.
	if err := approvals.decide(context.Background(), hostGrantPlugin+"notes", []string{"files"}, long, len(long), "t", "m", remoteApprovalPrompt{}, uiApprovalRequest{}); err != nil || asked.Load() != 1 {
		t.Fatalf("decide with a grant: asked %d, %v", asked.Load(), err)
	}
}
