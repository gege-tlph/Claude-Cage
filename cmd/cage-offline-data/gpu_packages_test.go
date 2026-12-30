package main

import (
	"os"
	"path/filepath"
	"regexp"
	"testing"
)

// The full package carries the packages the GPU display installs.
func TestCollectDownloadsGPUDisplayPackages(t *testing.T) {
	setup, err := os.ReadFile(filepath.Join("..", "..", "internal", "cage", "gpu-display-setup.sh"))
	if err != nil {
		t.Fatal(err)
	}
	installed := regexp.MustCompile(`local packages='([^']+)'`).FindSubmatch(setup)
	// With the option of that installation, or the cloud kernel comes along.
	downloaded := regexp.MustCompile(`apt-get install -y --download-only --no-install-recommends -o APT::Get::Upgrade-By-Source-Package=false ([^<\n]+?) </dev/null >&2`).FindStringSubmatch(collectScript)
	if installed == nil || downloaded == nil {
		t.Fatalf("package lists not found: setup %v, collect %v", installed != nil, downloaded != nil)
	}
	// The display's parts, then the browser's optional compositor, which
	// gpu_display_compositor installs on its own.
	if !regexp.MustCompile(`--no-remove xcompmgr <`).Match(setup) {
		t.Fatal("the GPU display no longer installs the compositor xcompmgr")
	}
	if want := string(installed[1]) + " xcompmgr"; want != downloaded[1] {
		t.Fatalf("collect.sh downloads %q, the GPU display installs %q", downloaded[1], want)
	}
}
