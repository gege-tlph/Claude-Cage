import test from "node:test";
import assert from "node:assert/strict";
import { createTransfer, exportNotice, leftNames, replyNotice, START_CONFIRM } from "./plugin-transfer.mjs";
import { ERRORS } from "./plugin-view-host.mjs";

const failure = { level: "error", lead: "配置网络失败", reason: "原因是外网已手动暂停", next: "恢复外网", tools: [] };

// page is one open page of the plugin. status and network are what the
// backend answers in turn; the last answer stays. A wait passes at once.
function page({ status = [{ state: "none" }], network = [{ ready: true }], agree = true, told = 0, onStart, onPause } = {}) {
  const log = { asked: [], shown: [], confirmed: [], started: 0, told };
  const next = (answers) => {
    const answer = answers.length > 1 ? answers.shift() : answers[0];
    if (answer instanceof Error) throw answer;
    return answer;
  };
  const transfer = createTransfer({
    api: async (path, body) => {
      log.asked.push(body === undefined ? path : [path, body]);
      return next(path.endsWith("status") ? status : network);
    },
    confirm: async (question) => { log.confirmed.push(question); return agree; },
    start: async () => { log.started++; await onStart?.(); },
    show: (notice) => log.shown.push(notice),
    seen: () => log.told, markSeen: (at) => { log.told = at; },
    pause: async () => { await onPause?.(transfer); }, now: () => 200_400,
  });
  return { ...transfer, log, last: () => log.shown.at(-1) };
}
const tool = (name) => ({ method: "tools/call", name, arguments: {} });

test("what stays behind is named once, in a fixed order, with a count for cookies alone", () => {
  assert.deepEqual(leftNames([
    { kind: "region" }, { kind: "session_cookies", count: 4 }, { kind: "indexeddb", count: 3 }, { kind: "session_cookies", count: 2 },
  ]), [{ name: "网站数据库", count: 0 }, { name: "临时 Cookie", count: 6 }, { name: "地区和时区", count: 0 }]);
  // A later backend's kinds, and a name every object has.
  for (const kind of ["new_kind", "constructor"]) assert.deepEqual(leftNames([{ kind, count: 2 }]), [{ name: "其他数据", count: 0 }]);
  assert.deepEqual(leftNames(), []);
});

test("an answer with nothing to say makes no notice", () => {
  assert.equal(replyNotice({ excluded: [], code_unconfirmed: false }), null);
  assert.equal(replyNotice(undefined), null);
  assert.deepEqual(replyNotice({ excluded: [], code_unconfirmed: true }), { left: [], web: false, unconfirmed: true, failure: null });
  assert.deepEqual(replyNotice({ excluded: [], code_unconfirmed: false, claude_web: true }), { left: [], web: true, unconfirmed: false, failure: null });
  assert.equal(replyNotice({ excluded: [], failure }).failure, failure);
});

test("the end of an export says what the file has, and a failure keeps its three parts", () => {
  assert.deepEqual(exportNotice({ state: "done", at: 5, included: { browser: true, code: true, desktop: false }, excluded: [{ kind: "indexeddb", count: 1 }] }),
    { exported: true, included: ["浏览器", "Claude Code"], absent: ["Claude Desktop"], left: [{ name: "网站数据库", count: 0 }] });
  assert.equal(exportNotice({ state: "cancelled", at: 5, excluded: [] }), null);
  assert.equal(exportNotice({ state: "none", excluded: [] }), null);
  assert.equal(exportNotice({ state: "failed", failure, error: "整句" }).failure, failure);
  const parsed = exportNotice({ state: "failed", error: "导出账号数据失败，原因是磁盘空间不足。解决建议：清理这台电脑的磁盘。" }).failure;
  assert.equal(parsed.lead, "导出账号数据失败");
  assert.equal(parsed.reason, "原因是磁盘空间不足");
  assert.deepEqual(exportNotice({ state: "failed", error: "预览已失效" }).failure, { level: "error", lead: "预览已失效", tools: [] });
});

test("an environment that is online needs nothing of the user", async () => {
  const p = page();
  assert.deepEqual(await p.configureNetwork(), { configured: true });
  assert.deepEqual(p.log.asked, [["/host-tools/transfer-network", {}]]);
  assert.deepEqual([p.log.confirmed, p.log.started, p.log.shown], [[], 0, []]);
});

test("a stopped environment is started once the user agrees, and waited for", async () => {
  // What failed is an earlier start: it is asked about, not reported.
  const p = page({ network: [{ can_start: true, failure }, { waiting: true }, { waiting: true }, { ready: true }] });
  assert.deepEqual(await p.configureNetwork(), { configured: true });
  assert.deepEqual([p.log.confirmed, p.log.started], [[START_CONFIRM], 1]);
  assert.deepEqual(p.log.shown, [{ busy: "正在启动环境", wait: true }, null]);

  const refused = page({ network: [{ can_start: true }], agree: false });
  assert.deepEqual(await refused.configureNetwork(), { configured: false });
  assert.deepEqual([refused.log.started, refused.log.shown], [0, []]);
});

test("a start that fails says why; one that is refused or stopped only goes back", async () => {
  const failed = page({ network: [{ can_start: true }, { waiting: true }, { can_start: true, failure }] });
  assert.deepEqual(await failed.configureNetwork(), { configured: false });
  assert.deepEqual([failed.last(), failed.log.confirmed.length, failed.log.started], [{ failure }, 1, 1]);
  const stopped = page({ network: [{ can_start: true }, { waiting: true }, { can_start: true }] });
  assert.deepEqual(await stopped.configureNetwork(), { configured: false });
  assert.deepEqual([stopped.last(), stopped.log.started], [null, 1]);
});

