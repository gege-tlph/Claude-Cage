import test from "node:test";
import assert from "node:assert/strict";
import { readdirSync, readFileSync } from "node:fs";
import {
  dnsFailure,
  networkDot,
  networkHealthy,
  networkState,
  reportForSharing,
  isGuestLocalURL,
  canonicalExitPolicy,
  gateCloseReasons,
  isSafetyCheckMessage,
  outageReason,
  reasonSummary,
  outageRecheck,
  recheckResult,
  recheckLine,
  welcomeNotice,
  welcomeStatus,
} from "./safety-state.mjs";
import { formatMessage, setMessages } from "./message-catalog.mjs";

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
  const checklist = (value, tr) => {
    const closed = { vm_running: true, safety: { gate: { mode: "closed" } }, ...value };
    return welcomeNotice(closed, false, networkState(closed), tr)?.tools.includes("checklist") ?? false;
  };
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

test("a pause by hand has its own name, whatever the gate says it was closed for", () => {
  const now = Date.now();
  const gate = (mode, until = now + 1000) => ({ mode, reason: "等待关键检查", until: new Date(until).toISOString() });
  const at = "2026-12-23T07:20:00Z";
  const status = { vm_running: true, ready: true, network_paused: true, network_paused_at: at, safety: { gate: gate("closed") } };
  const paused = { mode: "paused", label: "外网已暂停", paused: true, pausedAt: at };
  assert.deepEqual(networkState(status, now), paused);
  assert.equal(networkDot(paused), "warning");
  assert.equal(networkHealthy(paused, true), false);
  // An ended lease, no gate yet, a stopping environment the user had paused.
  assert.deepEqual(networkState({ ...status, safety: { gate: gate("open", now - 1000) } }, now), paused);
  assert.deepEqual(networkState({ ...status, safety: {} }, now), paused);
  assert.deepEqual(networkState({ ...status, job: { kind: "stop", running: true } }, now), paused);
  // A record without a time: the name alone.
  assert.equal(networkState({ ...status, network_paused_at: undefined }, now).pausedAt, "");
  // Still open, or being checked: that is the state.
  assert.equal(networkState({ ...status, safety: { gate: gate("open") } }, now).mode, "open");
  assert.equal(networkState({ ...status, safety: { gate: gate("checking") } }, now).mode, "checking");
  // A stop records a pause of its own: not while it runs, nor once stopped.
  const stopping = { ...status, network_paused_at: undefined, job: { kind: "stop", running: true } };
  assert.equal(networkState(stopping, now).mode, "closed");
  assert.equal(networkState({ ...stopping, job: { kind: "stop", running: false, error: "失败" } }, now).mode, "paused");
  assert.equal(networkState({ ...status, vm_running: false }, now).mode, "stopped");
  assert.equal(networkState({ ...status, network_paused: false }, now).mode, "closed");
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
  assert.deepEqual(welcomeNotice({ vm_running: true, ready: true, network_interruption: { reason: "内置代理已停止" } }, false, { ...closed, outage: true }, tr),
    { level: "error", lead: "外网已关闭", note: "首次关闭原因：内置代理已停止", tools: ["checklist", "recheck"] });
  assert.deepEqual(welcomeNotice({ vm_running: true, ready: true, network_interruption: {} }, false, { ...closed, outage: true }, tr),
    { level: "error", lead: "外网已关闭", note: "首次关闭原因未记录", tools: ["recheck"] });
  const moved = { vm_running: true, ready: true, ferry_exit_moved: true, safety: { gate: { mode: "closed", reason: "联网检查未通过，原因是公司的出口从 JP 换到了 PH。解决建议：在「网络与代理」确认新出口。" } } };
  assert.deepEqual(welcomeNotice(moved, false, closed, tr),
    { level: "error", lead: "联网检查未通过", reason: "原因是公司的出口从 JP 换到了 PH", next: "在「网络与代理」确认新出口", tools: ["settings:network"] });
  assert.equal(welcomeNotice({ ...moved, ferry_exit_moved: false }, false, closed, tr), null);
  assert.equal(welcomeNotice(moved, false, open, tr), null);
  // Nothing while a job runs, when stopped, paused, open or unbroken.
  assert.equal(welcomeNotice({ vm_running: true, ready: false, environment_update_required: true }, true, open, tr), null);
  assert.equal(welcomeNotice({ vm_running: false, ready: false, environment_update_required: true }, false, open, tr), null);
  assert.equal(welcomeNotice({ vm_running: true, ready: true, network_paused: true, network_interruption: { reason: "内置代理已停止" } }, false, closed, tr), null);
  assert.equal(welcomeNotice({ vm_running: true, ready: true, network_interruption: { reason: "内置代理已停止" } }, false, open, tr), null);
  assert.equal(welcomeNotice({ vm_running: true, ready: true }, false, closed, tr), null);
});

