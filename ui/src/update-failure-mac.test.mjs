import test from "node:test";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { localizeBackendMessage } from "./backend-message.mjs";
import { setMessages, translate } from "./message-catalog.mjs";
import { updateFailure } from "./update-failure.mjs";

const english = JSON.parse(readFileSync(new URL("./locales/en.json", import.meta.url), "utf8"));
const han = /\p{Script=Han}/u;

// The string literals of a Swift file outside comments, each with the code
// before it on its line, a value in place of every interpolation.
function literals(source) {
  const found = [];
  let line = 0;
  for (let i = 0; i < source.length; i++) {
    if (source[i] === "\n") line = i + 1;
    if (source.startsWith("//", i)) { i = source.indexOf("\n", i) - 1; continue; }
    if (source[i] !== '"') continue;
    const start = i;
    let text = "";
    for (i++; source[i] !== '"'; i++) {
      if (source[i] !== "\\") { text += source[i]; continue; }
      if (source[++i] !== "(") { text += source[i]; continue; }
      let depth = 1;
      while (depth) { i++; depth += source[i] === "(" ? 1 : source[i] === ")" ? -1 : 0; }
      text += "0.3.5";
    }
    found.push({ text, before: source.slice(line, start), start, end: i + 1 });
  }
  return found;
}

