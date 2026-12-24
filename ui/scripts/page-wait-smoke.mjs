// A page that reads something when it is opened: its title comes at once, a
// quick answer shows no 正在读取…, a slow one shows it from 400 ms on and for
// at least 400 ms, what is below does not move, and a read that fails says
// why, with 重试.
import assert from "node:assert/strict";
import { createWorkbench, openSettings } from "./workbench-fixture.mjs";

const GiB = 2 ** 30, today = new Date().toISOString().slice(0, 10);
const json = {
  "/api/tailscale": { installed: true, enabled: false, backend: "Stopped", ips: [], peers: [], keys: [], forwards: [] },
  "/api/token-usage": { enabled: true, available: true, cutoff: 0, sources: {}, snapshot: { version: 1, updated_at: Date.now() / 1000, timezone: "CST", today, days: [] } },
  "/api/cli/sessions": { sessions: [{ id: "s1", title: "接口限流", workspace: "/Users/shihao/.claude-cage-workspace", updated_at: new Date().toISOString() }], notice: "" },
  "/api/proxy": { active: true, selected: "n0", route: ["n0"], port: 17896, core_available: true, running: true, state_label: "已联网", network_open: true,
    sources: [{ id: "s", name: "旅行订阅", remote: false, interval_hours: 0, nodes: [{ id: "n0", name: "洛杉矶 01", type: "trojan" }] }] },
  // As internal/workbench/resources.go answers on Windows.
  "/api/environment/resources": { running: true, automatic: true, memory_gib: 16, cpus: 12, disk_gib: 64, max_memory_gib: 28, max_cpus: 16, min_disk_gib: 24, max_disk_gib: 256,
    preallocate: false, preallocate_available: true, min_preallocated_gib: 8, resource_error: "", recommended_memory_bytes: 16 * GiB, recommended_cpus: 16, recommended_disk_bytes: 24 * GiB,
    configured_memory_bytes: 16 * GiB, configured_cpus: 12, configured_disk_bytes: 64 * GiB, host_disk_allocated_bytes: 21 * GiB, disk_change_pending: false, restart_required: false, observation: null },
  "/api/environment/storage": { directory: "D:\\Cage\\environment", custom: true, has_environment: true },
  "/api/client/about": { version: "0.3.4", commit: "b2a1e6660aa1", modified: false },
  "/api/vault": { entries: [{ id: "1", origin: "https://mail.example.com", username: "lin@example.com" }], blocked: [] },
};
// answer: how the backend answers the page's reads now (lost: not at all).
let answer = { ms: 0, fail: false };
const { browser, page, errors } = await createWorkbench({
  viewport: { width: Number(process.env.CAGE_WIDTH || 1280), height: 860 },
  clientContext: { mode: "local", connection_id: "local", client_platform: "windows", server_platform: "windows", connection: { state: "disconnected" } },
  beforeNavigate: async (page, state) => {
    Object.assign(state.status, { ready: true, vm_running: true, local_vm_storage: true, safety: { gate: { mode: "open", until: new Date(Date.now() + 36e5).toISOString() } } });
    await page.route((url) => url.pathname in json, async (route) => {
      const url = new URL(route.request().url());
      if (route.request().method() !== "GET" || (url.pathname === "/api/cli/sessions" && !url.search.includes("archived"))) return route.fallback();
      const { ms, fail, lost } = answer;
      if (ms) await new Promise((resolve) => setTimeout(resolve, ms));
      if (lost) return route.abort();
      // As a gateway answers for a backend it cannot reach.
      if (fail) return route.fulfill({ status: 502, contentType: "text/html", body: "<html>502</html>" }).catch(() => {});
      return route.fulfill({ json: json[url.pathname] }).catch(() => {});
    });
  },
});
page.setDefaultTimeout(8000);
const content = page.locator(".settings-content, .management-content").first();
const nav = (name) => page.getByRole("navigation", { name: "设置分组" }).getByRole("button", { name, exact: true });
// name; title: on screen from the start; ready: shown once read; failed: how
// the reason opens; still: what stays in its place.
const pages = [
  { name: "账户", title: ".account-profile", ready: ".token-totals", failed: "读取本地用量统计失败，原因是" },
  { name: "密码保险箱", title: "h3:text-is('密码保险箱')", ready: ".vault-row", failed: "读取密码保险箱失败，原因是" },
  { name: "已归档会话", title: "h3:text-is('已归档会话')", ready: ".archived-session", failed: "读取已归档会话失败，原因是", still: ".archive-toolbar" },
  { name: "网络与代理", title: "h3:text-is('网络与代理')", ready: ".proxy-tabs", failed: "读取代理配置失败，原因是", still: "h3:text-is('网络与代理')" },
  { name: "环境与恢复", title: "h3:text-is('环境与恢复')", ready: ".resource-tiles", failed: "读取资源配置失败，原因是", still: ".environment-storage > h4" },
  { name: "关于", title: "h3:text-is('关于')", ready: "text=0.3.4 · 正式版", failed: "读取软件版本失败，原因是", still: ".about-update-row" },
  { name: "Tailscale", title: "h1:text-is('Tailscale')", ready: "text=已断开", failed: "读取 Tailscale 状态失败，原因是" },
];
const reset = async () => {
  answer = { ms: 0, fail: false };
  if (await page.locator("#settings-back").count()) await page.locator("#settings-back").click();
  await page.getByRole("button", { name: "首页", exact: true }).click();
};
// leave gets ready to open the page: the click that opens it is returned.
const leave = async ({ name }) => {
  await reset();
  if (name === "Tailscale") return page.getByRole("button", { name: "打开 Tailscale", exact: true });
  await openSettings(page);
  return nav(name);
};
// The page's own clock: when 正在读取 came on screen and went, from the click.
const watch = (link) => link.evaluate((button) => {
  const seen = [];
  let on = false, stopped = false;
  const visible = () => {
    const root = document.querySelector(".settings-content, .management-content");
    if (!root) return false;
    const walk = document.createTreeWalker(root, NodeFilter.SHOW_TEXT);
    while (walk.nextNode()) if (walk.currentNode.data.includes("正在读取") && walk.currentNode.parentElement.checkVisibility()) return true;
    return false;
  };
  button.click();
  const from = performance.now();
  const tick = () => {
    if (stopped) return;
    const now = visible();
    if (now !== on) { on = now; seen.push([Math.round(performance.now() - from), now]); }
    requestAnimationFrame(tick);
  };
  tick();
  window.stopWatch = () => { stopped = true; return seen; };
});
const stop = () => page.evaluate(() => window.stopWatch());
const top = async (selector) => Math.round((await content.locator(selector).first().boundingBox()).y);
const wrong = [];
const check = async (label, run) => {
  try { await run(); }
  catch (error) { wrong.push(`${label}: ${error.message.split("\n")[0]}`); console.error(wrong.at(-1)); }
};
try {
  for (const place of pages) {
    const { name, title, ready, failed, still } = place;
    await check(`${name}, a quick answer`, async () => {
      const link = await leave(place);
      answer = { ms: 150, fail: false };
      await watch(link);
      await content.or(page.locator(".management-header")).first().waitFor();
      await content.locator(ready).first().waitFor();
      await page.waitForTimeout(500);
      assert.deepEqual(await stop(), [], "the waiting words flashed");
    });
    await check(`${name}, a slow answer`, async () => {
      const link = await leave(place);
      answer = { ms: 560, fail: false };
      await watch(link);
      await page.waitForTimeout(120);
      assert.ok(await page.locator(`main ${title}, .settings-content ${title}, .management-header ${title}`).first().isVisible(), "the title waits for the answer");
      const before = still && await top(still);
      await content.locator(ready).first().waitFor();
      await page.waitForTimeout(100);
      const seen = await stop();
      assert.equal(seen.length, 2, `the waiting words come and go once: ${JSON.stringify(seen)}`);
      assert.ok(seen[0][0] >= 390, `shown after ${seen[0][0]} ms`);
      assert.ok(seen[1][0] - seen[0][0] >= 380, `shown for ${seen[1][0] - seen[0][0]} ms`);
      if (still) assert.ok(Math.abs(await top(still) - before) <= 2, `${still} moved from ${before} to ${await top(still)}`);
    });
    await check(`${name}, a read that fails`, async () => {
      const link = await leave(place);
      answer = { ms: 30, fail: true };
      await link.click();
      const alert = page.getByRole("alert").filter({ hasText: failed });
      await alert.waitFor();
      assert.match(await alert.innerText(), /原因是后台未能连接环境内的服务/, "the reason, once");
      const again = alert.locator("xpath=..").getByRole("button", { name: "重试", exact: true });
      // Tried again and refused again: the reason is still there, and so is
      // the button, which takes the next click at once.
      await again.click();
      await alert.locator("xpath=..").getByRole("button", { name: "失败", exact: true }).waitFor();
      assert.equal(await alert.isVisible(), true, "the reason goes while it is tried again");
      answer = { ms: 0, fail: false };
      // Now: a plain click() waits until the button takes clicks again.
      await alert.locator("xpath=..").getByRole("button").click({ force: true });
      await content.locator(ready).first().waitFor();
      assert.equal(await alert.count(), 0);
    });
  }
  // Read again every few seconds: one that fails keeps the page, says why at
  // its end, and only until the next one. A backend out of reach is the
  // workbench's to say.
  await check("网络与代理, a later read that fails", async () => {
    const place = pages.find(({ name }) => name === "网络与代理");
    const link = await leave(place);
    await link.click();
    await content.locator(place.ready).waitFor();
    const alert = content.getByRole("alert");
    const read = () => page.waitForResponse((response) => new URL(response.url()).pathname === "/api/proxy");
    answer = { ms: 0, fail: true };
    await read();
    await alert.waitFor();
    assert.equal(await content.locator(place.ready).count(), 1, "the page goes");
    answer = { ms: 0, fail: false };
    await read();
    await alert.waitFor({ state: "detached", timeout: 1000 });
    const lost = page.waitForEvent("requestfailed", (request) => new URL(request.url()).pathname === "/api/proxy");
    answer = { ms: 0, lost: true };
    await lost;
    await page.waitForTimeout(200);
    assert.equal(await alert.count(), 0);
  });
  assert.deepEqual(errors, []);
  assert.deepEqual(wrong, []);
  console.log("PASS: titles first, no flash of 正在读取…, nothing below moves, a failed read says why and is tried again");
} finally {
  await browser.close();
}
