package workbench

import (
	"encoding/json"
	"errors"
	"os"
	"strings"
	"testing"

	"github.com/Lee-xeo/Claude-Cage/internal/diagnostics"
	"github.com/Lee-xeo/Claude-Cage/internal/host"
)

func TestExecutionFailureNamesWindowsHypervisorPreflight(t *testing.T) {
	for _, line := range []string{host.HypervisorNotReady, host.HypervisorPlatformMissing} {
		output := "校验系统材料 696.8 / 696.8 MiB（100%）\nStarting agent-vm setup...\n" + line + "\n"
		message := executionFailure("准备 Ubuntu 22.04 镜像", errors.New("exit status 1"), output).Error()
		if !strings.Contains(message, "Windows 虚拟化尚未就绪") || !strings.Contains(message, "Windows Hypervisor Platform") || strings.Contains(message, "可识别") {
			t.Fatalf("%q -> %q", line, message)
		}
	}
}

func TestExecutionFailureNamesHypervisorLaunchType(t *testing.T) {
	for _, c := range []struct{ line, reason, next string }{
		{host.HypervisorLaunchOff + "\n" + host.HypervisorLaunchHint, "hypervisorlaunchtype 为 Off", "bcdedit /set hypervisorlaunchtype auto"},
		{host.HypervisorLaunchUnchecked + "\n" + host.HypervisorLaunchHint, "未能确认", "bcdedit /enum"},
	} {
		output := "Starting agent-vm setup...\n" + c.line + "\n检测结果：WHvGetCapability HRESULT 0x00000000，written=4，present=0\n"
		message := executionFailure("准备 Debian 13 镜像", errors.New("exit status 1"), output).Error()
		if !strings.Contains(message, c.reason) || !strings.Contains(message, c.next) || strings.Contains(message, "可识别") {
			t.Fatalf("%q -> %q", c.line, message)
		}
	}
}

func TestExecutionFailureNamesAPTResolverVariants(t *testing.T) {
	for _, line := range []string{
		"E: Failed to fetch http://deb.debian.org/debian/dists/trixie/InRelease  Something wicked happened resolving 'deb.debian.org:http' (-5 - No address associated with hostname)",
		"W: Unable to fetch: No address associated with hostname",
	} {
		message := executionFailure("准备 Debian 13 镜像", errors.New("exit status 1"), line).Error()
		if !strings.Contains(message, "域名解析失败") {
			t.Fatalf("%q -> %q", line, message)
		}
	}
}

func TestExecutionFailureNamesUnconfirmedStop(t *testing.T) {
	output := "Stopping VM 'claude-cage-downloads-1234'...\nError: VM 'claude-cage-downloads-1234' is still running, or Lima cannot say. See 'claude-cage list'.\n"
	message := executionFailure("停止环境", errors.New("exit status 1"), output).Error()
	if !strings.Contains(message, "无法确认环境已停止") || strings.Contains(message, "可识别") {
		t.Fatalf("%q", message)
	}
}

func TestExecutionFailureNamesUnmountablePath(t *testing.T) {
	output := "Error: project path contains whitespace, which Lima cannot mount:\n  C:/Users/Jae Young/.claude-cage-downloads\nRename the directory, then retry.\n"
	message := executionFailure("启动环境", errors.New("exit status 1"), output).Error()
	if !strings.Contains(message, "含有空格") || strings.Contains(message, "可识别") {
		t.Fatalf("%q", message)
	}
}

func TestExecutionFailureNamesInterruptedTLSHandshake(t *testing.T) {
	for _, line := range []string{
		"curl: (35) TLS connect error: error:0A000126:SSL routines::unexpected eof while reading",
		"curl: (35) OpenSSL SSL_connect: SSL_ERROR_SYSCALL in connection to downloads.claude.ai:443",
	} {
		output := "curl is already the newest version (8.14.1-2+deb13u7).\n正在验证 Anthropic 安装源…\n" + line + "\n"
		message := executionFailure("安装或更新环境软件", errors.New("exit status 35"), output).Error()
		if !strings.Contains(message, "TLS") || !strings.Contains(message, "TLS 1.2") || strings.Contains(message, "可识别") {
			t.Fatalf("%q -> %q", line, message)
		}
	}
}

func TestExecutionFailureNamesInterruptedPackageInstallation(t *testing.T) {
	output := "Debian mirror unavailable; using the next source: [url]\nE: dpkg was interrupted, you must manually run 'sudo dpkg --configure -a' to correct the problem.\n"
	message := executionFailure("启动环境", errors.New("exit status 100"), output).Error()
	if !strings.Contains(message, "上次中断的软件安装未能自动补完") || strings.Contains(message, "可识别") {
		t.Fatalf("%q", message)
	}
}

