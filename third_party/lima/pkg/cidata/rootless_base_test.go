// SPDX-FileCopyrightText: Copyright The Lima Authors
// SPDX-License-Identifier: Apache-2.0

package cidata

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"gotest.tools/v3/assert"
)

// The boot script makes systemd load its units again only at the boot that
// writes the cgroup delegation; at the later ones the file is loaded already.
func TestRootlessBaseReloadsSystemdOnce(t *testing.T) {
	shell, err := exec.LookPath("sh")
	if err != nil {
		t.Skip("sh unavailable")
	}
	b, err := templateFS.ReadFile("cidata.TEMPLATE.d/boot.Linux/20-rootless-base.sh")
	assert.NilError(t, err)
	_, step, ok := strings.Cut(strings.ReplaceAll(string(b), "\r\n", "\n"), "# Enable cgroup delegation")
	assert.Assert(t, ok, "cgroup delegation step missing")
	step, _, ok = strings.Cut(step, "\n# Set up sysctl\n")
	assert.Assert(t, ok, "cgroup delegation step unterminated")
	_, step, _ = strings.Cut(step, "\n")
	root := filepath.ToSlash(t.TempDir())
	step = strings.ReplaceAll(step, "/etc/systemd/system", root+"/etc/systemd/system")
	for boot, want := range []string{"systemctl daemon-reload\n", ""} {
		cmd := exec.Command(shell, "-c", "set -eu\nsystemctl() { echo \"systemctl $*\"; }\n"+step)
		out, err := cmd.CombinedOutput()
		assert.NilError(t, err, string(out))
		assert.Equal(t, string(out), want, "boot %d", boot+1)
		conf, err := os.ReadFile(filepath.Join(root, "etc/systemd/system/user@.service.d/lima.conf"))
		assert.NilError(t, err)
		assert.Equal(t, string(conf), "[Service]\nDelegate=yes\n")
	}
}
