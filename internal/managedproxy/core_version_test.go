package managedproxy

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func TestBundledCoreVersionMatchesThePin(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("..", "..", "packaging", "proxy-core.json"))
	if err != nil {
		t.Fatal(err)
	}
	var pin struct {
		Version string `json:"version"`
	}
	if err := json.Unmarshal(data, &pin); err != nil {
		t.Fatal(err)
	}
	if pin.Version != BundledCoreVersion || subscriptionUserAgent != "clash.meta/"+pin.Version {
		t.Fatalf("pin %s, BundledCoreVersion %s, User-Agent %s", pin.Version, BundledCoreVersion, subscriptionUserAgent)
	}
}
