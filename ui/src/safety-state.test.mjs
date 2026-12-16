import test from "node:test";
import assert from "node:assert/strict";
import { readdirSync, readFileSync } from "node:fs";
import {
  networkState,
  reportForSharing,
  isGuestLocalURL,
  canonicalExitPolicy,
  gateCloseReasons,
  isSafetyCheckMessage,
  welcomeNotice,
  welcomeStatus,
} from "./safety-state.mjs";
import { formatMessage } from "./message-catalog.mjs";

test("check failures and incomplete evidence link to the checklist without tagging unrelated errors", () => {
  for (const message of [
    "关键检查尚未通过，外网保持关闭",
    "关键检测证据不完整，外网保持关闭",
    "Cage lite 外网未放行，请在工作台完成关键检查",
    "代理节点尚未应用或配置不一致，请重新应用节点；外网保持关闭",
    "浏览器配置检查未通过：语言不一致",
  ]) assert.equal(isSafetyCheckMessage(message), true, message);
  for (const message of [undefined, "", "关键检查已通过", "关键检查进行中", "项目文件夹连接失败", "Git 设置已写入，但检查尚未通过。", "资源限制未通过核验"])
    assert.equal(isSafetyCheckMessage(message), false, message);
});

test("network close reasons link to the checklist in the new and the old wording", () => {
  for (const reason of gateCloseReasons) {
    for (const message of [reason, `首次关闭原因：${reason}`, `请重启环境加载新版网络组件。${reason}`])
      assert.equal(isSafetyCheckMessage(message), true, message);
  }
  for (const message of [
    "验证代理出口失败：内置代理未就绪。请先启动环境",
    "内置代理未就绪；正在重新检测",
  ]) assert.equal(isSafetyCheckMessage(message), true, message);
  // Wording of 0.2.6 and earlier, still reported by an old host agent.
  for (const message of [
    "内置代理未就绪；外网保持关闭",
    "首次关闭原因：本机中转已撤销，外网保持关闭",
    "首次关闭原因：联网检查尚未完成，还没有取得全部检测结果。外网保持关闭。",
    "请重启环境加载新版网络组件。尚未配置有效节点，外网保持关闭",
    "已保存待验证的静态 IP 基准，实时出口与完整检查通过前外网保持关闭",
    "旧代理核心尚未停止，请迁移到远程节点后重新应用；外网保持关闭",
  ]) assert.equal(isSafetyCheckMessage(message), true, message);
  for (const message of [
    "首次关闭原因未记录",
    "首次关闭原因：网络保持暂停，请手动恢复后再联网",
    "当前节点已被移除，请选择新节点",
    "已保存待验证的静态 IP",
    "已保存待验证的静态 IP 基准（8.8.8.8）。待代理恢复后请重新检测联网，实时出口、国家与隔离检查全部通过前不会放行外网：代理未连接",
    "环境组件需要更新，请先保存浏览器和编辑器中的修改。工作台终端与磁盘保留，编辑器内终端可能结束。",
    "环境组件清单缺失或上次更新中断，请重新启动环境以重建组件清单。",
    "内置代理已停止运行的说明",
  ]) assert.equal(isSafetyCheckMessage(message), false, message);
});

test("the welcome line names the state; the notice decides the checklist on the Chinese reason in every interface language", () => {
  const en = JSON.parse(readFileSync(new URL("./locales/en.json", import.meta.url), "utf8"));
  const english = (source, ...values) => formatMessage(Object.hasOwn(en, source) ? en[source] : source, ...values);
  const chinese = (source, ...values) => formatMessage(source, ...values);
  const network = { mode: "closed", label: "外网已关闭" };
  const status = { ready: true, network_interruption: { reason: "内置代理已停止" } };
  const line = welcomeStatus(status, false, network, english);
  assert.deepEqual(line, { message: "Internet access closed", source: "" });
  assert.deepEqual(welcomeStatus(status, false, network, chinese), { message: "外网已关闭", source: "" });
  const checklist = (value, tr) => welcomeNotice({ vm_running: true, ...value }, false, network, tr)?.tools.includes("checklist") ?? false;
  for (const tr of [english, chinese]) {
    assert.equal(checklist(status, tr), true);
    // Old wording from an old host agent, an unrecorded reason, a pause.
    assert.equal(checklist({ ready: true, network_interruption: { reason: "本机中转已撤销，外网保持关闭" } }, tr), true);
    assert.equal(checklist({ ready: true, network_interruption: {} }, tr), false);
    assert.equal(checklist({ ...status, network_paused: true }, tr), false);
  }
  const busy = welcomeStatus({ job: { message: "正在启动环境…" } }, true, network, english);
  assert.equal(busy.source, "正在启动环境…");
  assert.notEqual(busy.message, busy.source);
  // Not ready: a state's name, never the backend's sentence.
  assert.deepEqual(welcomeStatus({ ready: false, environment_update_required: true, environment_update_error: "环境组件需要更新，请先保存浏览器和编辑器中的修改。工作台终端与磁盘保留，编辑器内终端可能结束。" }, false, network, english),
    { message: "环境组件需要更新", source: "" });
  assert.deepEqual(welcomeStatus({ ready: false, environment_update_error: "环境组件清单缺失或上次更新中断，请重新启动环境以重建组件清单。" }, false, network, english),
    { message: "浏览器连接暂时不可用", source: "" });
});