// The states the backend goes through when the network closes by itself and it
// checks again (internal/workbench network_recovery.go recoverNetwork,
// runNetworkRecovery, finishNetworkRecovery; safety.go runSafetyCheck).
const NOW = Date.parse("2026-12-24T06:31:30Z");
const REASON = "检查或监测授权已到期";
const at = (seconds) => new Date(NOW + seconds * 1000).toISOString();
const gate = (mode) => ({ mode, reason: REASON, until: at(mode === "closed" ? -5 : 120) });
const outage = {
  closed: { vm_running: true, ready: true, job: { id: "start", kind: "start", running: false }, safety: { gate: gate("closed") },
    network_interruption: { reason: REASON, closed_at: at(-10), recovery_status: "自动重检将在 5 秒后尝试", next: at(5) } },
};
const recovering = { id: "one", kind: "network-recovery", running: true, message: "正在重新检查环境与出口，通过后自动恢复联网…", stage: "检查网络" };
const FAILED = { level: "error", lead: "联网检查未通过", reason: "原因是本次采样超时，未取得出口地址", next: "换一个节点", tools: ["recheck", "settings:network"] };
outage.queued = { ...outage.closed, job: { ...recovering, message: "正在准备…" }, network_interruption: { reason: REASON, closed_at: at(-10), recovery_status: "正在执行自动完整重检，通过后恢复联网" } };
outage.checking = { ...outage.queued, job: recovering, safety: { gate: gate("checking") } };
outage.failed = { ...outage.closed, job: { ...recovering, running: false, message: "恢复联网失败", stage: "恢复联网失败", error: "联网检查未通过，原因是本次采样超时，未取得出口地址", failure: FAILED },
  network_interruption: { ...outage.closed.network_interruption, last_error: "自动完整重检失败", next: at(30) } };
outage.waiting = { ...outage.failed, network_interruption: { reason: REASON, recovery_status: "自动重检正在等待内存压力缓解" } };

test("a network that closed by itself is an outage, through every recheck", () => {
  for (const [step, status] of Object.entries(outage)) {
    const network = networkState(status, NOW);
    assert.equal(network.label, "外网已关闭", step);
    assert.equal(network.outage, true, step);
    assert.equal(networkDot(network), "outage", step);
    assert.equal(networkHealthy(network, true), false, step);
    assert.equal(Boolean(network.rechecking), step === "queued" || step === "checking", step);
  }
  assert.equal(networkState(outage.checking, NOW).mode, "checking", "a check can still be called off");
  // Asked for by hand it is the same recheck; a page's own job changes nothing.
  assert.equal(networkState({ ...outage.checking, job: { kind: "safety", running: true } }, NOW).outage, true);
  assert.equal(networkState({ ...outage.closed, job: { kind: "claude-desktop-install", running: true } }, NOW).outage, true);
  // An automatic recheck is one also in the moment the backend tells of none.
  assert.equal(networkState({ ...outage.checking, network_interruption: undefined }, NOW).outage, true);
});

test("a closure of another kind is no outage", () => {
  const plain = { mode: "closed", label: "外网已关闭" };
  // Without the backend's word: a restarted backend, another node.
  assert.deepEqual(networkState({ ...outage.closed, network_interruption: undefined }, NOW), plain);
  // Closed for a job: a node applied, the environment stopping or restarting.
  for (const kind of ["proxy", "settings", "stop", "start", "restart"])
    assert.deepEqual(networkState({ ...outage.closed, job: { kind, running: true } }, NOW), plain, kind);
  // A check of a network that was open, or paused; the user's pause.
  assert.deepEqual(networkState({ ...outage.checking, job: { kind: "safety", running: true }, network_interruption: undefined }, NOW), { mode: "checking", label: "正在检查" });
  assert.equal(networkState({ ...outage.closed, network_paused: true }, NOW).mode, "paused");
  assert.equal(networkState({ ...outage.closed, vm_running: false }, NOW).label, "环境已停止");
});

