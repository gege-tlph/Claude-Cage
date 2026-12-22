import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import test from "node:test";
import { localizeBackendMessage } from "./backend-message.mjs";
import { setMessages, translate } from "./message-catalog.mjs";

const english = JSON.parse(readFileSync(new URL("./locales/en.json", import.meta.url), "utf8"));

test("catalog keys with placeholders translate backend text built from them", () => {
  setMessages(english);
  try {
    // fmt.Errorf("传递文件失败：%w", err) with a known nested message.
    assert.equal(localizeBackendMessage("传递文件失败：上传窗口已关闭，请重新选择文件", translate),
      "Couldn't transfer files: The upload window closed. Choose the files again");
    // Values that are not Chinese are kept as they are.
    assert.equal(localizeBackendMessage("Windows IPv4 路由查询超时；Cage lite 外网保持关闭: context deadline exceeded", translate),
      "The Windows IPv4 route query timed out; Cage lite internet access stays closed: context deadline exceeded");
    // A whole-message template wins over the broader "设置已保存，…" rule.
    assert.equal(localizeBackendMessage("设置已保存，环境已启动。外网仍关闭，修复以下问题后可重新检测：检测会话已失效，请重新检测", translate),
      "Settings saved and the environment started. Internet access is still closed; fix the following, then check again: The check session expired. Check again");
    // The safety summary: title, state, evidence and next step are each translated.
    assert.equal(localizeBackendMessage("联网检查未通过：代理连接（未通过）。没有取得检测结果。请稍后重新检测。外网保持关闭。", translate),
      "Network check failed: Proxy connection (Failed). No check result. Check again later. Internet access stays closed.");
  } finally {
    setMessages({});
  }
});

test("an old host agent's close reason keeps the restart hint and the reason translated", () => {
  setMessages(english);
  try {
    // GateClient.CloseObserved on a controller without observed closes.
    assert.equal(localizeBackendMessage("请重启环境加载新版网络组件。内置代理未就绪", translate),
      "Restart the environment to load the new network components. The built-in proxy isn't ready");
    assert.equal(localizeBackendMessage("请重启环境加载新版网络组件。运行监测未能续期，请重新检测", translate),
      "Restart the environment to load the new network components. Run monitoring couldn't be renewed. Check again");
    assert.equal(localizeBackendMessage("请重启环境加载新版网络组件。读取代理出口失败：等待响应超时。请重新检测。", translate),
      "Restart the environment to load the new network components. Read the proxy exit failed: Timed out waiting for a response. Check again.");
  } finally {
    setMessages({});
  }
});

test("known sentences joined at run time are translated one by one", () => {
  setMessages(english);
  try {
    assert.equal(localizeBackendMessage("请检查网络与代理，再重新检测。外网保持关闭。", translate),
      "Check the network and proxy, then check again. Internet access stays closed.");
    // A template that would leave a Chinese value yields to the known lead.
    assert.equal(localizeBackendMessage("操作失败：dial tcp 1.2.3.4: refused", translate), "Operation failed: dial tcp 1.2.3.4: refused");
    assert.equal(localizeBackendMessage("诊断包导出失败：disk full", translate), "Diagnostics export failed: disk full");
    // A reason and the help after it, the help a catalog entry with "；".
    assert.equal(localizeBackendMessage("程序提前结束（退出码 1），未返回可识别的原因。打开“操作日志”查看最后的错误；仍无法判断时，在设置中导出诊断包，并附上出错时正在执行的操作。", translate),
      "The program ended early (exit code 1) without a recognizable reason. Open the operation log to see the last error. If that doesn't explain it, export a diagnostics bundle in Settings and describe what you were doing.");
    assert.equal(localizeBackendMessage("目标服务没有接受连接。请确认环境及所选代理已启动；文件传递时请重新打开接收文件的应用，再重试。", translate),
      "The target service didn't accept the connection. Make sure the environment and the selected proxy are running. When sending files, reopen the receiving app and retry.");
    // An unknown sentence keeps the whole message as it was.
    assert.equal(localizeBackendMessage("外网保持关闭。这是一句没有翻译的话。", translate), "外网保持关闭。这是一句没有翻译的话。");
  } finally {
    setMessages({});
  }
});

test("without an English catalog the Chinese text is kept", () => {
  setMessages({});
  const message = "传递文件失败：上传窗口已关闭，请重新选择文件";
  assert.equal(localizeBackendMessage(message, translate), message);
});

// A host download that failed through the system proxy and directly names
// the proxy; the direct failure inside is translated in turn.
test("English names the system proxy when a host subscription download failed both ways", () => {
  setMessages(english);
  try {
    for (const [zh, en] of [
      ["原因是经本机系统代理 127.0.0.1:7890 和直连都下载不了订阅（直连：连接在返回完整结果前中断）",
        "the subscription couldn't be downloaded through this computer's system proxy 127.0.0.1:7890 or directly (direct: The connection dropped before returning a complete result)"],
      ["原因是经本机系统代理 127.0.0.1:7890 和直连都下载不了订阅（直连：原因未识别），仍在用上次的 5 个节点",
        "the subscription couldn't be downloaded through this computer's system proxy 127.0.0.1:7890 or directly (direct: cause not recognized), still using the last 5 nodes"],
      ["检查本机代理软件后重试", "Check the proxy app on this computer, then retry"],
    ]) {
      assert.equal(localizeBackendMessage(zh, translate), en);
    }
  } finally {
    setMessages({});
  }
});

