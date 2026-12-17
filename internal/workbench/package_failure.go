package workbench

import (
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"

	"github.com/Lee-xeo/Claude-Cage/internal/diagnostics"
	"github.com/Lee-xeo/Claude-Cage/internal/usererror"
)

const (
	aptFailureMarker  = "APT_FAILED "
	aptPartialMarker  = "APT_PARTIAL bytes="
	aptLockWaitMarker = "APT_LOCK_WAIT seconds="
	aptRetryMarker    = "APT_RETRY "
	aptTailLines      = 6
	aptTailLineBytes  = 200
	aptCommandBytes   = 300
	aptNotFoundNeedle = "unable to locate package"
)

// APT appends the endpoint it used as "[IP: address port]". Inside the guest
// that is the install proxy; Redact masks the address but not a bare port. The
// job log is already redacted, so the address may be the "[ip]" placeholder.
var aptEndpointNote = regexp.MustCompile(`\s*\[IP: (?:\[ip\]|[^\]])*\]`)

var aptMissingPackage = regexp.MustCompile(`(?i)unable to locate package ([a-z0-9][a-z0-9+.-]*)|package '?([a-z0-9][a-z0-9+.-]*)'? has no installation candidate`)

// aptHalfInstalled is APT refusing to run while a package an interrupted
// unpack left half installed cannot be reinstalled: neither its installed
// version nor a candidate can be downloaded (a local .deb such as
// code-server's, exit-during-update check K2 and Q3).
var aptHalfInstalled = regexp.MustCompile(`(?i)the package ([a-z0-9][a-z0-9+.:-]*) needs to be reinstalled, but i can't find an archive for it`)

const (
	halfInstalledReason = "软件包 {0} 上次安装被中途打断，停在半安装状态，软件源里也没有它的安装包"
	halfInstalledNext   = "请在“设置 › 关于”中点「更新环境工具」重试；仍失败时在设置中导出诊断包。不要手动删除 dpkg 的状态或锁文件。"
)

// halfInstalledPackage names the package of an aptHalfInstalled refusal.
func halfInstalledPackage(output string) (string, bool) {
	m := aptHalfInstalled.FindStringSubmatch(output)
	if m == nil {
		return "", false
	}
	return m[1], true
}

// After an interrupted unpack of chromium, its current version needs a
// chromium-common still at the installed old one: "chromium : Depends:
// chromium-common (= 156…) but 156…~old is to be installed", then "E: Unmet
// dependencies" (exit-during-update check K4). Other unmet dependencies
// (such as "but it is not going to be installed") get the plain reason.
var (
	aptUnmetDependency = regexp.MustCompile(`(?m)^\s*([a-z0-9][a-z0-9+.:-]*) : (?:Pre)?Depends: ([a-z0-9][a-z0-9+.:-]*) \([^)]*\) but \S+ is to be installed`)
	// The update's own refusal (cage_complete_interrupted_packages).
	aptFixRemoves = regexp.MustCompile(`APT_FIX_REMOVES ([a-z0-9][a-z0-9+.: -]*)`)
)

const (
	unmetDependencyReason = "软件包 {0} 依赖的 {1} 版本不符，上次安装被中途打断后依赖未补齐"
	unmetReason           = "环境中有软件包的依赖未能满足"
	fixRemovesReason      = "补齐被打断的安装需要删除软件包 {0}，已停止，没有删除任何软件包"
	fixRemovesNext        = "请在设置中导出诊断包；不要手动删除软件包或 dpkg 的状态文件。"
)

// interruptedInstallFailure explains an update or install that met packages
// an interrupted installation left unfinished, naming them.
func interruptedInstallFailure(output string) (reason, next string, ok bool) {
	if m := aptFixRemoves.FindStringSubmatch(output); m != nil {
		return strings.Replace(fixRemovesReason, "{0}", strings.TrimSpace(m[1]), 1), fixRemovesNext, true
	}
	if pkg, ok := halfInstalledPackage(output); ok {
		return strings.Replace(halfInstalledReason, "{0}", pkg, 1), halfInstalledNext, true
	}
	if !strings.Contains(strings.ToLower(output), "unmet dependencies") {
		return "", "", false
	}
	if m := aptUnmetDependency.FindStringSubmatch(output); m != nil {
		return strings.NewReplacer("{0}", m[1], "{1}", m[2]).Replace(unmetDependencyReason), halfInstalledNext, true
	}
	return unmetReason, halfInstalledNext, true
}

