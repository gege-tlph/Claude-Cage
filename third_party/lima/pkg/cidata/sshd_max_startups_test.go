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

// The boot script raises the limits systemd puts on SSH over VSOCK, once per
// boot, and only where they are the defaults.
func TestSSHDVsockLimits(t *testing.T) {
	shell, err := exec.LookPath("sh")
	if err != nil {
		t.Skip("sh unavailable")
	}
	b, err := templateFS.ReadFile("cidata.TEMPLATE.d/boot.Linux/12-sshd-max-startups.sh")
	assert.NilError(t, err)
	script := strings.NewReplacer("\r\n", "\n", " /etc/", " ./etc/", "=/etc/", "=./etc/", "=/run/", "=./run/").Replace(string(b))
	const generated = "run/systemd/generator/sshd-vsock.socket"
	for _, tt := range []struct {
		name, fragment, limits, want string
	}{
		{"defaults", generated, "PollLimitBurst=50\nMaxConnections=64", "[Socket]\nPollLimitBurst=256\nMaxConnections=128\n"},
		{"one changed", generated, "PollLimitBurst=50\nMaxConnections=200", "[Socket]\nPollLimitBurst=256\n"},
		{"both changed", generated, "PollLimitBurst=10\nMaxConnections=200", ""},
		{"no poll limit", generated, "MaxConnections=64", "[Socket]\nMaxConnections=128\n"},
		{"unit replaced", "etc/systemd/system/sshd-vsock.socket", "PollLimitBurst=50\nMaxConnections=64", ""},
		{"reached over TCP", "", "", ""},
	} {
		t.Run(tt.name, func(t *testing.T) {
			root := t.TempDir()
			assert.NilError(t, os.MkdirAll(filepath.Join(root, "etc/ssh/sshd_config.d"), 0o755))
			if tt.fragment != "" {
				assert.NilError(t, os.MkdirAll(filepath.Join(root, "run/systemd/generator"), 0o755))
				assert.NilError(t, os.WriteFile(filepath.Join(root, generated), nil, 0o644))
			}
			systemctl := `systemctl() {
	case "$1" in
	show) printf 'FragmentPath=./` + tt.fragment + `\n` + strings.ReplaceAll(tt.limits, "\n", `\n`) + `\n' ;;
	daemon-reload) echo reload >>reloads ;;
	*) return 1 ;;
	esac
}
`
			// The host may run the boot scripts again without a reboot.
			for range 2 {
				cmd := exec.Command(shell, "-c", systemctl+script)
				cmd.Dir = root
				out, err := cmd.CombinedOutput()
				assert.NilError(t, err, string(out))
			}
			conf, err := os.ReadFile(filepath.Join(root, "run/systemd/system/sshd-vsock.socket.d/00-connection-limits.conf"))
			reloads, _ := os.ReadFile(filepath.Join(root, "reloads"))
			if tt.want == "" {
				assert.Assert(t, os.IsNotExist(err), "limits written: %q", conf)
				assert.Equal(t, string(reloads), "")
				return
			}
			assert.NilError(t, err)
			assert.Equal(t, string(conf), tt.want)
			assert.Equal(t, string(reloads), "reload\n")
		})
	}
}