// The Windows update helper names the step its preparation stopped at.
test("English names the step a Windows update preparation stopped at", () => {
  setMessages(english);
  try {
    for (const [zh, en] of [
      ["原因是无法验证当前安装，仍在用 0.3.2", "the current installation can't be verified, still using 0.3.2"],
      ["原因是更新安装包没有通过校验，仍在用 0.3.2", "the update package failed verification, still using 0.3.2"],
      ["重试更新，会重新下载安装包", "Retry the update; the package is downloaded again"],
      ["原因是无法确认发起更新的进程，仍在用 0.3.2", "the process that started the update can't be confirmed, still using 0.3.2"],
      ["原因是无法备份当前应用，仍在用 0.3.2", "the current app can't be backed up, still using 0.3.2"],
    ]) {
      assert.equal(localizeBackendMessage(zh, translate), en);
    }
  } finally {
    setMessages({});
  }
});

// internal/appupdate skippedMessage, shown after the newer version's number.
test("English says why a newer release isn't offered here", () => {
  setMessages(english);
  try {
    for (const [zh, en] of [
      ["这个版本没有 Mac 安装包。", "This version has no Mac installer."],
      ["这个版本没有 Apple Silicon Mac 安装包。", "This version has no Apple Silicon Mac installer."],
      ["无法自动更新，原因是这个版本的安装包信息不完整或有误。", "Can't update automatically, this version's installer information is incomplete or wrong."],
    ]) {
      assert.equal(localizeBackendMessage(zh, translate), en);
    }
  } finally {
    setMessages({});
  }
});

test("an allocation failure lists each account's reason in English", () => {
  setMessages(english);
  try {
    assert.equal(localizeBackendMessage("分配 Claude 账号失败，原因是 #01 需要登录；#02 工作号 登录身份已改变；#03 未参与分配；另有 1 个账号不可用。解决建议：在账号面板为 #01 授权 Code。", translate),
      "Couldn't assign a Claude account: #01 needs to sign in; #02 工作号's sign-in identity changed; #03 isn't in rotation; 1 more unavailable. Suggestion: authorize Code for #01 in the accounts panel.");
    assert.equal(localizeBackendMessage("分配 Claude 账号失败，原因是 #01 额度用完，12-01 09:30 重置。解决建议：等待额度重置，或在账号面板添加账号。", translate),
      "Couldn't assign a Claude account: #01 is out of quota until 12-01 09:30. Suggestion: wait for the quota to reset, or add an account in the accounts panel.");
  } finally {
    setMessages({});
  }
});

// A job's error is the failure's joined text where a page shows it without
// the failure card (换机 page, disk cleanup): each part reads in English, the
// default language keeps it as it is.
test("a three-part failure joined into text is translated part by part", () => {
  setMessages(english);
  try {
    // usererror.Fail(action, reason, next, …), and rebuildArchiveKept(…,
    // reason, next, …) for 彻底换新机; a reason built at run time ends with the
    // archive's ID.
    const parts = String.raw`"(原因是[^"]+)"(\s*\+\s*[\w.]+)?,\s*"([^"]+)"`;
    const calls = new RegExp(String.raw`(?:usererror\.Fail\(\s*"([^"]+)",|rebuildArchiveKept\([^"]*?)\s*` + parts, "g");
    const joined = [];
    for (const name of ["device_reset.go", "guest_disk_recovery.go"]) {
      const text = readFileSync(new URL(`../../internal/workbench/${name}`, import.meta.url), "utf8");
      for (const [, action = "彻底换新机", reason, id, next] of text.matchAll(calls)) {
        joined.push(`${action}失败，${reason}${id ? "0123456789abcdef" : ""}。解决建议：${next}。`);
      }
    }
    assert.ok(joined.length >= 12, `found only ${joined.length} failures`);
    for (const text of joined) {
      const english = localizeBackendMessage(text, translate);
      assert.doesNotMatch(english, /\p{Script=Han}/u, `untranslated: ${text} -> ${english}`);
      assert.match(english, /\. (Suggestion): .+\.$/u, english);
      assert.equal(localizeBackendMessage(text, (source) => source), text);
    }
    assert.equal(
      localizeBackendMessage("快速换机失败，原因是环境内重置未完成。解决建议：重启环境后核对恢复批次。", translate),
      "Quick switch failed, the reset inside the environment didn't finish. Suggestion: Restart the environment, then check the recovery batch.",
    );
    assert.equal(
      localizeBackendMessage("启动环境失败，卡在启动浏览器，原因未识别（最后一条错误：exit status 1）。解决建议：导出诊断包后重试。", translate),
      "Start environment failed, stuck at Start browser, cause not recognized (last error: exit status 1). Suggestion: Export a diagnostics bundle, then try again.",
    );
  } finally {
    setMessages({});
  }
});

// 21a6832a (#1395): the start's memory check, also shown on the resources page.
test("a start's memory check names both Windows figures in English", () => {
  setMessages(english);
  try {
    assert.equal(localizeBackendMessage("Windows 系统提交余量不足 3 GiB（可用物理内存 17.8 GiB，系统提交余量 2.0 GiB）", translate),
      "Windows has less than 3 GiB of commit headroom (available physical memory 17.8 GiB, commit headroom 2.0 GiB)");
    assert.equal(localizeBackendMessage("启动环境失败，原因是 Windows 系统提交余量不足（需要 3 GiB，剩余 2.0 GiB）。解决建议：关闭其他程序，或把 Windows 分页文件设为系统管理的大小。", translate).match(/\p{Script=Han}/u), null);
  } finally {
    setMessages({});
  }
});
