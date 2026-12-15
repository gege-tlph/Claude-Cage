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
	downloaded := regexp.MustCompile(`apt-get install -y --download-only --no-install-recommends ([^<\n]+?) </dev/null >&2`).FindStringSubmatch(collectScript)
	if installed == nil || downloaded == nil {
		t.Fatalf("package lists not found: setup %v, collect %v", installed != nil, downloaded != nil)
	}
	if string(installed[1]) != downloaded[1] {
		t.Fatalf("collect.sh downloads %q, the GPU display installs %q", downloaded[1], installed[1])
	}
}