// What a literal is: the reason or the next step of a failed update
// (CageUpdateError), a text of the native catalog, or a whole message.
function role({ before }) {
  if (/next: (?:[^"]*\? )?$|let next = [^"]*$|static let \w+ = $/.test(before)) return "next";
  if (/(?:CageUpdateError\((?:error, during: )?|during \w+: String = |step\(|let reason = )(?:\w+ \? )?$/.test(before)) return "reason";
  if (/CageLanguage\.(?:text|format)\($/.test(before)) return "native";
  return "message";
}

function texts() {
  const all = { reason: new Set(), next: new Set(), message: new Set(), native: new Set() };
  for (const name of ["Updates.swift", "UpdateInstaller.swift"]) {
    const source = readFileSync(new URL(`../../desktop/${name}`, import.meta.url), "utf8");
    let last = null;
    for (const literal of literals(source)) {
      // The other branch of a choice is what the first one is.
      const same = last && /^\s*(?::|\} \?\?)\s*$/.test(source.slice(last.end, literal.start));
      literal.role = same ? last.role : role(literal);
      last = literal;
      if (han.test(literal.text)) all[literal.role].add(literal.text);
    }
  }
  return all;
}

// Pieces of updateFailure itself, the endings it looks for, a version that is
// not one, and what only a canceled verification sees.
const pieces = new Set(["更新失败，原因是", "（最后一条错误：0.3.5）", "。解决建议：", "，", "仍在用 ", "已恢复 ", "仍在用 0.3.5", "自动恢复未完成",
  "不需要这次更新", "环境仍在运行", "开发版本", "当前原因：", "无法确认环境"]);

// As CageUpdateError.updateFailure puts them together.
const joined = (reason, state, next) =>
  `更新失败，原因是${/^[0-9A-Za-z]/.test(reason) ? " " : ""}${reason}${state && `，${state}`}。解决建议：${next}。`;

test("every failure of the Mac updater splits into a card and reads in English", (t) => {
  setMessages(english);
  t.after(() => setMessages({}));
  const { reason: reasons, next: nexts, message: messages } = texts();
  reasons.delete("更新验证已取消");
  assert.ok(reasons.size >= 40 && nexts.size >= 15 && messages.size >= 10,
    `found only ${reasons.size} reasons, ${nexts.size} next steps and ${messages.size} messages`);
  const check = (reason, state, next) => {
    const text = joined(reason, state, next);
    const failure = updateFailure(text, "failed");
    assert.ok(failure, `not a card: ${text}`);
    assert.equal(failure.lead, "更新失败");
    assert.equal(failure.reason, text.slice("更新失败，".length, text.indexOf("。")), text);
    assert.equal(failure.next, next, text);
    assert.equal(failure.level, "warn");
    for (const part of [failure.lead, failure.reason, failure.next, text]) {
      const read = localizeBackendMessage(part, translate);
      assert.doesNotMatch(read, /[\p{Script=Han}。：]/u, `untranslated: ${part} -> ${read}`);
    }
  };
  for (const reason of reasons)
    for (const state of ["仍在用 0.3.4", "已恢复 0.3.4", "自动恢复未完成", ""]) check(reason, state, "重试更新");
  for (const next of nexts) check("更新任务无效", "仍在用 0.3.4", next);
  for (const message of messages) {
    if (pieces.has(message)) continue;
    assert.doesNotMatch(localizeBackendMessage(message, translate), han, `untranslated: ${message}`);
  }
});

test("a whole update failure reads as its parts do", (t) => {
  setMessages(english);
  t.after(() => setMessages({}));
  for (const [text, read] of [
    ["更新失败，原因是安装程序准备失败，仍在用 0.3.4。解决建议：重试更新。",
      "Update failed, preparing the installer failed, still using 0.3.4. Suggestion: Retry update."],
    ["更新失败，原因是无法替换当前应用，已恢复 0.3.4（最后一条错误：Operation not permitted）。解决建议：从发布页下载安装包，替换当前应用。",
      "Update failed, the current app can't be replaced, restored 0.3.4 (last error: Operation not permitted). Suggestion: Download the installer from the release page and replace this app."],
  ]) assert.equal(localizeBackendMessage(text, translate), read);
});

// CageUpdateFiles.refusal takes the condition out of the backend's answer.
test("what keeps the backend from an update reads in English", (t) => {
  setMessages(english);
  t.after(() => setMessages({}));
  const source = readFileSync(new URL("../../internal/workbench/control_lifecycle.go", import.meta.url), "utf8");
  const conditions = [...source.matchAll(/^\thandoff\w+\s+= "([^"]+)。"$/gm), ...source.matchAll(/http\.Error\(w, "(代理尚未停止[^"]+)。"/g)].map((match) => match[1]);
  assert.equal(conditions.length, 9);
  for (const condition of conditions) {
    const failure = updateFailure(`更新失败，原因是${condition}，仍在用 0.3.4。解决建议：稍后重试更新。`, "failed");
    for (const part of [failure.reason, failure.next]) assert.doesNotMatch(localizeBackendMessage(part, translate), /[\p{Script=Han}。：]/u, part);
  }
});

test("a failure that a retry cannot help leads to the release page", () => {
  const tools = (next) => updateFailure(`更新失败，原因是无法替换当前应用，仍在用 0.3.4。解决建议：${next}。`, "failed").tools;
  assert.deepEqual(tools("从发布页下载安装包，替换当前应用"), ["releases", "diagnostics"]);
  assert.deepEqual(tools("从发布页下载适合这台 Mac 的安装包"), ["releases", "diagnostics"]);
  assert.deepEqual(tools("从发布页下载安装包，重新安装 Cage lite"), ["releases", "diagnostics"]);
  // The Windows installer's advice starts alike; its card keeps the retry.
  assert.deepEqual(tools("从发布页下载安装包，安装到原来的文件夹（配置、项目和环境磁盘会保留）"), ["retry-update", "diagnostics"]);
  assert.deepEqual(tools("重试更新，会重新下载安装包"), ["retry-update", "diagnostics"]);
});

// The Swift tests (UpdatesTests) check the same texts.
test("a failure of the Mac updater as the App hands it over", (t) => {
  setMessages(english);
  t.after(() => setMessages({}));
  for (const [text, reason, next] of [
    ["更新失败，原因是 0.3.5 启动后 2 分钟内没有完成启动确认，已恢复 0.3.4。解决建议：重试更新。",
      "0.3.5 didn't confirm its start within 2 minutes, restored 0.3.4", "Retry update"],
    ["更新失败，原因是新版的 Apple 签名无效，或发布者与当前应用不同（Cage.app，状态码 -67050），仍在用 0.3.4。解决建议：重试更新，会重新下载安装包。",
      "the new version's Apple signature is invalid, or its publisher differs from this app's (Cage.app, status -67050), still using 0.3.4",
      "Retry the update; the package is downloaded again"],
    ["更新失败，原因是 0.3.5 无法启动，自动恢复未完成。解决建议：退出 Cage lite，用备份 /Users/a/previous/Cage.app 替换 /Applications/Cage.app。",
      "0.3.5 can't start, and the automatic restore didn't finish",
      "Quit Cage lite, then replace /Applications/Cage.app with the backup /Users/a/previous/Cage.app"],
  ]) {
    const failure = updateFailure(text, "failed");
    assert.equal(localizeBackendMessage(failure.reason, translate), reason);
    assert.equal(localizeBackendMessage(failure.next, translate), next);
  }
  // The system's own words are quoted, not read as part of the reason.
  const quoted = updateFailure("更新失败，原因是无法替换当前应用，仍在用 0.3.4（最后一条错误：Operation not permitted. 不允许的操作。）。解决建议：从发布页下载安装包，替换当前应用。", "failed");
  assert.equal(quoted.reason, "原因是无法替换当前应用，仍在用 0.3.4");
  assert.equal(quoted.raw, "Operation not permitted. 不允许的操作。");
  assert.equal(quoted.next, "从发布页下载安装包，替换当前应用");
  // An unsigned build is a notice that leads to the release page.
  const manual = updateFailure("无法自动更新，原因是当前程序未签名或签名无法验证。下一步：从官方发布页下载安装包，退出 Cage lite 后替换原应用（配置、项目和环境磁盘会保留）。", "manual");
  assert.equal(manual.level, "info");
  assert.deepEqual(manual.tools, ["releases"]);
  assert.doesNotMatch(localizeBackendMessage(manual.next, translate), han);
});