// aptEvidence is what the setup script reported about a failed apt-get call.
type aptEvidence struct {
	exit, command string
	packages      []string
	tail          []string
	// partialBytes is the size of unfinished downloads APT keeps for resuming.
	partialBytes int64
	// lockWaited is how many seconds the guest script waited in all for a
	// package lock another process held, when the command gave up on one
	// (APT_LOCK_WAIT); 0 when it did not wait or did not say.
	lockWaited int
}

// parseAPTFailure reads the last APT failure marker written by
// agent-vm.setup.sh, apt-bootstrap.sh or the desktop installers, together with
// the output lines before it. It returns nil
// when the log has no marker, so older guests keep the generic message.
func parseAPTFailure(log string) *aptEvidence {
	lines := strings.Split(strings.ReplaceAll(log, "\r", ""), "\n")
	// On a first boot the Debian dependency script runs under cloud-init, and
	// Lima relays its marker and APT output wrapped as logrus lines. Read what
	// the guest printed, so that stage is not reported as a bare exit status.
	for i, line := range lines {
		if guest, ok := cloudInitLine(strings.TrimSpace(line)); ok {
			lines[i] = guest
		}
	}
	at := -1
	payload := ""
	for i := len(lines) - 1; i >= 0; i-- {
		// Older setup scripts may still report the former marker.
		for _, marker := range []string{aptFailureMarker, "CAGE_APT_FAILED "} {
			if rest, ok := strings.CutPrefix(strings.TrimSpace(lines[i]), marker); ok {
				at, payload = i, rest
				break
			}
		}
		if at >= 0 {
			break
		}
	}
	if at < 0 {
		return nil
	}
	ev := &aptEvidence{}
	for _, field := range strings.SplitN(payload, " command=", 2) {
		if strings.HasPrefix(field, "exit=") {
			ev.exit = strings.TrimPrefix(field, "exit=")
		} else {
			ev.command = field
		}
	}
	for _, arg := range strings.Fields(ev.command) {
		if !strings.HasPrefix(arg, "-") && arg != "apt-get" && arg != "install" && arg != "update" && !strings.Contains(arg, "=") {
			ev.packages = append(ev.packages, arg)
		}
	}
	start := at - 1
	for start >= 0 && strings.TrimSpace(lines[start]) == "" {
		start--
	}
	// The installer reports kept downloads and the lock wait on the lines just
	// before the marker; an earlier report belongs to another APT call.
	for ; start >= 0; start-- {
		line := strings.TrimSpace(lines[start])
		if rest, ok := strings.CutPrefix(line, aptPartialMarker); ok {
			if n, err := strconv.ParseInt(rest, 10, 64); err == nil && n > 0 {
				ev.partialBytes = n
			}
			continue
		}
		if rest, ok := strings.CutPrefix(line, aptLockWaitMarker); ok {
			if n, err := strconv.Atoi(rest); err == nil && n > 0 {
				ev.lockWaited = n
			}
			continue
		}
		break
	}
	for i := start; i >= 0 && len(ev.tail) < aptTailLines; i-- {
		// apt-bootstrap.sh retried an interrupted download: only the last
		// attempt's output explains the failure, so a short final attempt
		// does not inherit the earlier download error.
		if strings.HasPrefix(strings.TrimSpace(lines[i]), aptRetryMarker) {
			break
		}
		if line := strings.TrimSpace(aptEndpointNote.ReplaceAllString(lines[i], "")); line != "" {
			ev.tail = append([]string{clip(line, aptTailLineBytes)}, ev.tail...)
		}
	}
	return ev
}

func clip(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return strings.ToValidUTF8(s[:n], "") + "…"
}

func aptPartialSize(n int64) string {
	if n < 1<<20 {
		return strconv.FormatInt(max((n+1023)/1024, 1), 10) + " KiB"
	}
	return fmt.Sprintf("%.1f MiB", float64(n)/(1<<20))
}

// PackageManagerBusyRecovery is Job.Recovery of an APT failure on a dpkg or
// APT lists lock that another package manager (a first-boot cloud-init or
// unattended-upgrades run) still held after the guest's bounded wait
// (cage_apt_get, apt-bootstrap.sh). Only that failure clears by itself, so
// an agent may submit the same operation again after a while.
const PackageManagerBusyRecovery = "package-manager-busy"

// errPackageManagerBusy joins a lock-busy failure's cause, so that the job
// records PackageManagerBusyRecovery.
var errPackageManagerBusy = &jobRecoveryError{Recovery: PackageManagerBusyRecovery, Err: errors.New("another package manager held the dpkg or APT lists lock")}