// Another network adapter: the backend closes the network and applies the node
// in use again (proxy_interface.go applyProxyInterfaceObservation,
// rebindProxyInterface; proxy.go applyProxy), then checks.
const REBOUND = "物理网卡已变化，正在重新绑定代理并检查出口";
const rebinding = { id: "net", kind: "proxy-network", running: true };
const rebind = {
  bound: { ...outage.closed, safety: { gate: { ...gate("closed"), reason: REBOUND } }, job: { ...rebinding, message: "正在识别物理网卡并重新绑定代理…", stage: "绑定网卡" },
    network_interruption: { reason: REBOUND, closed_at: at(-10) } },
};
rebind.applied = { ...rebind.bound, job: { ...rebinding, message: "节点已应用，正在重新检查环境出口…", stage: "检查出口" }, safety: { gate: { ...gate("closed"), reason: "代理节点已变更，等待重新检查" } } };
rebind.checking = { ...rebind.applied, safety: { gate: gate("checking") } };
rebind.failed = { ...rebind.applied, job: { ...rebinding, running: false, message: "恢复代理连接失败", stage: "恢复代理连接失败",
  error: "代理节点已保存，外网尚未恢复；请重新检查联网条件：恢复联网失败，原因是等待响应超时。解决建议：请重新检测；仍失败时导出诊断包。" },
  network_interruption: { reason: REBOUND, closed_at: at(-10), last_checked_at: at(0), last_error: "恢复联网失败", next: at(15) } };

test("the node in use applied again by itself is a recheck of the outage; one the user applies is not", () => {
  const plain = { mode: "closed", label: "外网已关闭" }, tr = (source, ...values) => formatMessage(source, ...values);
  for (const [step, status] of Object.entries(rebind)) {
    const network = networkState(status, NOW);
    assert.equal(network.outage, true, step);
    assert.equal(network.label, "外网已关闭", step);
    assert.equal(Boolean(network.rechecking), step !== "failed", step);
    assert.equal(outageRecheck(status, status.job), true, step);
    assert.equal(welcomeStatus(status, false, network, tr).message, step === "failed" ? "外网已关闭" : "正在检查网络", step);
    assert.equal(welcomeNotice(status, status.job.running, network, tr).lead, "外网已关闭", step);
    if (step === "failed") continue;
    for (const kind of ["proxy", "proxy-update"]) {
      const applied = { ...status, job: { ...status.job, kind } };
      assert.equal(networkState(applied, NOW).outage, undefined, kind);
      assert.equal(outageRecheck(applied, applied.job), false, kind);
    }
  }
  // It joins the card, with the failure read from its text.
  const card = welcomeNotice(rebind.failed, false, networkState(rebind.failed, NOW), tr, { failure: recheckResult(rebind.failed.job) });
  assert.deepEqual([card.reason, card.next, card.tools], ["原因是等待响应超时", "请重新检测；仍失败时导出诊断包", ["recheck"]]);
  assert.match(card.note, /^首次关闭原因：物理网卡已变化，正在重新绑定代理并检查出口 · 下次重检：\d\d:\d\d$/);
  // A network that was closed before for another reason is not red for it.
  const never = { ...rebind.bound, network_interruption: undefined };
  assert.deepEqual(networkState(never, NOW), plain);
  assert.equal(outageRecheck(never, never.job), false);
  // One left from before a pause is over with it. One that runs while the
  // network is paused, or for a stopped environment, speaks for itself.
  const paused = { ...rebind.failed, network_paused: true, network_interruption: undefined };
  assert.equal(outageRecheck(paused, paused.job), true);
  assert.equal(outageRecheck({ ...paused, job: rebinding }, rebinding), false);
  assert.equal(outageRecheck({ ...paused, network_paused: false, vm_running: false }, paused.job), false);
});

test("how a recheck failed is told in three parts, or in the backend's words", () => {
  assert.equal(recheckResult({ ...recovering, running: false }), null);
  assert.equal(recheckResult(undefined), null);
  assert.equal(recheckResult({ error: "联网检查未通过", failure: FAILED }), FAILED);
  assert.deepEqual(recheckResult({ error: "代理节点已保存，外网尚未恢复；请重新检查联网条件：无法确认出口国家或地区" }), { raw: "无法确认出口国家或地区" });
  const tr = (source, ...values) => formatMessage(source, ...values), status = { ...outage.failed, network_interruption: { next: at(30) } };
  const card = welcomeNotice(status, false, networkState(status, NOW), tr, { failure: { raw: "无法确认出口国家或地区" } });
  assert.equal(card.raw, "无法确认出口国家或地区");
  assert.match(card.note, /^下次重检：/);
});

