import test from "node:test";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { localizeBackendMessage } from "./backend-message.mjs";
import { formatMessage, setMessages } from "./message-catalog.mjs";
import { updateFailure, updateFailureLine } from "./update-failure.mjs";

test("update failures read as warnings with a retry", () => {
  const restored = updateFailure("更新失败，原因是 0.2.4 启动后 2 分钟内没有完成启动确认，已恢复 0.2.3。解决建议：重试更新。", "failed");
  assert.equal(restored.level, "warn");
  assert.deepEqual(restored.tools, ["retry-update", "diagnostics"]);
  const download = updateFailure("下载更新失败，原因是更新源返回 HTTP 503。解决建议：稍后重试更新。", "failed");
  assert.equal(download.level, "warn");
  const manual = updateFailure("无法自动更新，原因是当前程序未签名或签名无法验证。下一步：从发布页下载安装包，退出 Cage lite 后安装到原位置（配置、项目和环境磁盘会保留）。", "manual");
  assert.equal(manual.level, "info");
  assert.deepEqual(manual.tools, ["releases"]);
  const untrusted = updateFailure("无法自动更新，原因是这台电脑没有信任 Cage lite 的发布者证书。下一步：从发布页下载安装包，退出 Cage lite 后安装到原位置，安装时勾选“信任 Cage lite 发布者证书”（配置、项目和环境磁盘会保留）。", "manual");
  assert.equal(untrusted.reason, "原因是这台电脑没有信任 Cage lite 的发布者证书");
  assert.deepEqual(untrusted.tools, ["releases"]);
  assert.equal(updateFailure("更新未完成：原应用无法恢复。程序备份保留在 D:/backup", "failed"), null);
  const installed = updateFailure("更新失败，原因是已安装 0.4.0，不需要这次更新。解决建议：重新启动 Cage lite。", "failed");
  assert.equal(installed.reason, "原因是已安装 0.4.0，不需要这次更新");
  assert.deepEqual(installed.tools, [], "retrying finds the installed version again");
});

test("the first line stands alone", () => {
  assert.equal(updateFailureLine("下载更新失败，原因是更新源返回 HTTP 503。解决建议：稍后重试更新。"), "下载更新失败，原因是更新源返回 HTTP 503");
  assert.equal(updateFailureLine("更新已暂停，可稍后重试"), "更新已暂停，可稍后重试");
});

// As UpdateInstaller words the installer's recorded causes; the desktop
// tests (InstallerDiagnosticTests) check the same texts.
test("installer causes split into a card that reads in English", (t) => {
  const english = JSON.parse(readFileSync(new URL("./locales/en.json", import.meta.url), "utf8"));
  const localize = (source, ...values) => formatMessage(Object.hasOwn(english, source) ? english[source] : source, ...values);
  // Templates come from the current catalog.
  setMessages(english);
  t.after(() => setMessages({}));
  for (const [text, reason] of [
    ["更新失败，原因是 Windows 安装程序无法写入安装目录中的 resources\\cage.exe（错误码 5），仍在用 0.3.3。解决建议：检查这个文件的属性和权限，以及安全软件的拦截记录，再重试更新。",
      "the Windows installer can't write resources\\cage.exe in the installation folder (error 5), still using 0.3.3"],
    ["更新失败，原因是 Windows 安装程序无法写入安装目录中的程序文件（错误码 5），已恢复 0.3.3。解决建议：检查安装目录中程序文件的属性和权限，以及安全软件的拦截记录，再重试更新。",
      "the Windows installer can't write a program file in the installation folder (error 5), restored 0.3.3"],
    ["更新失败，原因是 Windows 安装程序以低完整性级别运行（4096），仍在用 0.3.3。解决建议：从发布页下载完整安装包，复制到桌面，在资源管理器里双击复制出来的那份。",
      "the Windows installer runs at a low integrity level (4096), still using 0.3.3"],
    // An installation that was interrupted (InstallationRecovery, UpdateRecovery).
    ["更新失败，原因是更新过程被中断，仍在用 0.3.4。解决建议：重试更新。", "the update was interrupted, still using 0.3.4"],
    ["更新失败，原因是上次中断的安装还没有恢复完。解决建议：退出 Cage lite，重启电脑后再打开，会自动恢复。", "the installation that was interrupted earlier isn't fully repaired yet"],
    ["更新失败，原因是 Windows 安装程序没有装完就退出了（退出码 2），安装目录还没有恢复完。解决建议：重启电脑后打开 Cage lite，会自动恢复。",
      "the Windows installer quit before finishing (exit code 2); the install folder isn't fully restored yet"],
    // Neither version is whole: only a new installation helps.
    ["更新失败，原因是 Windows 安装程序没有装完就退出了（退出码 2），安装目录里的程序文件不完整。解决建议：从发布页下载安装包，安装到原来的文件夹（配置、项目和环境磁盘会保留）。",
      "the Windows installer quit before finishing (exit code 2); the install folder has missing program files"],
    ["更新失败，原因是 Windows 安装程序 10 分钟内没有装完，安装目录里的程序文件不完整。解决建议：从发布页下载安装包，安装到原来的文件夹（配置、项目和环境磁盘会保留）。",
      "the Windows installer didn't finish within 10 minutes; the install folder has missing program files"],
    ["更新失败，原因是安装目录里的程序文件不完整。解决建议：从发布页下载安装包，安装到原来的文件夹（配置、项目和环境磁盘会保留）。", "the install folder has missing program files"],
  ]) {
    const failure = updateFailure(text, "failed");
    assert.deepEqual(failure.tools, ["retry-update", "diagnostics"]);
    assert.equal(localizeBackendMessage(failure.reason, localize), reason);
    assert.doesNotMatch(localizeBackendMessage(failure.next, localize), /\p{Script=Han}/u, failure.next);
  }
});