// A preceding wait message may remain in the tail after APT acquired the
// lock and failed for another reason. Only classify the final error.
func finalPackageLockError(lines []string) bool {
	for i := len(lines) - 1; i >= 0; i-- {
		line := strings.ToLower(strings.TrimSpace(lines[i]))
		if !strings.HasPrefix(line, "e:") && !strings.HasPrefix(line, "dpkg: error:") {
			continue
		}
		// APT appends this summary to both contention and permission errors.
		// Require the preceding specific lists-lock diagnostic, not a stale wait.
		if line == "e: unable to lock directory /var/lib/apt/lists/" {
			for j := i - 1; j >= 0; j-- {
				line = strings.ToLower(strings.TrimSpace(lines[j]))
				if strings.HasPrefix(line, "e:") {
					break
				}
			}
			if !strings.HasPrefix(line, "e: could not get lock /var/lib/apt/lists/lock") {
				return false
			}
		}
		return strings.Contains(line, "lock") && (strings.Contains(line, "held by process") || strings.Contains(line, "is another process using it") || strings.Contains(line, " lock was locked by ") || strings.Contains(line, "resource temporarily unavailable"))
	}
	return false
}

// Lock files that cannot be opened at all mean APT ran without root;
// waiting or retrying cannot change that.
func packageLockPermission(lower string) bool {
	return containsAny(lower, "could not open lock file", "are you root")
}

// APT names the holder as "It is held by process 812 (unattended-upgr)";
// dpkg as "locked by /usr/bin/unattended-upgrade process with pid 812" or
// "locked by another process with pid 812".
var (
	aptLockHolder  = regexp.MustCompile(`held by process (\d+) \(([^)]+)\)`)
	dpkgLockHolder = regexp.MustCompile(`locked by (\S+) process with pid (\d+)`)
)

// packageLockHolder names the process the last lock message reports.
func packageLockHolder(lines []string) (name, pid string) {
	for i := len(lines) - 1; i >= 0; i-- {
		if m := aptLockHolder.FindStringSubmatch(lines[i]); m != nil {
			return m[2], m[1]
		}
		if m := dpkgLockHolder.FindStringSubmatch(lines[i]); m != nil && m[1] != "another" {
			return m[1][strings.LastIndex(m[1], "/")+1:], m[2]
		}
	}
	return "", ""
}

// packageLockBusyReason: stage, when not empty, is the step that met the
// lock; waited is aptEvidence.lockWaited. A guest script that did not wait,
// or did not say, is not said to have waited.
func packageLockBusyReason(stage string, lines []string, waited int) string {
	name, pid := packageLockHolder(lines)
	if waited <= 0 {
		switch {
		case stage != "" && name != "":
			return "原因是" + stage + "时进程 " + name + "（进程号 " + pid + "）占着软件包锁"
		case stage != "":
			return "原因是" + stage + "时另一个软件包管理进程占着软件包锁"
		case name != "":
			return "原因是进程 " + name + "（进程号 " + pid + "）占着软件包锁"
		}
		return "原因是另一个软件包管理进程占着软件包锁"
	}
	wait := strconv.Itoa(waited)
	switch {
	case stage != "" && name != "":
		return "原因是" + stage + "时进程 " + name + "（进程号 " + pid + "）占着软件包锁，共等了 " + wait + " 秒"
	case stage != "":
		return "原因是" + stage + "时另一个软件包管理进程占着软件包锁，共等了 " + wait + " 秒"
	case name != "":
		return "原因是进程 " + name + "（进程号 " + pid + "）占着软件包锁，共等了 " + wait + " 秒"
	}
	return "原因是另一个软件包管理进程占着软件包锁，共等了 " + wait + " 秒"
}

const (
	packageLockBusyNext       = "等它结束后继续安装；锁文件和那个进程都没有动，不要手动删除锁文件"
	packageLockPermissionNext = "导出诊断包反馈；等待或重试都不能解决，不要手动修改锁文件"
)

// packageLockPermissionReason: stage as for packageLockBusyReason.
func packageLockPermissionReason(stage string) string {
	if stage != "" {
		return "原因是" + stage + "时 APT 没有取得 root 权限，打不开软件包锁文件"
	}
	return "原因是 APT 没有取得 root 权限，打不开软件包锁文件"
}