test("why the network closed, and what comes next: a clock time, a recheck, or what it waits for", () => {
  const en = JSON.parse(readFileSync(new URL("./locales/en.json", import.meta.url), "utf8"));
  const english = (source, ...values) => formatMessage(Object.hasOwn(en, source) ? en[source] : source, ...values);
  const chinese = (source, ...values) => formatMessage(source, ...values);
  const line = (status, options) => recheckLine(status, networkState(status, NOW), { tr: chinese, ...options });
  const local = (iso, options) => new Date(iso).toLocaleTimeString("en-GB", { hour: "2-digit", minute: "2-digit", ...options });
  assert.equal(line(outage.failed), "下次重检：" + local(at(30)));
  assert.match(line(outage.failed, { tr: english, clock12Hour: true }), /^Next recheck: \d\d:\d\d\s[AP]M$/);
  assert.equal(line(outage.queued), "正在重检");
  assert.equal(line(outage.checking, { tr: english }), "Rechecking");
  assert.equal(line(outage.waiting), "自动重检正在等待内存压力缓解");
  assert.equal(line(outage.waiting, { tr: english }), "The automatic recheck is waiting for memory pressure to ease");
  assert.equal(line({ ...outage.closed, network_interruption: { reason: REASON } }), "");
  assert.deepEqual(outageReason(outage.closed, chinese), { short: REASON, full: REASON });
  assert.equal(outageReason({ ...outage.closed, network_interruption: {} }, chinese).short, REASON, "the gate's reason when the first is not known");
  assert.deepEqual(outageReason({ ...outage.closed, network_interruption: {}, safety: { gate: { mode: "closed" } } }, chinese), { short: "首次关闭原因未记录", full: "" });
  const timedOut = "宿主出口采样失败：原因是连接所选节点超时（端口没有应答）。解决建议：检查本机网络，或换一个节点。";
  const long = outageReason({ network_interruption: { reason: timedOut } }, chinese);
  assert.deepEqual(long, { short: "连接所选节点超时", full: timedOut });
});

test("the popup's reason is a few words: what failed, or the cause", (t) => {
  const en = JSON.parse(readFileSync(new URL("./locales/en.json", import.meta.url), "utf8"));
  t.after(() => setMessages({}));
  const english = (source, ...values) => formatMessage(Object.hasOwn(en, source) ? en[source] : source, ...values);
  const chinese = (source, ...values) => formatMessage(source, ...values);
  for (const [reason, zh, inEnglish] of [
    ["联网检查未通过，原因是出口符合已保存规则未能确认（电脑本机没有取到出口）。解决建议：重新检测。", "联网检查未通过", "Network check failed"],
    ["宿主出口采样失败：原因是连接所选节点超时（端口没有应答）。解决建议：检查本机网络，或换一个节点。", "连接所选节点超时", "Connecting to the selected node timed out"],
    ["宿主出口采样失败，外网已暂停：原因是连接所选节点超时（端口没有应答）。解决建议：检查本机网络，或换一个节点。", "连接所选节点超时", "Connecting to the selected node timed out"],
    ["原因是找不到可用的 IPv4 出口网卡。解决建议：连接以太网、Wi-Fi 或 PPPoE 宽带后重试。", "找不到可用的 IPv4 出口网卡", "No usable IPv4 network adapter was found"],
    ["宿主出口采样失败：3 个出口检测服务均失败（无法解析服务器域名）", "3 个出口检测服务均失败"],
    ["物理网卡已变化，正在重新绑定代理并检查出口", "物理网卡已变化", "The physical network adapter changed"],
    ["代理节点切换中，旧连接及检测授权已关闭", "代理节点切换中", "Switching proxy nodes"],
    ["原因是节点「东京，备用」拒绝了连接（端口没有开放）", "节点「东京，备用」拒绝了连接"],
    ["内置代理已停止", "内置代理已停止"],
  ]) {
    setMessages({});
    assert.equal(reasonSummary(reason, chinese), zh);
    setMessages(en);
    const said = reasonSummary(reason, english);
    if (inEnglish) assert.equal(said, inEnglish);
    assert.ok(said && !/[。；]|解决建议|Suggestion/.test(said), said);
  }
});