test("the welcome card hands the Chinese source to SafetyMessage, which decides the link on it", () => {
  const main = readFileSync(new URL("./main.jsx", import.meta.url), "utf8");
  assert.match(main, /<SafetyMessage \{\.\.\.welcomeStatus\(status, environmentBusy, network, tr\)\} \/>/);
  const component = readFileSync(new URL("./safety-message.jsx", import.meta.url), "utf8");
  assert.match(component, /function SafetyMessage\(\{ message, source = message \}\)[^}]*?isSafetyCheckMessage\(source\)/);
});

test("every listed close reason is still written by the backend", () => {
  const root = new URL("../../internal/workbench/", import.meta.url);
  const source = readdirSync(root).filter(name => name.endsWith(".go") && !name.endsWith("_test.go"))
    .map(name => readFileSync(new URL(name, root), "utf8")).join("\n");
  for (const reason of gateCloseReasons) assert.ok(source.includes(JSON.stringify(reason)), reason);
});

test("an unchanged exit policy does not restart the VM because of empty optional fields", () => {
  assert.deepEqual(
    canonicalExitPolicy({
      mode: "dynamic",
      scope: "country",
      country_code: "US",
    }),
    canonicalExitPolicy({
      mode: "dynamic",
      scope: "country",
      country_code: "US",
      ip: "",
      region: "",
      city: "",
    }),
  );
});

test("only a live gate lease displays networking as allowed", () => {
  const now = Date.now();
  const status = {
    vm_running: true,
    safety: {
      gate: { mode: "open", until: new Date(now + 1000).toISOString() },
      report: { checks: [{ state: "passed" }] },
    },
  };
  assert.equal(networkState(status, now).mode, "open");
  assert.equal(networkState(status, now + 2000).mode, "closed");
  status.safety.gate.mode = "closed";
  assert.equal(networkState(status, now).mode, "closed");
  status.safety.gate = null;
  assert.equal(networkState(status, now).mode, "unknown");
  status.vm_running = false;
  assert.equal(networkState(status, now).mode, "stopped");
});

test("shared reports omit identifiers and secret-derived configuration hashes", () => {
  const report = {
    policy: "v1",
    created_at: "today",
    checks: [],
    run_id: "private-run",
    check_id: "private-check",
    configuration: "secret-derived-hash",
    ip: "private-ip",
  };
  const text = JSON.stringify(reportForSharing(report));
  assert.ok(!text.includes("private") && !text.includes("secret-derived"));
});

test("offline browser previews allow guest loopback only", () => {
  assert.equal(isGuestLocalURL("http://localhost:3000"), true);
  assert.equal(isGuestLocalURL("http://127.0.0.1:18080"), true);
  assert.equal(isGuestLocalURL("http://[::1]:3000"), true);
  assert.equal(isGuestLocalURL("about:blank"), true);
  assert.equal(isGuestLocalURL("https://localhost.attacker.example"), false);
  assert.equal(isGuestLocalURL("http://192.168.5.2:17777"), false);
  assert.equal(isGuestLocalURL("https://example.com"), false);
});

test("the home notice carries the sentence the welcome line leaves out", () => {
  const tr = (source, ...values) => formatMessage(source, ...values);
  const closed = { mode: "closed", label: "外网已关闭" };
  const open = { mode: "open", label: "外网已放行" };
  const update = "环境组件需要更新，请先保存浏览器和编辑器中的修改。工作台终端与磁盘保留，编辑器内终端可能结束。";
  assert.deepEqual(welcomeNotice({ vm_running: true, ready: false, environment_update_required: true, environment_update_error: update }, false, open, tr),
    { level: "warn", lead: "环境组件需要更新", note: update, tools: ["settings:about"] });
  assert.deepEqual(welcomeNotice({ vm_running: true, ready: false, environment_update_error: "连接信息无法读取" }, false, open, tr),
    { level: "warn", lead: "浏览器连接暂时不可用", note: "连接信息无法读取", tools: [] });
  assert.equal(welcomeNotice({ vm_running: true, ready: false }, false, open, tr), null);
  assert.deepEqual(welcomeNotice({ vm_running: true, ready: true, network_interruption: { reason: "内置代理已停止" } }, false, closed, tr),
    { level: "warn", lead: "外网已关闭", note: "首次关闭原因：内置代理已停止", tools: ["checklist", "recheck"] });
  assert.deepEqual(welcomeNotice({ vm_running: true, ready: true, network_interruption: {} }, false, closed, tr).tools, ["recheck"]);
  // Nothing while a job runs, when stopped, paused, open or unbroken.
  assert.equal(welcomeNotice({ vm_running: true, ready: false, environment_update_required: true }, true, open, tr), null);
  assert.equal(welcomeNotice({ vm_running: false, ready: false, environment_update_required: true }, false, open, tr), null);
  assert.equal(welcomeNotice({ vm_running: true, ready: true, network_paused: true, network_interruption: { reason: "内置代理已停止" } }, false, closed, tr), null);
  assert.equal(welcomeNotice({ vm_running: true, ready: true, network_interruption: { reason: "内置代理已停止" } }, false, open, tr), null);
  assert.equal(welcomeNotice({ vm_running: true, ready: true }, false, closed, tr), null);
});
