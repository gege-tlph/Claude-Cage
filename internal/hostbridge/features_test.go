package hostbridge

import (
	"encoding/json"
	"errors"
	"slices"
	"testing"
)

func TestUnreadContributionsNamesOnlyUnknownKinds(t *testing.T) {
	got := unreadContributions(json.RawMessage(`{"mcpServers":[],"views":[],"zeta":[],"desktopApps":[{"id":"x"}]}`))
	if want := []string{"desktopApps", "zeta"}; !slices.Equal(got, want) {
		t.Fatalf("unread = %v, want %v", got, want)
	}
	for _, raw := range []string{``, `null`, `[]`, `{"mcpServers":[],"settings":[],"uriHandlers":[]}`} {
		if got := unreadContributions(json.RawMessage(raw)); len(got) != 0 {
			t.Errorf("%q: unread = %v, want none", raw, got)
		}
	}
}

func TestManifestWithUnreadContributionIsRefusedByName(t *testing.T) {
	_, err := parseManifest([]byte(`{"name":"desk","version":"1","description":"d","permissions":[],"kind":"guest",
		"engines":{"cage":">=0.2.1"},"contributes":{"desktopApps":[{"id":"desk"}]}}`))
	var unread *UnreadFeatureError
	if !errors.As(err, &unread) || !slices.Equal(unread.Kinds, []string{"desktopApps"}) {
		t.Fatalf("err = %v, want an UnreadFeatureError naming desktopApps", err)
	}
}

func TestMarketEntryNotesUnreadContributions(t *testing.T) {
	var entry MarketEntry
	if err := json.Unmarshal([]byte(`{"name":"desk","version":"1","kind":"guest","engines":{"cage":">=0.2.1"},
		"contributes":{"mcpServers":[],"desktopApps":[{"id":"desk"}]}}`), &entry); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(entry.Unread, []string{"desktopApps"}) || entry.Contributes == nil {
		t.Fatalf("entry = %+v", entry)
	}
	if got := entry.Unavailable("0.2.5"); got != NeedsFeature {
		t.Fatalf("Unavailable = %q, want %q", got, NeedsFeature)
	}
	entry.Unread = nil
	if got := entry.Unavailable("0.2.5"); got != "" {
		t.Fatalf("without unread kinds Unavailable = %q, want none", got)
	}
}

// Ranges in the market are written in upstream's numbering, so they are
// checked against the plugin format, not this application's own version.
func TestMarketEntryRangesUseThePluginFormat(t *testing.T) {
	for _, tc := range []struct {
		spec, engine, want string
	}{
		{">=0.2.0", "0.2.5", ""},
		{"^0.2.1", "0.2.5", ""},
		{">=0.2.6", "0.2.5", NeedsNewerApplication},
		{"^0.2.1", "0.3.2", NeedsNewerApplication},
	} {
		entry := MarketEntry{Name: "p", Kind: KindHost, Engines: &Engines{Cage: tc.spec}}
		if got := entry.Unavailable(tc.engine); got != tc.want {
			t.Errorf("%s at %s: got %q, want %q", tc.spec, tc.engine, got, tc.want)
		}
	}
}
