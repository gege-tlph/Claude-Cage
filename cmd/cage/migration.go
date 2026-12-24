package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/Lee-xeo/Claude-Cage/internal/cage"
	"github.com/Lee-xeo/Claude-Cage/internal/containerenv"
	"github.com/Lee-xeo/Claude-Cage/internal/guestprofile"
	"github.com/Lee-xeo/Claude-Cage/internal/usererror"
	"github.com/Lee-xeo/Claude-Cage/internal/vm"
)

// What the environment-import plugin asks this program about a move to
// another computer. `cage info --migration` reads the running environment's
// device; it starts and changes nothing.
const exportDeviceAction = "导出设备信息"

func migrationRequested(args []string) bool {
	return slices.Equal(args, []string{"info", "--migration"})
}

func migrationCapabilitiesRequested(args []string) bool {
	return slices.Equal(args, []string{"info", "--migration-capabilities"})
}

// writeMigrationCapabilities: the device can be exported and imported. The
// plugin offers a whole-disk backup and restore only when they are named here.
func writeMigrationCapabilities(profile string, out io.Writer) error {
	if containerenv.Configured(profile) {
		return usererror.Fail(exportDeviceAction, "原因是容器环境没有虚拟机的设备信息", "在虚拟机环境所在的电脑上操作", nil)
	}
	_, err := fmt.Fprintln(out, `{"migration":1}`)
	return err
}

type deviceSource interface {
	CurrentIdentity(context.Context, string) (vm.IdentityInfo, error)
	Shell(context.Context, string, vm.ShellOpts) (int, error)
}

// deviceSnapshot is all that leaves this computer: public device values, not
// the configuration or the whole profile, which hold the proxy, the account
// names and paths.
type deviceSnapshot struct {
	Migration     guestprofile.Migration `json:"migration"`
	Width         int                    `json:"width"`
	Height        int                    `json:"height"`
	BrowserWidth  int                    `json:"browserWidth"`
	BrowserHeight int                    `json:"browserHeight"`
	WebGL         string                 `json:"webgl"`
	Canvas        string                 `json:"canvas"`
	Country       string                 `json:"country"`
	Timezone      string                 `json:"timezone"`
}

func writeDeviceSnapshot(ctx context.Context, source deviceSource, name string, cfg cage.Config, out io.Writer) error {
	// The plugin waits 15 seconds.
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	p := cfg.GuestProfile
	if p == nil {
		return usererror.Fail(exportDeviceAction, "原因是此环境没有设备配置", "用「彻底换新机」重建环境后重试", nil)
	}
	info, err := source.CurrentIdentity(ctx, name)
	if err != nil {
		return usererror.Fail(exportDeviceAction, "原因是没有读到环境的虚拟机身份", "启动环境后重试", err)
	}
	if info.Identity == nil {
		return usererror.Fail(exportDeviceAction, "原因是此环境没有虚拟机身份", "用「快速换机」换新标识后重试", nil)
	}
	var machineID strings.Builder
	code, err := source.Shell(ctx, name, vm.ShellOpts{Args: []string{"cat", "/etc/machine-id"}, Stdin: strings.NewReader(""), Stdout: &machineID, Stderr: io.Discard})
	if err == nil && code != 0 {
		err = fmt.Errorf("reading the machine-id returned %d", code)
	}
	if err != nil {
		return usererror.Fail(exportDeviceAction, "原因是没有读到环境的系统标识", "启动环境后重试", err)
	}
	device := guestprofile.Migration{Hardware: *info.Identity, MachineID: strings.TrimSpace(machineID.String())}
	if err := device.Validate(); err != nil {
		return usererror.Fail(exportDeviceAction, "原因是环境的设备信息无效", "用「快速换机」换新标识后重试", err)
	}
	return json.NewEncoder(out).Encode(deviceSnapshot{
		Migration: device, Width: p.DisplayWidth, Height: p.DisplayHeight,
		BrowserWidth: p.BrowserWidth, BrowserHeight: p.BrowserHeight, WebGL: p.WebGL, Canvas: p.Canvas,
		Country: cfg.ExitPolicy.CountryCode, Timezone: cfg.Timezone,
	})
}

func exportDevice(profile, state string, cfg cage.Config, out io.Writer) error {
	lima, err := vm.NewLima(os.Getenv("AGENT_VM_LIMA_HOME"), state)
	if err != nil {
		return err
	}
	return writeDeviceSnapshot(context.Background(), lima, cage.InstanceName(profile, cage.EnvironmentDir(profile)), cfg, out)
}