// A VM killed while dpkg unpacked code-server left it half installed; every
// later 更新环境工具 then ended 「程序提前结束（退出码 1），未返回可识别的原因」
// (exit-during-update check K2 and Q3). The text names the package and the
// retry, and has English through the catalog's template.
func TestExecutionFailureNamesHalfInstalledPackage(t *testing.T) {
	output := "Reading package lists...\nE: The package code-server needs to be reinstalled, but I can't find an archive for it.\n" +
		"安装或更新环境软件失败：程序提前结束（退出码 100），未返回可识别的原因。打开“操作日志”查看最后的错误；仍无法判断时，在设置中导出诊断包，并附上出错时正在执行的操作。\n"
	message := executionFailure("执行环境操作", errors.New("exit status 1"), output).Error()
	want := "执行环境操作失败：软件包 code-server 上次安装被中途打断，停在半安装状态，软件源里也没有它的安装包。请在“设置 › 关于”中点「更新环境工具」重试；"
	if !strings.HasPrefix(message, want) || strings.Contains(message, "可识别") {
		t.Fatalf("%q", message)
	}
	data, err := os.ReadFile("../../ui/src/locales/en.json")
	if err != nil {
		t.Fatal(err)
	}
	var english map[string]string
	if err := json.Unmarshal(data, &english); err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{halfInstalledReason, halfInstalledNext, unmetDependencyReason, unmetReason, fixRemovesReason, fixRemovesNext,
		"原因是{0}时，软件包 {1} 停在上次被打断的半安装状态，软件源里没有它的安装包", "继续安装，不要手动删除 dpkg 的状态文件"} {
		if english[key] == "" {
			t.Errorf("no English for %q", key)
		}
	}
}

// A VM killed while dpkg unpacked chromium left it half installed with
// chromium-common still at the old version; the next update stopped at
// "Unmet dependencies" and the failure read 「程序提前结束（退出码 100），未返回
// 可识别的原因」 (exit-during-update check K4). The text names the packages;
// a completion the update refused because it would remove a package says so.
func TestExecutionFailureNamesUnfinishedDependencies(t *testing.T) {
	const ended = "安装或更新环境软件失败：程序提前结束（退出码 100），未返回可识别的原因。\n"
	for _, tc := range []struct{ name, output, want string }{
		{"version left behind", "Reading state information...\nYou might want to run 'apt --fix-broken install' to correct these.\n" +
			"The following packages have unmet dependencies:\n chromium : Depends: chromium-common (= 156.0.8078.149-1~deb13u1) but 156.0.8078.149-1~deb13u1~old is to be installed\n" +
			"E: Unmet dependencies. Try 'apt --fix-broken install' with no packages (or specify a solution).\n",
			"执行环境操作失败：软件包 chromium 依赖的 chromium-common 版本不符，上次安装被中途打断后依赖未补齐。请在“设置 › 关于”中点「更新环境工具」重试；"},
		{"another unmet dependency", "The following packages have unmet dependencies:\n git : Depends: git-man (> 1:2.47) but it is not going to be installed\nE: Unmet dependencies. Try 'apt --fix-broken install' with no packages (or specify a solution).\n",
			"执行环境操作失败：环境中有软件包的依赖未能满足。请在“设置 › 关于”中点「更新环境工具」重试；"},
		{"completion would remove", "Completing packages an interrupted installation left unfinished.\nAPT_FIX_REMOVES chromium chromium-l10n\n",
			"执行环境操作失败：补齐被打断的安装需要删除软件包 chromium chromium-l10n，已停止，没有删除任何软件包。请在设置中导出诊断包；"},
	} {
		message := executionFailure("执行环境操作", errors.New("exit status 1"), tc.output+ended).Error()
		if !strings.HasPrefix(message, tc.want) || strings.Contains(message, "可识别") {
			t.Errorf("%s: %q", tc.name, message)
		}
	}
}

// On Windows a missing QEMU is the bundled one, which the installer restores,
// also when the prerequisite check prints the line Linux shares (#891).
func TestExecutionFailureNamesMissingQEMU(t *testing.T) {
	for _, line := range []string{
		`level=fatal msg="exec: \"qemu-img\": executable file not found in %PATH%"`,
		"Error: Lima needs 'qemu-system-x86_64' on PATH (not found).\n  Install QEMU with: winget install -e --id SoftwareFreedomConservancy.QEMU",
	} {
		message := executionFailureOn("windows", "准备 Debian 13 镜像", errors.New("exit status 1"), line).Error()
		if !strings.Contains(message, "QEMU 组件") || !strings.Contains(message, "发布页") || strings.Contains(message, "软件包管理器") {
			t.Errorf("%q -> %q", line, message)
		}
	}
}

