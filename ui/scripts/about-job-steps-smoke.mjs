// An update's progress (user 12-13). While 更新环境工具 runs, the home card
// says the step, n/m and the time, a thin bar runs along its edge, the
// recent sessions wait, and 查看详情 (in place of 正在处理…) opens 设置 › 关于;
// there the tools row's button reads 正在更新… and the steps follow it:
// done ones with their time, two quiet minutes said as such with 操作日志,
// and 已完成 · 用时 that stays after the end. The status bar says the job and
// n/m only. A Claude Desktop update shows its step, percent and bar under
// its row, and the status bar says it with the percent.
// SMOKE_LANG=en runs the same checks in English. SMOKE_SHOTS=<dir> saves
// screenshots of each state in both schemes.
import assert from "node:assert/strict";
import fs from "node:fs/promises";
import path from "node:path";
import { createWorkbench } from "./workbench-fixture.mjs";

const lang = process.env.SMOKE_LANG || "zh-CN";
const en = lang === "en";
const t = en
  ? { recent: "Recent sessions", details: "View details", busy: "Working…", step: "Updating Chromium", name: "Update environment tools", updating: "Updating…", environment: "Environment components", done: "Done · took 4:30", stalled: "No progress for 2 min", log: "Activity log", desktop: "Update Claude Desktop", desktopStep: "Downloading and installing Claude Desktop", settingsNav: "Settings sections", about: "About", greeting: "Updating environment tools" }
  : { recent: "最近会话", details: "查看详情", busy: "正在处理…", step: "正在更新 Chromium", name: "更新环境工具", updating: "正在更新…", environment: "环境组件", done: "已完成 · 用时 4:30", stalled: "已 2 分钟没有新进展", log: "操作日志", desktop: "更新 Claude Desktop", desktopStep: "正在下载并安装 Claude Desktop", settingsNav: "设置分组", about: "关于", greeting: "正在更新环境工具" };
const shots = process.env.SMOKE_SHOTS;
const workspace = "/Users/shihao/.claude-cage-workspace";
const at = (minutes) => new Date(Date.now() - minutes * 60000).toISOString();
const sessions = [1, 2, 3].map((n) => ({ id: `12345678-1234-4321-aaaa-12345678900${n}`, workspace, title: `会话 ${n}`, updated_at: at(n * 5), revision: 1 }));
const keys = [["sources", "软件源"], ["chromium", "Chromium"], ["display", "显示组件"], ["devtools", "开发工具"], ["editor", "编辑器"], ["claude", "Claude Code"], ["restart", "重启浏览器与编辑器"], ["network", "联网检查"]];
const steps = (states, ms = []) => keys.map(([key, label], index) => ({ key, label, ...(states[index] ? { state: states[index] } : {}), ...(ms[index] ? { ms: ms[index] } : {}) }));
const job = (fields) => ({ id: "tools-1", kind: "environment-tools", stage: "更新环境工具", running: true, message: "正在更新 Chromium", elapsed_ms: 192000, quiet_ms: 1000, ...fields });
const versions = {
  vm_running: true, controller: { version: "0.3.2" }, components: { status: "current", update_required: false },
  tools: {
    chromium: { current: "Chromium 143.0.7499.40 built on Debian GNU/Linux 13 (trixie)", required: "Debian security repository" },
    code_server: { current: "4.106.2 3c0b449c with Code 1.106.2", required: "4.106.3" },
    claude: { current: "2.0.61 (Claude Code)", required: "官方最新版（下载时解析）" },
    proxy: { current: "v1.19.34", required: "v1.19.34" },
  },
  tools_update_allowed: true,
};

