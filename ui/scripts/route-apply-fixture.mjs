// A stand-in for the backend behind 设置's 应用并重启, for the route-apply
// smokes: its jobs take their time and refuse another meanwhile (409), a node
// brings its own IP rule, a start takes the exit's time zone, as the real one
// does. Nothing here reaches a running Cage.
import assert from "node:assert/strict";
import { createWorkbench, openSettings } from "./workbench-fixture.mjs";

export const until = async (check, what) => {
  const end = Date.now() + 9000;
  while (!(await check())) {
    assert.ok(Date.now() < end, what);
    await new Promise((resolve) => setTimeout(resolve, 40));
  }
};

// Where each exit is, as the backend's check sees it.
const EXITS = Object.fromEntries([
  [["n0", "n1", "plain"], { country: "US", timezone: "America/Los_Angeles", ip: "203.0.113.4" }],
  [["n2"], { country: "GB", timezone: "Europe/London", ip: "203.0.113.20" }],
  [["n3"], { country: "JP", timezone: "Asia/Tokyo", ip: "203.0.113.30" }],
  [["ferry"], { country: "SG", timezone: "Asia/Singapore", ip: "203.0.113.40" }],
].flatMap(([ids, exit]) => ids.map((id) => [id, exit])));

const nodes = (names) => names.map((name, i) => ({ id: "n" + i, name, type: "trojan" }));
export async function open({ proxy = {}, settings = {}, status = {}, refuse = {}, settingsPage = true } = {}) {
  const sent = [], jobs = {}, dialogs = [];
  const b = {
    sent, jobs, refuse, dialogs,
    // How each job ends: "" as it should, else its error.
    fail: {},
    hold: null, // the kind of job kept running until release()
    // The reads cut short (the backend out of reach) for a moment after a job
    // of a kind has ended, or a request with this path was answered: longer
    // than the page waits between two looks at the job. refuseReads: they are
    // answered with an error instead.
    cutAfter: {},
    refuseReads: false,
    cuts: [],
    proxy: {
      sources: [
        { id: "air", name: "旅行订阅", remote: true, interval_hours: 0, nodes: nodes(["洛杉矶 01", "洛杉矶 02", "伦敦 01", "东京 01"]) },
        { id: "home", name: "住宅代理", remote: true, interval_hours: 0, nodes: [{ id: "ferry", name: "Ferry 新加坡", type: "vless" }, { id: "plain", name: "专线 7", type: "vless" }] },
      ],
      selected: "n0", route: ["n0"], active: true, running: true, core_available: true, port: 17896, state: "ready", state_label: "已联网", network_open: true, ...proxy,
    },
  };
  const { browser, page, state, errors } = await createWorkbench({
    clientContext: { mode: "local", connection_id: "local", client_platform: "windows", server_platform: "windows", connection: { state: "disconnected" } },
    beforeNavigate: async (page, fixture) => {
      Object.assign(fixture.status, { vm_running: true, ready: true, safety: { gate: { mode: "open", until: new Date(Date.now() + 36e5).toISOString() } } }, status);
      Object.assign(fixture.settings, { auto_timezone: true }, settings);
      let sequence = 0;
      const refused = (route, body, status = 409) => route.fulfill({ status, contentType: "text/plain; charset=utf-8", body });
      let cut = [], cutUntil = 0;
      const cutNow = (what) => { cut = b.cutAfter[what] || []; cutUntil = Date.now() + 1500; };
      const start = (kind, done, begin) => {
        if (fixture.status.job.running) jobs[fixture.status.job.id] = { ...fixture.status.job, running: false, canceled: true };
        const job = { id: `${kind}-${++sequence}`, kind, running: true, stage: kind, message: kind };
        fixture.status.job = jobs[job.id] = job;
        begin?.();
        const end = () => {
          if (jobs[job.id].canceled) return;
          const error = b.fail[kind] || "";
          if (!error) done?.();
          jobs[job.id] = { ...job, running: false, error, stage: error ? kind + "失败" : "", ...(error ? { failure: { level: "error", lead: kind + "失败", reason: error } } : {}) };
          if (fixture.status.job.id === job.id) fixture.status.job = jobs[job.id];
          cutNow(kind);
        };
        if (b.hold === kind) b.release = () => { b.hold = null; end(); }; else setTimeout(end, 350);
        return job;
      };
      b.job = start;
      const post = (path, kind, done, { guard = true, begin } = {}) => page.route("**/api" + path, (route) => {
        if (route.request().method() !== "POST") return route.fallback();
        const body = route.request().postDataJSON();
        sent.push({ path, body });
        if (refuse[path]) return refused(route, refuse[path]);
        if (guard && fixture.status.job.running) return refused(route, "另一个操作仍在进行，请稍候");
        return route.fulfill({ json: { id: start(kind, () => done?.(body), begin).id } });
      });
      const running = (on) => Object.assign(fixture.status, { vm_running: on, ready: on });
      // An IP rule belongs to its node (selectProxyExitPolicy): another node
      // brings its own, a new one the mode and scope, which the check of a
      // running environment, or its next start, binds to the exit. A start
      // also takes the exit's time zone.
      const rules = {};
      const bind = () => {
        const { country, ip } = EXITS[b.proxy.selected] || {}, rule = fixture.settings.exit_policy;
        if (country && rule.mode === "dynamic" && rule.scope !== "any" && !rule.country_code) fixture.settings.exit_policy = { ...rule, country_code: country };
        if (ip && rule.mode === "static" && !rule.ip) fixture.settings.exit_policy = { ...rule, ip };
      };
      const started = () => {
        running(true);
        bind();
        if (fixture.settings.auto_timezone && EXITS[b.proxy.selected]) fixture.settings.timezone = EXITS[b.proxy.selected].timezone;
      };
      const selectNode = (id) => {
        const { settings } = fixture;
        if (id !== b.proxy.selected) {
          if (b.proxy.selected) rules[b.proxy.selected] = settings.exit_policy;
          settings.exit_policy = rules[id] || { mode: settings.exit_policy.mode, scope: settings.exit_policy.scope };
        }
      };
      await page.route("**/api/proxy", (route) => route.fulfill({ json: b.proxy }));
      await page.route("**/api/proxy/logs", (route) => route.fulfill({ json: { lines: [] } }));
      await page.route("**/api/agent/jobs/*", (route) => {
        const job = jobs[new URL(route.request().url()).pathname.split("/").at(-1)];
        return job ? route.fulfill({ json: job }) : refused(route, "作业不存在", 404);
      });
      await post("/proxy/route", "proxy", (body) => {
        selectNode(body.node_ids.at(-1));
        b.proxy = { ...b.proxy, active: true, restart_to_apply: false, selected: body.node_ids.at(-1), route: body.node_ids, port: body.port || b.proxy.port };
        if (fixture.status.vm_running) bind();
      });
      await post("/proxy/restart", "proxy", (body) => { b.proxy = { ...b.proxy, port: body.port }; });
      await post("/settings", "settings", (body) => { Object.assign(fixture.settings, body); bind(); });
      await post("/environment/restart", "restart", started, { begin: () => running(false) });
      await post("/stop", "stop", () => running(false), { guard: false });
      await post("/start", "start", started);
      // 计算资源 is stored by the request itself, without a job.
      const GiB = 2 ** 30;
      const allocation = { automatic: false, memory_gib: 8, cpus: 4, disk_gib: 24, preallocate: false };
      await page.route("**/api/environment/resources", async (route) => {
        if (route.request().method() !== "POST") return route.fulfill({ json: {
          ...allocation, running: fixture.status.vm_running, min_cpus: 1, max_cpus: 8, min_memory_gib: 2, max_memory_gib: 16, min_disk_gib: 24, max_disk_gib: 256,
          recommended_memory_bytes: 8 * GiB, recommended_cpus: 4, recommended_disk_bytes: 24 * GiB, configured_memory_bytes: 8 * GiB, configured_cpus: 4, configured_disk_bytes: 24 * GiB, observation: null,
        } });
        const { allocation: next } = route.request().postDataJSON();
        sent.push({ path: "/environment/resources", body: next });
        if (b.answer) await b.answer;
        if (refuse["/environment/resources"]) return refused(route, refuse["/environment/resources"], 400);
        Object.assign(allocation, next);
        cutNow("/environment/resources");
        return route.fulfill({ json: { ok: true } });
      });
      b.allocation = allocation;
      await page.route("**/api/**", (route) => {
        const path = new URL(route.request().url()).pathname.replace("/api", "");
        if (route.request().method() !== "GET" || Date.now() > cutUntil || !cut.includes(path)) return route.fallback();
        b.cuts.push(path);
        return b.refuseReads ? refused(route, "读取失败", 500) : route.abort("connectionreset");
      });
      await page.exposeFunction("dialogShown", (text) => dialogs.push(text));
    },
  });
  // Every dialog that opens, by its title and body.
  await page.evaluate(() => new MutationObserver((changes) => {
    for (const { addedNodes } of changes) for (const node of addedNodes) {
      const dialog = node.nodeType === 1 && (node.matches('[role="dialog"]') ? node : node.querySelector('[role="dialog"]'));
      if (dialog) window.dialogShown(dialog.innerText.replace(/\s+/g, " "));
    }
  }).observe(document.body, { childList: true, subtree: true }));
  const bar = page.locator(".settings-submit");
  const button = bar.locator("button.primary");
  Object.assign(b, {
    page, state, bar, button,
    posts: () => sent.map(({ path }) => path),
    restarts: () => sent.filter(({ path }) => path === "/environment/restart" || path === "/stop").length,
    dialog: page.getByRole("dialog"),
    label: () => button.innerText().then((text) => text.trim()),
    summary: () => bar.locator(".settings-submit-text").innerText(),
    section: (name) => page.locator(".settings-sidebar nav").getByRole("button", { name, exact: true }).click(),
    tab: (name) => page.getByRole("tab", { name, exact: true }).click(),
    shut: async () => until(async () => !(await bar.getAttribute("class")).includes("open"), "the bar closes"),
    // 应用并重启, agreed to, and the page left at once.
    applyAndLeave: async () => {
      await button.click();
      await b.agree();
      await until(async () => await b.label() === "应用中", "应用中");
      await b.leave();
      await b.left();
    },
    country: () => page.getByLabel("允许的国家／地区代码", { exact: true }).inputValue(),
    openDNS: () => page.evaluate(() => window.dispatchEvent(new CustomEvent("cage-settings-section", { detail: "dns" }))),
    dns: () => page.getByLabel("加密 DNS", { exact: true }),
    openResources: async () => {
      if (!(await page.locator(".settings-page").count())) await openSettings(page);
      await b.section("环境与恢复");
      await b.cpus().waitFor();
    },
    cpus: () => page.getByLabel("CPU 逻辑核心数", { exact: true }),
    network: async () => {
      if (!(await page.locator(".settings-page").count())) await openSettings(page);
      await b.section("网络与代理");
      await page.locator(".proxy-node").first().waitFor();
    },
    pick: (name) => page.getByRole("button", { name: `选择节点 ${name}`, exact: true }).click(),
    leave: () => page.locator("#settings-back").click(),
    left: () => page.locator(".settings-page").waitFor({ state: "detached", timeout: 2000 }),
    // The confirmation's button, whatever its words.
    agree: async () => { await b.dialog.waitFor(); await b.dialog.locator("button.primary").click(); },
    close: async () => { assert.deepEqual(errors, []); await browser.close(); },
  });
  if (settingsPage) await b.network();
  return b;
}

// runScenes runs each scene; SCENE picks the ones whose name has it.
export async function runScenes(scenes, passed) {
  const failed = [];
  for (const [name, run] of Object.entries(scenes)) {
    if (process.env.SCENE && !name.includes(process.env.SCENE)) continue;
    try { await run(); console.log("ok   " + name); }
    catch (error) { failed.push(name); console.log(`FAIL ${name}: ${error.message.split("\n").slice(0, 3).join(" ")}`); if (process.env.TRACE) console.log(error.stack); }
  }
  assert.deepEqual(failed, []);
  console.log(passed);
  process.exit(0);
}
