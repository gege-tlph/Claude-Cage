package main

import (
	"strings"
	"testing"

	"github.com/Lee-xeo/Claude-Cage/internal/appupdate"
)

// Only a release with an installer for this computer goes on to be installed;
// another one is named with the page it is on.
func TestReportHostUpdate(t *testing.T) {
	for _, tc := range []struct {
		release     appupdate.State
		installable bool
		want        string
	}{
		{appupdate.State{Phase: "available", CurrentVersion: "0.3.3", LatestVersion: "0.3.4"}, true,
			"Cage lite 0.3.3 可升级到 0.3.4。\n"},
		{appupdate.State{Phase: "manual", CurrentVersion: "0.3.3", LatestVersion: "0.3.4", Message: "这个版本没有 Mac 安装包。"}, false,
			"Cage lite 0.3.3 有新版本 0.3.4。这个版本没有 Mac 安装包。\n发布页面：https://github.com/gege-tlph/Claude-Cage/releases\n"},
		{appupdate.State{Phase: "current", CurrentVersion: "0.3.4"}, false,
			"Cage lite 0.3.4 已是当前更新通道的最新版本。\n"},
	} {
		var out strings.Builder
		if installable := reportHostUpdate(&out, tc.release); installable != tc.installable || out.String() != tc.want {
			t.Errorf("%s: installable=%t %q", tc.release.Phase, installable, out.String())
		}
	}
}