// packageInstallFailure explains a failed base package stage. Only fields the
// guest reported are shown, and everything passes through diagnostics.Redact so
// proxy addresses, credentials and paths never reach the interface.
func packageInstallFailure(action string, cause error, log string) error {
	ev := parseAPTFailure(log)
	if ev == nil {
		return nil
	}
	tail := strings.Join(ev.tail, "\n")
	detail := "command=" + clip(ev.command, aptCommandBytes) + " exit=" + ev.exit + " tail=" + strings.ReplaceAll(tail, "\n", " | ")
	if finalPackageLockError(ev.tail) {
		f := usererror.Fail(action, packageLockBusyReason("", ev.tail, ev.lockWaited), strings.ReplaceAll(packageLockBusyNext, "继续安装", "重试"), cause, usererror.ToolLog)
		diagnostics.Log("error", "package-install", diagnostics.Redact("reason="+f.Reason+" "+detail))
		return f.AlsoCause(errPackageManagerBusy)
	}
	if packageLockPermission(strings.ToLower(tail)) {
		f := usererror.Fail(action, packageLockPermissionReason(""), packageLockPermissionNext, cause, usererror.ToolDiagnostics, usererror.ToolLog)
		diagnostics.Log("error", "package-install", diagnostics.Redact("reason="+f.Reason+" "+detail))
		return f
	}
	reason := "APT 命令以退出码 " + ev.exit + " 结束，输出中没有可识别的原因"
	next := "请查看下方输出末尾；仍无法判断时，导出诊断包并附上这些信息。"
	lower := strings.ToLower(tail)
	matched := false
	if r, n, ok := interruptedInstallFailure(tail); ok {
		reason, next, matched = r, n, true
	}
	for _, rule := range []struct {
		patterns     []string
		reason, next string
	}{
		{[]string{"dpkg was interrupted"}, "上次中断的软件安装未能自动补完，环境的软件包管理器仍停在未完成状态", "请重试一次；仍失败时在设置中导出诊断包。不要手动删除 dpkg 的状态或锁文件。"},
		{[]string{"temporary failure resolving", "could not resolve", "name or service not known", "something wicked happened resolving", "no address associated with hostname"}, "APT 无法解析下载服务器域名", "请在网络与代理设置中检查所选节点和 DNS，再继续安装。"},
		{[]string{"unexpected eof while reading", "error reading from server"}, "APT 下载连接提前中断", "请检查所选代理并重试安装，已下载的部分可以继续使用。"},
		{[]string{"connection timed out", "timed out", "could not connect to", "unable to connect to", "connection failed", "connection refused"}, "APT 连接下载服务器失败或超时", "请检查所选代理是否可用，再继续安装。"},
		{[]string{"proxy authentication required", "407 proxy"}, "代理服务器拒绝了当前登录凭据", "请在网络与代理设置中更新代理账号或订阅，再应用节点。"},
		{[]string{aptNotFoundNeedle, "has no installation candidate"}, "软件源中找不到所需的软件包", "请确认软件源可访问且 apt update 已成功，再继续安装。"},
		{[]string{"no space left on device"}, "磁盘空间不足，无法继续写入", "请释放环境所在磁盘的空间后继续。"},
		// Any other fetch error (HTTP status, hash or size mismatch). Completed
		// packages stay in the guest's APT cache, and a retry still goes through
		// the selected proxy only.
		{[]string{"failed to fetch", "unable to fetch some archives"}, "APT 未能从软件源下载部分文件", "请检查软件源和所选代理后重试安装。"},
	} {
		if matched {
			break
		}
		for _, p := range rule.patterns {
			if strings.Contains(lower, p) {
				reason, next, matched = rule.reason, rule.next, true
				break
			}
		}
	}
	pkgs := strings.Join(ev.packages, " ")
	if m := aptMissingPackage.FindStringSubmatch(tail); m != nil {
		if pkg := m[1] + m[2]; pkg != "" {
			pkgs = pkg
		}
	}
	detail = "失败命令：" + clip(ev.command, aptCommandBytes)
	if pkgs != "" && strings.Contains(ev.command, "install") {
		detail += "；涉及软件包：" + clip(pkgs, aptCommandBytes)
	}
	if tail != "" {
		detail += "；错误输出末尾：" + strings.ReplaceAll(tail, "\n", " | ")
	}
	if ev.partialBytes > 0 {
		next += "APT 缓存中有 " + aptPartialSize(ev.partialBytes) + " 未完成的软件包。重新点击安装时，若软件源支持续传，APT 会尝试复用匹配的缓存。"
		detail += "；已保留未完成的下载 " + strconv.FormatInt(ev.partialBytes, 10) + " 字节"
	}
	diagnostics.Log("error", "package-install", "reason="+reason+" "+detail)
	return usererror.New(action, reason, diagnostics.Redact(detail)+"。"+next, cause)
}