// Linux prerequisites get Linux next steps, never the Windows installer's
// PATHEXT hint (#891). The lines are what host.LinuxPrereqs prints.
func TestExecutionFailureNamesLinuxPrerequisites(t *testing.T) {
	for line, want := range map[string]string{
		"Error: " + host.QEMUMissing + "'qemu-system-x86_64' on PATH (not found).\n  Install with: sudo apt install qemu-system-x86": "软件包管理器安装 QEMU",
		"Error: " + host.QEMUMissing + "'qemu-img' on PATH (not found).":                                                             "软件包管理器安装 QEMU",
		"Error: " + host.KVMMissing + " (KVM unavailable).":                                                                          "/dev/kvm 不存在",
		"Error: " + host.KVMAccessDenied + ".":                                                                                       "/dev/kvm 的权限",
	} {
		message := executionFailureOn("linux", "准备 Debian 13 镜像", errors.New("exit status 1"), line).Error()
		if !strings.Contains(message, want) || strings.Contains(message, "PATHEXT") {
			t.Errorf("%q -> %q", line, message)
		}
	}
}

func TestExecutionFailureNamesUnreadableFirmware(t *testing.T) {
	output := `level=fatal msg="packaged firmware \"C:\Program Files\Cage lite\qemu\share\edk2-x86_64-code.fd\" must be a readable, non-empty regular file"`
	message := executionFailure("准备 Debian 13 镜像", errors.New("exit status 1"), output).Error()
	if message != "准备 Debian 13 镜像失败：随包的 UEFI 固件文件损坏或无法读取。请从发布页下载安装包，安装到原位置。" {
		t.Fatalf("%q", message)
	}
}

func TestExecutionFailureNamesLimaHomeConflict(t *testing.T) {
	rawSamples := []string{
		`Error: could not query Lima: agent-vm's Lima home C:\Users\alice\.claude-cage\state\lima is also your own Lima's home: set AGENT_VM_LIMA_HOME to a folder for agent-vm alone`,
		`agent-vm's Lima home /Users/alice/.claude-cage/state/lima is also your own Lima's home: set AGENT_VM_LIMA_HOME to a folder for agent-vm alone`,
		`agent-vm's Lima home /home/alice/.claude-cage/state/lima is also your own Lima's home: set AGENT_VM_LIMA_HOME to a folder for agent-vm alone`,
		`agent-vm's Lima home /data/.claude-cage/state/lima is also your own Lima's home: set AGENT_VM_LIMA_HOME to a folder for agent-vm alone`,
	}
	for _, raw := range rawSamples {
		for _, output := range []string{raw, diagnostics.Redact(raw)} {
			for _, action := range []string{"停止环境", "启动环境"} {
				message := executionFailure(action, errors.New("exit status 1"), output).Error()
				if !strings.Contains(message, "LIMA_HOME") || !strings.Contains(message, "官方安装包") || strings.Contains(message, "可识别") {
					t.Fatalf("%s %q -> %q", action, output, message)
				}
			}
		}
	}
}

// #913: a deep configuration path makes Lima refuse the base VM. The summary
// names the path length, also when redaction cut the line after the path.
func TestExecutionFailureNamesTooLongLimaPath(t *testing.T) {
	for _, output := range []string{
		"Creating base VM...\nError: instance name `base-building` too long: `C:\\Users\\a\\deep\\state\\lima\\base-building\\ssh.sock.1234567890123456` must be less than UNIX_PATH_MAX=108 characters, but is 130\nError: Failed to create base VM. Full log: C:\\x\\setup.log\n",
		"Creating base VM...\nError: instance name `base-building` too long: `[home path]\nError: Failed to create base VM. Full log: [home path]\n",
		"Error: could not clone the base template into 'p':\nVM name too long: its sockets in C:/x would need 120 characters, at most 107\n",
	} {
		message := executionFailure("安装环境", errors.New("exit status 1"), output).Error()
		if !strings.Contains(message, "路径太长") || strings.Contains(message, "可识别") {
			t.Fatalf("%q: %q", output, message)
		}
	}
}

// #1569: a refused signing key names the download and the next step, and an
// unrelated curl 403 is not taken for a Desktop install problem.
func TestDesktopSigningKeyDenied(t *testing.T) {
	for _, line := range []string{
		"curl: (22) The requested URL returned error: 403",
		"curl: (56) The requested URL returned error: 403",
	} {
		message := executionFailure("安装或更新环境软件", errors.New("exit status 22"), "正在验证 Anthropic 安装源…\n"+line).Error()
		for _, want := range []string{"签名密钥", "downloads.claude.ai", "HTTP 403", "节点"} {
			if !strings.Contains(message, want) {
				t.Fatalf("missing %s: %s", want, message)
			}
		}
		if message := executionFailure("安装或更新环境软件", errors.New("exit status 22"), line).Error(); strings.Contains(message, "签名密钥") {
			t.Fatal(message)
		}
	}
}