test("the home keeps one card through an outage, and the line above it names the recheck", () => {
  const tr = (source, ...values) => formatMessage(source, ...values);
  const card = (status, failure) => welcomeNotice(status, Boolean(status.job.running), networkState(status, NOW), tr, { failure });
  const time = new Date(at(30)).toLocaleTimeString("en-GB", { hour: "2-digit", minute: "2-digit" });
  assert.deepEqual(card(outage.checking), { level: "error", lead: "外网已关闭", note: `首次关闭原因：${REASON} · 正在重检`, tools: ["recheck"] });
  // How the last recheck ended joins the card: its reason, advice and tools.
  assert.deepEqual(card(outage.failed, FAILED), { level: "error", lead: "外网已关闭", reason: FAILED.reason, subject: undefined, next: "换一个节点",
    note: `首次关闭原因：${REASON} · 下次重检：${time}`, tools: ["recheck", "settings:network"] });
  assert.deepEqual(card({ ...outage.failed, network_interruption: { reason: "内置代理已停止" } }, { ...FAILED, tools: ["reapply"] }).tools, ["reapply", "recheck", "checklist"]);
  // No first reason, and one from the recheck: nothing is said about the first.
  assert.equal(card({ ...outage.failed, network_interruption: { next: at(30) } }, FAILED).note, `下次重检：${time}`);
  assert.deepEqual(welcomeStatus(outage.checking, false, networkState(outage.checking, NOW), tr), { message: "正在检查网络", source: "" });
  assert.deepEqual(welcomeStatus(outage.failed, false, networkState(outage.failed, NOW), tr), { message: "外网已关闭", source: "" });
});

test("a recheck speaks through the outage; one of another closure for itself", () => {
  for (const status of [outage.queued, outage.checking, outage.failed]) assert.equal(outageRecheck(status, status.job), true);
  assert.equal(outageRecheck(outage.closed, outage.closed.job), false);
  // A check that failed without an outage has its own card, as before.
  const checked = { ...outage.failed, network_interruption: undefined, job: { ...outage.failed.job, kind: "safety" } };
  assert.equal(outageRecheck(checked, checked.job), false);
  // An automatic one is over with the pause, or with the environment.
  for (const over of [{ network_paused: true }, { vm_running: false, ready: false }]) {
    assert.equal(outageRecheck({ ...outage.failed, ...over }, outage.failed.job), true);
    assert.equal(outageRecheck({ ...checked, ...over }, checked.job), false);
  }
  assert.equal(outageRecheck(null, undefined), false);
});

test("a DNS outage under an open exit warns until a query is answered again", () => {
  const now = Date.now();
  const gate = { mode: "open", until: new Date(now + 1000).toISOString(), dns_unavailable: true, dns_failures: [{ host: "1.1.1.1", reason: "timeout" }] };
  const status = { vm_running: true, ready: true, safety: { gate } };
  const warning = networkState(status, now);
  // The exit stays open: browsing is not blocked, the state only warns.
  assert.deepEqual(warning, { mode: "open", label: "加密 DNS 不可用", warning: true });
  assert.equal(networkDot(warning), "warning");
  assert.equal(networkHealthy(warning, true), false);
  // No notice card on the home page: the name sits on the shield, the
  // sidebar and the status bar only.
  const tr = (source, ...values) => formatMessage(source, ...values);
  assert.equal(welcomeNotice({ ...status, network_interruption: { reason: "内置代理已停止" } }, false, warning, tr), null);
  // An ended lease is closed, warning or not.
  assert.deepEqual(networkState(status, now + 2000), { mode: "closed", label: "外网已关闭" });
  // The gate keeps the newest query's outcome: once answered, back to normal.
  delete gate.dns_unavailable;
  delete gate.dns_failures;
  const open = networkState(status, now);
  assert.deepEqual(open, { mode: "open", label: "外网已放行" });
  assert.equal(networkDot(open), "open");
  assert.equal(networkHealthy(open, true), true);
  assert.equal(networkHealthy(open, false), false);
  assert.equal(networkDot({ mode: "checking" }), "checking");
});