const { browser, page, state, errors } = await createWorkbench({
  viewport: { width: 1280, height: 760 },
  cliRequest: async (route, p) => route.fulfill({ json: { sessions: p === "/cli/sessions" ? sessions : [], notice: "" } }),
  beforeNavigate: async (page, fixture) => {
    Object.assign(fixture.status, { ready: true, vm_running: true, guest_system: "debian-13", safety: { gate: { mode: "open", until: new Date(Date.now() + 3600000).toISOString() } } });
    await page.route("**/api/environment/versions", (route) => route.fulfill({ json: versions }));
    await page.route("**/api/claude-desktop", (route) => route.fulfill({ json: { installed: true, running: false, version: "4.4212.0" } }));
    if (en) await page.route("**/api/client/language", (route) => route.fulfill({ json: { language: lang, active: lang, system: lang } }));
  },
});
page.setDefaultTimeout(15000);
const shot = async (name) => {
  if (!shots) return;
  await fs.mkdir(shots, { recursive: true });
  for (const scheme of ["dark", "light"]) {
    await page.emulateMedia({ colorScheme: scheme });
    await page.waitForTimeout(300);
    await page.screenshot({ path: path.join(shots, `${name}-${lang}-${scheme}.png`) });
  }
};
const statusBarText = () => page.evaluate(() => document.querySelector(".status-message-text")?.textContent || "");
const recent = page.getByRole("region", { name: t.recent, exact: true });
const card = page.locator(".start-project-box");
try {
  await recent.waitFor();

  // Home: the card says the step; 查看详情 in place of 正在处理…
  state.status.job = job({ steps: steps(["done", "running"], [21000, 5000]) });
  const details = card.getByRole("button", { name: t.details, exact: true });
  await details.waitFor();
  await recent.waitFor({ state: "detached" });
  assert.equal(await card.getByRole("button", { name: t.busy }).count(), 0, "正在处理… stayed beside 查看详情");
  await page.waitForFunction(([step]) => {
    const line = document.querySelector(".environment-status-line")?.textContent || "";
    return line.startsWith(step) && /· 2\/8 · 3:1\d$/.test(line);
  }, [t.step]);
  const bar = card.getByRole("progressbar", { name: t.name, exact: true });
  assert.equal(await bar.getAttribute("aria-valuenow"), "1");
  assert.equal(await bar.getAttribute("aria-valuemax"), "8");
  assert.equal(await page.locator(".home-greeting-sub").textContent(), t.greeting);
  await page.waitForFunction(() => /\s2\/8$/.test(document.querySelector(".status-message-text")?.textContent || ""));
  assert.equal(await page.locator(".status-bar [role=progressbar]").count(), 0, "the status bar holds a bar");
  // The clock counts on between status reads.
  const line = card.locator(".environment-status-line");
  const before = await line.textContent();
  await page.waitForTimeout(2200);
  assert.notEqual(await line.textContent(), before, "the card's clock stood still");
  await shot("1-home");

  // 查看详情 opens 设置 › 关于, with the steps under the tools row.
  await details.click();
  const environment = page.getByRole("region", { name: t.environment, exact: true });
  await environment.waitFor();
  assert.equal(await page.getByRole("navigation", { name: t.settingsNav, exact: true }).getByRole("button", { name: t.about, exact: true }).getAttribute("aria-current"), "page");
  const button = environment.getByRole("button", { name: t.updating, exact: true });
  assert.equal(await button.isDisabled(), true);
  const list = environment.getByRole("group", { name: t.name, exact: true });
  await list.waitFor();
  assert.equal(await list.locator("li").count(), 8);
  assert.match(await list.getByRole("status").textContent(), /^2\/8 · 3:1\d$/);
  assert.equal(await list.locator("li.done").count(), 1);
  assert.ok((await list.locator('li[aria-current="step"]').textContent()).includes("Chromium"));
  await shot("2-about-running");

  // Quiet for two minutes: the running step says so, with the log.
  state.status.job = job({ steps: steps(["done", "running"], [21000, 130000]), elapsed_ms: 400000, quiet_ms: 125000 });
  const stalled = list.locator("li.stalled");
  await stalled.waitFor();
  assert.ok((await stalled.textContent()).includes(t.stalled), await stalled.textContent());
  assert.equal(await stalled.getByRole("button", { name: t.log, exact: true }).count(), 1);
  await shot("3-about-stalled");

  // Done: 已完成 · 用时 stays while the page is open; the button comes back.
  state.status.job = job({ running: false, message: "已完成", stage: "完成", elapsed_ms: 270000, quiet_ms: 0, steps: steps(Array(8).fill("done"), [21000, 125000, 12000, 48000, 31000, 33000, 14000, 6000]) });
  await page.waitForFunction(([done]) => document.querySelector(".job-steps [role=status]")?.textContent === done, [t.done]);
  await environment.getByRole("button", { name: t.name, exact: true }).waitFor();
  await page.waitForTimeout(3500);
  assert.equal(await list.count(), 1, "the finished steps went while the page was open");
  await shot("4-about-done");

  // A Claude Desktop update: its step, percent and bar under its row; the
  // status bar says it with the percent.
  state.status.job = { id: "desktop-1", kind: "claude-desktop-update", stage: "更新 Claude Desktop", running: true, message: "正在下载并更新 Claude Desktop", elapsed_ms: 64000,
    setup_progress: { phase: "desktop", operation: "app", label: "正在下载并安装 Claude Desktop", received: 455, total: 1000 } };
  const desktop = environment.getByRole("group", { name: t.desktop, exact: true });
  await desktop.waitFor();
  assert.ok((await desktop.textContent()).startsWith(t.desktopStep), await desktop.textContent());
  assert.match(await desktop.textContent(), /45% · 1:0\d$/);
  assert.equal(await desktop.getByRole("progressbar").getAttribute("aria-valuenow"), "45");
  await page.waitForFunction(() => /\s45%$/.test(document.querySelector(".status-message-text")?.textContent || ""));
  assert.ok((await statusBarText()).startsWith(t.desktop), await statusBarText());
  await shot("5-about-desktop");
  assert.deepEqual(errors, []);
  console.log(`about job steps (${lang}): the home card says the step with 查看详情 to 设置 › 关于, where the steps, the quiet warning and 已完成 show under the tools row; a Desktop update shows its bar there; the status bar says the job with n/m or the percent`);
} finally {
  await browser.close();
}