test("a network that cannot be used is a failure, and nothing is asked", async () => {
  const p = page({ network: [{ failure }] });
  assert.deepEqual(await p.configureNetwork(), { configured: false });
  assert.deepEqual([p.log.shown, p.log.confirmed], [[{ failure }], []]);
});

test("work under way is waited for, until the user or the page leaves", async () => {
  const left = page({ network: [{ waiting: true }], onPause: (transfer) => transfer.dismiss() });
  assert.deepEqual(await left.configureNetwork(), { configured: false });
  assert.deepEqual([left.log.shown, left.log.asked.length], [[{ busy: "正在等待当前任务结束", wait: true }, null], 1]);
  const closed = page({ network: [{ waiting: true }], onPause: (transfer) => transfer.close() });
  assert.deepEqual(await closed.configureNetwork(), { configured: false });
  assert.equal(closed.log.shown.length, 1);
  // The next one works again, and an error ends the wait.
  const broken = page({ network: [{ waiting: true }, new Error("连接已中断"), { ready: true }] });
  await assert.rejects(broken.configureNetwork(), /连接已中断/);
  assert.equal(broken.last(), null);
  assert.deepEqual(await broken.configureNetwork(), { configured: true });
});

test("only one network step goes on at a time", async () => {
  let second;
  const p = page({ network: [{ can_start: true }, { ready: true }], onStart: async () => { second = await p.configureNetwork().catch((error) => error); } });
  assert.deepEqual(await p.configureNetwork(), { configured: true });
  assert.equal(second.code, ERRORS.notAllowed);
});

test("the notice of an answer is taken out before the page gets it", async () => {
  const p = page();
  const answer = { structuredContent: { cookies: "restored" }, _cage: { excluded: [{ kind: "package_exit" }], code_unconfirmed: true } };
  assert.deepEqual(await p.call(tool("import_here"), async () => answer), { structuredContent: { cookies: "restored" } });
  assert.deepEqual(p.last(), { left: [{ name: "包内线路", count: 0 }], web: false, unconfirmed: true, failure: null });
  // One without it leaves the notice; the next beginning puts it away.
  await p.call(tool("list_profiles"), async () => ({ structuredContent: {} }));
  assert.equal(p.log.shown.length, 1);
  await p.call(tool("preview_package"), async () => ({ structuredContent: {} }));
  assert.equal(p.last(), null);
  await assert.rejects(p.call(tool("import_here"), async () => { throw new Error("没有获得允许"); }), /没有获得允许/);
});

test("an export that ended while the page was closed is told until it is put away", async () => {
  const done = { state: "done", at: 100, included: { browser: true }, excluded: [] };
  const p = page({ status: [done] });
  await p.open();
  assert.equal(p.last().exported, true);
  assert.equal(p.log.told, 0);
  p.dismiss();
  assert.deepEqual([p.last(), p.log.told], [null, 100]);
  const again = page({ status: [done], told: 100 });
  await again.open();
  assert.deepEqual(again.log.shown, []);
  // Going on to something else counts as told as well.
  const goesOn = page({ status: [done] });
  await goesOn.open();
  await goesOn.call(tool("preview_package"), async () => ({}));
  assert.deepEqual([goesOn.last(), goesOn.log.told], [null, 100]);
});

test("an export still running when the page opens is waited for", async () => {
  const running = { state: "running", excluded: [] };
  const p = page({ status: [running, running, { state: "failed", at: 150, error: "导出失败" }] });
  await p.open();
  assert.deepEqual(p.log.shown, [{ busy: "正在导出账号数据" }, { failure: { level: "error", lead: "导出失败", tools: [] } }]);
  const canceled = page({ status: [running, { state: "cancelled", at: 150 }] });
  await canceled.open();
  assert.equal(canceled.last(), null);
  // The page asks for another one, which is refused: the wait goes on.
  let calls = 0;
  const busy = page({ status: [running, running, { state: "done", at: 150 }],
    onPause: async (transfer) => { if (!calls++) await transfer.call(tool("export_current"), async () => ({ isError: true })); } });
  await busy.open();
  assert.equal(busy.last().exported, true);
  // Another notice in its place ends it.
  const replaced = page({ status: [running], onPause: (transfer) => transfer.call(tool("import_here"), async () => ({ _cage: { failure } })) });
  await replaced.open();
  assert.equal(replaced.last().failure, failure);
});

test("the end the page tells itself is not told again", async () => {
  const p = page();
  await p.call(tool("export_status"), async () => ({ structuredContent: { running: true } }));
  assert.equal(p.log.told, 0);
  await p.call(tool("export_status"), async () => ({ structuredContent: { included: {} } }));
  assert.equal(p.log.told, 201);
  const failed = page();
  await assert.rejects(failed.call(tool("export_status"), async () => { throw new Error("插件已经关闭"); }));
  assert.equal(failed.log.told, 201);
  // An answer that comes to a closed page was not seen.
  const closed = page();
  await closed.call(tool("export_status"), async () => { closed.close(); return { structuredContent: {} }; });
  assert.equal(closed.log.told, 0);
});

test("where the workbench has no export to tell of, nothing is shown", async () => {
  const p = page({ status: [new Error("forbidden")] });
  await p.open();
  assert.deepEqual(p.log.shown, []);
});