test("the DNS failure names every endpoint with its reason, in both languages", () => {
  const en = JSON.parse(readFileSync(new URL("./locales/en.json", import.meta.url), "utf8"));
  const english = (source, ...values) => formatMessage(Object.hasOwn(en, source) ? en[source] : source, ...values);
  const chinese = (source, ...values) => formatMessage(source, ...values);
  const gate = (...failures) => ({ dns_unavailable: true, dns_failures: failures.map(([host, reason]) => ({ host, reason })) });
  const same = gate(["1.1.1.1", "timeout"], ["8.8.8.8", "timeout"]);
  assert.deepEqual(dnsFailure(same, chinese), { reason: "原因是查询超时（1.1.1.1、8.8.8.8）", next: "检查加密 DNS 后改用可用的端点" });
  assert.deepEqual(dnsFailure(same, english), { reason: "queries timed out (1.1.1.1, 8.8.8.8)", next: "Check encrypted DNS, then switch to an endpoint that works" });
  // Grouped by reason in the endpoints' order; a Latin start keeps its space.
  const mixed = gate(["1.1.1.1", "tls_handshake"], ["dns.google", "http_403"], ["9.9.9.9", "tls_handshake"], ["doh.example", "dns_rcode_SERVFAIL"]);
  assert.equal(dnsFailure(mixed, chinese).reason, "原因是 TLS 握手失败（1.1.1.1、9.9.9.9），返回 HTTP 403（dns.google），返回 SERVFAIL（doh.example）");
  assert.equal(dnsFailure(mixed, english).reason, "the TLS handshake failed (1.1.1.1, 9.9.9.9), answered HTTP 403 (dns.google), answered SERVFAIL (doh.example)");
  for (const [reason, zh] of [["eof", "连接被中断"], ["transport", "连接失败"], ["incomplete_body", "响应不完整"], ["invalid_wire", "响应无法解析"], ["mismatched_reply", "响应无法解析"], ["canceled", "查询失败"], ["", "未查询"]]) {
    assert.equal(dnsFailure(gate(["1.1.1.1", reason]), chinese).reason, `原因是${zh}（1.1.1.1）`, reason);
    assert.doesNotMatch(dnsFailure(gate(["1.1.1.1", reason]), english).reason, /[\u4e00-\u9fff]/, reason);
  }
  assert.equal(dnsFailure({ dns_failures: [{ host: "1.1.1.1" }] }, chinese).reason, "原因是未查询（1.1.1.1）");
  // An older host agent reports the outage without its endpoints.
  assert.deepEqual(dnsFailure({ dns_unavailable: true }, chinese), { reason: "", next: "检查加密 DNS 后改用可用的端点" });
  assert.equal(english("加密 DNS 不可用"), "Encrypted DNS unavailable");
});

test("the shield, the sidebar and the status bar show the warning; the checklist opens 加密 DNS and checks it", () => {
  const read = (name) => readFileSync(new URL(name, import.meta.url), "utf8");
  const main = read("./main.jsx");
  // Each state has a shape of its own, not only a colour.
  assert.match(read("./environment-shield.jsx"), /healthy \? ShieldCheck : outage \? ShieldX : warning \? ShieldAlert : Shield;/);
  assert.match(main, /<EnvironmentShield\s+healthy=\{networkHealthy\(network, status\.ready\)\}\s+warning=\{network\.warning\}/);
  assert.match(main, /<i className=\{`status-dot \$\{networkDot\(network\)\}`\} \/>/);
  assert.match(main, /<NetworkChip [^>]*healthy=\{networkHealthy\(p\.network, p\.status\.ready\)\} warning=\{p\.network\.warning\}/);
  assert.match(read("./workspace-sidebar.jsx"), /environment=\{\{ mode: networkDot\(network\), label: healthy \? tr\("环境运行正常"\) : ready && network\.warning \? tr\(network\.label\)/);
  const safety = read("./safety.jsx");
  assert.match(safety, /onSettings\("network"\);\s+openSettingsSection\("dns-check"\);/);
  assert.match(read("./settings.jsx"), /event\.detail === "dns-check"\) setDNSCheckRequest/);
  assert.match(read("./dns-preset.jsx"), /if \(!request \|\| disabled \|\| handled\.current === request\) return;\s*handled\.current = request;\s*void dns\.check\(\);\s*\}, \[request, disabled\]\);/);
});
