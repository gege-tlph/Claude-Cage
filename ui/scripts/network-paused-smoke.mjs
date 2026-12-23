// External networking paused by hand: its own name on every page, and
// 恢复外网 from the home card, the status bar's popup, an address opened in
// the browser and 网络与隔离检查 (src/network-resume.js, one action).
// CAGE_SHOTS=<folder> saves screenshots there; ONLY=<text> runs the cases
// whose name holds it.
import assert from "node:assert/strict";
import fs from "node:fs/promises";
import { accountMenuTrigger, createWorkbench } from "./workbench-fixture.mjs";

const shots = process.env.CAGE_SHOTS;
if (shots) await fs.mkdir(shots, { recursive: true });
const workspace = "/Users/shihao/.claude-cage-workspace";
const later = () => new Date(Date.now() + 3600000).toISOString();
const STEP = "正在检查代理出口和环境隔离…";
const TARGET = "https://www.example.org/news";
// 15:20 today, or a minute ago when that is still to come.
const today = new Date();
today.setHours(15, 20, 0, 0);
if (today > new Date()) today.setTime(Date.now() - 60000);
const clock = today.toLocaleTimeString("en-GB", { hour: "2-digit", minute: "2-digit" });
const FAILURE = { level: "error", lead: "联网检查未通过", reason: "原因是本次采样超时，未取得出口地址", next: "换一个节点", tools: ["recheck", "settings:network"] };

const paused = (status, at = today.toISOString()) => {
  Object.assign(status, { network_paused: true, job: { id: "before", kind: "start", running: false },
    safety: { exit_ip: "203.0.113.24", gate: { mode: "closed", reason: "已手动暂停外网；离线终端和文件仍可使用", until: today.toISOString() } } });
  if (at) status.network_paused_at = at;
  else delete status.network_paused_at;
};
let jobs = 0;
const checking = (status) => {
  Object.assign(status, { network_paused: false, job: { id: "check-" + ++jobs, kind: "safety", running: true, message: STEP } });
  delete status.network_paused_at;
  status.safety = { ...status.safety, gate: { mode: "checking", until: later() } };
};
const passes = (status) => {
  Object.assign(status, { job: { ...status.job, running: false, message: "已完成" } });
  status.safety = { ...status.safety, gate: { mode: "open", until: later() } };
};
const fails = (status) => {
  Object.assign(status, { job: { ...status.job, running: false, error: "本次采样超时", failure: FAILURE } });
  status.safety = { ...status.safety, gate: { mode: "closed", reason: "本次采样超时", until: today.toISOString() } };
};

const cases = [];
const only = process.env.ONLY;
const run = (name, options, scenario) => { if (!only || name.includes(only)) cases.push([name, options, scenario]); };
async function play([name, { lang = "zh-CN", scheme = "light", width = 1280, prepare, checked = checking }, scenario]) {
  const tray = [], checks = [];
  const fixture = await createWorkbench({
    viewport: { width, height: 820 },
    clientContext: { mode: "local", connection_id: "local", client_platform: "windows", server_platform: "windows", connection: { state: "disconnected" } },
    nativeRequest: async ({ action, environment, status, network }) => { if (action === "trayState") tray.push({ environment, status, network }); return null; },
    cliRequest: async (route, path) => route.fulfill({ json: { sessions: path === "/cli/sessions" ? [
      { id: "12345678-1234-4321-aaaa-123456789001", workspace, title: "整理发布说明", updated_at: new Date(Date.now() - 600000).toISOString(), revision: 1 },
    ] : [], notice: "" } }),
    async beforeNavigate(page, state) {
      page.setDefaultTimeout(12000);
      await page.emulateMedia({ colorScheme: scheme });
      await page.addInitScript(() => Object.defineProperty(navigator, "platform", { get: () => "Win32" }));
      state.language = { language: lang, active: lang, system: "zh-CN" };
      Object.assign(state.status, { ready: true, vm_running: true, location: { ip: "203.0.113.24", country: lang === "en" ? "United States" : "美国", city: lang === "en" ? "Los Angeles" : "洛杉矶", checked_at: new Date().toISOString() } });
      state.tabs = [{ id: "page-1", kind: "web", url: "https://docs.example.com/guide", title: "Guide" }, { id: "page-2", kind: "web", url: "https://docs.example.com/other", title: "Other" }];
      state.active = "page-1";
      paused(state.status);
      await page.route("**/api/safety/check", async (route) => {
        checks.push(Date.now());
        await new Promise((resolve) => setTimeout(resolve, 150));
        checked(state.status);
        await route.fulfill({ json: state.status.job });
      });
      await prepare?.(page, state);
    },
  });
  const { page, state, browser, errors } = fixture;
  const tag = `${lang === "en" ? "en" : "zh"}-${scheme}-${width}`;
  const requests = (path) => state.requests.filter((request) => request.path === path && request.method === "POST");
  // The tray's last report, once it holds.
  const traySays = async (expected) => {
    for (let tries = 0; tries < 60 && JSON.stringify(tray.at(-1)) !== JSON.stringify(expected); tries++) await page.waitForTimeout(100);
    assert.deepEqual(tray.at(-1), expected);
  };
  const openPage = async (url = TARGET) => {
    await page.locator(".workspace-sidebar .sidebar-browser-row .sidebar-link").first().click();
    const address = page.locator(".browser-lane:not([hidden]) .address-bar input").first();
    await address.click();
    await address.fill(url);
    await page.keyboard.press("Enter");
  };
  const shot = (label, clip) => shots && page.screenshot({ path: `${shots}/paused-${label}-${tag}.png`, ...(clip ? { clip } : {}) });
  try {
    await page.locator(".status-network").waitFor();
    await page.locator(".startup-splash").waitFor({ state: "detached" });
    await scenario({ ...fixture, checks, requests, traySays, openPage, shot, row: page.locator(".home-paused"), prompt: page.locator(".paused-prompt .modal") });
    assert.deepEqual(errors, []);
    console.log("PASS: " + name);
    return "";
  } catch (error) {
    console.log(`FAIL: ${name}\n  ${error.message.split("\n").slice(0, 6).join("\n  ")}`);
    if (process.env.CAGE_FAIL_SHOTS) await page.screenshot({ path: `${process.env.CAGE_FAIL_SHOTS}/fail-${name.replace(/\W+/g, "-").slice(0, 60)}.png` }).catch(() => {});
    return name;
  } finally { await browser.close(); }
}

const chip = (page) => page.locator(".status-network");
const recents = (page) => page.locator(".home-recent li");
const greets = async (page) => {
  await page.locator(".home-greeting h1").waitFor();
  assert.equal(await page.locator(".home-greeting-state").count(), 0, "the state took the greeting's line");
};

run("home: named, resumed from the card, one request, the page stays", {}, async ({ page, state, checks, row, shot, traySays }) => {
  assert.match(await chip(page).innerText(), /^外网已暂停$/);
  assert.equal(await chip(page).locator(".environment-shield.warning").count(), 1);
  assert.equal(await page.locator(".environment-status-line").innerText(), "外网已暂停");
  await greets(page);
  await recents(page).first().waitFor();
  assert.equal(await row.locator(".home-paused-text").innerText(), `${clock} 手动暂停`);
  await traySays({ environment: "running", status: "外网已暂停", network: "" });
  const main = page.locator(".start-project-row .primary");
  assert.equal(await main.innerText(), "新建终端");
  assert.equal(await main.isEnabled(), true);
  // The avatar's dot and what it is called.
  const avatar = accountMenuTrigger(page);
  assert.equal(await avatar.getAttribute("title"), "外网已暂停");
  assert.equal(await avatar.locator(".status-dot.warning").count(), 1);
  await shot("home");
  const resume = row.getByRole("button", { name: "恢复外网", exact: true });
  await resume.focus();
  await resume.evaluate((button) => { button.click(); button.click(); });
  // At once on every page, before the next status read.
  await chip(page).getByText("正在检查").waitFor({ timeout: 700 });
  await row.getByRole("button", { name: "检查中", exact: true }).waitFor();
  await row.getByText(STEP).waitFor();
  await traySays({ environment: "busy", status: "检查中", network: "" });
  assert.equal(await main.innerText(), "新建终端", "the main button took the check's state");
  assert.equal(await row.locator("button").evaluate((button) => getComputedStyle(button).opacity), "1");
  await row.locator("button").evaluate((button) => button.click());
  await greets(page);
  assert.equal(await recents(page).count(), 1);
  await page.waitForTimeout(400);
  await shot("home-checking");
  // The list stays on screen until the environment is read again.
  await page.evaluate(() => {
    window.__gone = 0;
    const look = () => { if (!document.querySelector(".home-recent li")) window.__gone++; requestAnimationFrame(look); };
    look();
  });
  passes(state.status);
  await row.getByText("检查已通过").waitFor();
  await row.getByRole("button", { name: "完成", exact: true }).waitFor();
  await page.waitForTimeout(500);
  await shot("home-passed");
  await row.waitFor({ state: "detached", timeout: 5000 });
  assert.equal(await page.evaluate(() => window.__gone), 0, "the recent sessions blinked");
  assert.equal(await page.evaluate(() => document.activeElement?.textContent), "新建终端", "the focus went with the row");
  assert.match(await chip(page).innerText(), /外网已放行/);
  assert.equal(checks.length, 1, "one check for all the clicks");
  await traySays({ environment: "running", status: "运行中", network: "外网已放行" });
});

run("home: a check that does not pass leaves its failure card", { lang: "en", scheme: "dark", width: 820 }, async ({ page, state, row, shot }) => {
  assert.match(await chip(page).innerText(), /^Internet access paused$/);
  assert.equal(await row.locator(".home-paused-text").innerText(), `Paused by hand, ${clock}`);
  await shot("home");
  await row.getByRole("button", { name: "Resume internet access" }).click();
  await row.getByRole("button", { name: "Checking" }).waitFor();
  await row.getByText("Checking proxy exit").waitFor();
  await shot("home-checking");
  fails(state.status);
  await page.locator(".failure-card", { hasText: "Network check failed" }).waitFor();
  await row.waitFor({ state: "detached" });
  assert.match(await chip(page).innerText(), /^Internet access closed/);
  assert.equal(await page.locator(".home-greeting-state").innerText(), "Internet access closed");
  await page.waitForTimeout(300);
  await shot("home-failed");
});

for (const lang of ["zh-CN", "en"]) run(`status bar: 恢复外网 is the popup's first item (${lang})`, { lang, scheme: lang === "en" ? "light" : "dark" }, async ({ page, state, checks, shot, row }) => {
  const words = lang === "en" ? { resume: "Resume internet access", checking: "Checking", waiting: "Checking…", allowed: "Internet access allowed" } : { resume: "恢复外网", checking: "正在检查", waiting: "正在检查…", allowed: "外网已放行" };
  await chip(page).click();
  const menu = page.locator(".status-network-menu"), item = menu.locator("button").first();
  assert.equal(await item.locator("span span").first().innerText(), words.resume);
  assert.equal(await item.locator("small").innerText(), clock);
  assert.equal(await page.evaluate(() => document.activeElement?.closest(".status-network-menu button") === document.querySelector(".status-network-menu button")), true);
  await shot("menu");
  const width = await menu.evaluate((node) => node.offsetWidth);
  const fits = () => menu.evaluate((node) => {
    const edge = node.getBoundingClientRect().right - 8;
    return [...node.querySelectorAll(".status-resume span, .status-resume small")].filter((part) => {
      const range = document.createRange();
      range.selectNodeContents(part);
      return range.getBoundingClientRect().right > edge || part.scrollWidth > part.clientWidth + 1;
    }).map((part) => part.textContent);
  });
  assert.deepEqual(await fits(), []);
  await page.keyboard.press("Escape");
  // The longest time: the day before, on a 12-hour clock.
  const yesterday = new Date(today);
  yesterday.setDate(yesterday.getDate() - 1);
  state.settings.clock_12_hour = true;
  paused(state.status, yesterday.toISOString());
  await page.reload();
  await chip(page).click();
  assert.match(await item.locator("small").innerText(), lang === "en" ? /^yesterday \d\d:\d\d\s[AP]M$/ : /^昨天 \d\d:\d\d\s[AP]M$/);
  assert.deepEqual(await fits(), []);
  assert.equal(await menu.evaluate((node) => node.offsetWidth), width);
  await shot("menu-yesterday");
  await item.click();
  await menu.waitFor({ state: "detached" });
  await chip(page).getByText(words.checking).waitFor({ timeout: 700 });
  await row.locator(".action-button[aria-busy]").waitFor();
  await page.waitForFunction((step) => document.querySelector(".home-paused-text")?.textContent !== step, words.waiting);
  passes(state.status);
  await chip(page).getByText(words.allowed).waitFor();
  await chip(page).click();
  assert.equal(await menu.locator(".status-resume").count(), 0);
  assert.equal(await menu.evaluate((node) => node.offsetWidth), width, "the popup changed its width");
  assert.equal(checks.length, 1);
});

run("browser: an address asks to resume, then opens", {}, async ({ page, state, checks, requests, openPage, prompt, shot }) => {
  await openPage();
  await prompt.waitFor();
  assert.equal(await prompt.getAttribute("aria-label"), "外网已暂停");
  assert.equal(await page.getByRole("dialog", { name: "网络与隔离检查" }).count(), 0);
  await prompt.getByText(`${clock} 手动暂停`).waitFor();
  await prompt.getByText(TARGET).waitFor();
  const [bar, box] = await Promise.all([page.locator(".browser-lane:not([hidden]) .address-bar").boundingBox(), prompt.evaluate((node) => ({ x: node.offsetLeft, y: node.offsetTop }))]);
  assert.ok(Math.abs(bar.x - box.x) <= 1 && box.y >= bar.y + bar.height && box.y <= bar.y + bar.height + 8, `under the address bar: ${JSON.stringify([bar, box])}`);
  assert.equal(await page.evaluate(() => document.activeElement?.textContent), "恢复外网");
  // The opening it needs over the environment's own picture (gpu-head.mjs).
  assert.equal(await page.evaluate(async () => {
    const { layerOf } = await import("/src/gpu-head.mjs");
    const modal = document.querySelector(".paused-prompt .modal").getBoundingClientRect();
    const hit = document.elementFromPoint(modal.left + modal.width / 2, modal.bottom - 4);
    const layer = layerOf(hit, document.querySelector(".browser-lane .pane-body"), (e) => getComputedStyle(e).position).getBoundingClientRect();
    return layer.left <= modal.left && layer.right >= modal.right && layer.top <= modal.top && layer.bottom >= modal.bottom;
  }), true);
  await shot("browse");
  await page.keyboard.press("Enter");
  await prompt.getByText(STEP).waitFor();
  assert.equal(await prompt.getAttribute("aria-label"), "正在检查");
  assert.equal(await prompt.locator("footer .primary").evaluate((button) => getComputedStyle(button).opacity), "1");
  await page.waitForTimeout(300);
  await shot("browse-checking");
  assert.equal(requests("/browser/navigate").length, 0);
  passes(state.status);
  await prompt.getByText("检查已通过").waitFor();
  await page.waitForTimeout(450);
  await shot("browse-passed");
  await prompt.waitFor({ state: "detached" });
  await page.waitForFunction(() => document.querySelector(".browser-lane:not([hidden]) .address-bar input")?.value === "https://www.example.org/news");
  assert.deepEqual(requests("/browser/navigate").map((request) => request.body), [{ id: "page-1", url: TARGET }]);
  assert.equal(checks.length, 1);
});

run("browser: not passed keeps the address, and the retry goes on to it", { lang: "en", scheme: "dark" }, async ({ page, state, checks, requests, openPage, prompt, shot }) => {
  await openPage();
  await prompt.getByRole("button", { name: "Resume internet access" }).click();
  await prompt.getByRole("button", { name: "Checking" }).waitFor();
  await page.waitForTimeout(1500);
  fails(state.status);
  await prompt.locator(".failure-card", { hasText: "Network check failed" }).waitFor();
  assert.equal(await prompt.getAttribute("aria-label"), "Internet access closed");
  await prompt.getByText(TARGET).waitFor();
  assert.equal(await page.evaluate(() => document.activeElement?.textContent), "Recheck");
  await page.waitForTimeout(300);
  await shot("browse-failed");
  await prompt.getByRole("button", { name: "Recheck" }).click();
  await prompt.getByRole("button", { name: "Checking" }).waitFor();
  await prompt.getByText(TARGET).waitFor();
  await page.waitForTimeout(1500);
  passes(state.status);
  await prompt.waitFor({ state: "detached" });
  await page.waitForFunction((url) => document.querySelector(".browser-lane:not([hidden]) .address-bar input")?.value === url, TARGET);
  assert.deepEqual(requests("/browser/navigate").map((request) => request.body), [{ id: "page-1", url: TARGET }]);
  assert.equal(checks.length, 2);
});

run("browser: 取消 and Esc only close the prompt", {}, async ({ page, state, checks, requests, openPage, prompt }) => {
  await openPage();
  await prompt.getByRole("button", { name: "取消", exact: true }).click();
  await prompt.waitFor({ state: "detached" });
  assert.equal(await page.locator(".browser-lane:not([hidden]) .address-bar input").inputValue(), TARGET);
  await page.waitForFunction(() => document.activeElement?.matches(".address-bar input"));
  await page.keyboard.press("Enter");
  await prompt.waitFor();
  await page.keyboard.press("Escape");
  await prompt.waitFor({ state: "detached" });
  // Enter still held down from the address bar does not resume.
  await page.waitForFunction(() => document.activeElement?.matches(".address-bar input"));
  await page.keyboard.down("Enter");
  await prompt.waitFor();
  await page.keyboard.down("Enter");
  await page.keyboard.up("Enter");
  await page.waitForTimeout(400);
  await page.keyboard.press("Escape");
  await prompt.waitFor({ state: "detached" });
  assert.equal(checks.length, 0);
  // Cancelled during the check: it goes on, and nothing opens after it.
  await page.waitForFunction(() => document.activeElement?.matches(".address-bar input"));
  await page.keyboard.press("Enter");
  await prompt.getByRole("button", { name: "恢复外网", exact: true }).click();
  await prompt.getByText(STEP).waitFor();
  await prompt.getByRole("button", { name: "取消", exact: true }).click();
  await prompt.waitFor({ state: "detached" });
  assert.equal(requests("/safety/close").length, 0);
  passes(state.status);
  await chip(page).getByText("外网已放行").waitFor();
  await page.waitForTimeout(1500);
  assert.equal(requests("/browser/navigate").length, 0, "opened after the prompt was cancelled");
  assert.equal(checks.length, 1);
});

for (const [how, leave] of [
  ["the page closed", (page, state) => { state.tabs = state.tabs.filter((tab) => tab.id !== "page-1"); state.active = "page-2"; }],
  // A command on the host brings its own page to the front.
  ["another page shown", (page, state) => { state.status.host_cli_browser = { id: "cli-1", tab: "page-2" }; }],
]) run(`browser: ${how} during the check, nothing opens`, {
  // Reading the tabs by polling, as when the event stream is down.
  prepare: (page) => page.route("**/api/browser/events", (route) => route.fulfill({ status: 503, body: "" })),
}, async ({ page, state, requests, openPage, prompt }) => {
  await openPage();
  await prompt.getByRole("button", { name: "恢复外网", exact: true }).click();
  await prompt.getByText(STEP).waitFor();
  leave(page, state);
  await prompt.waitFor({ state: "detached" });
  passes(state.status);
  await chip(page).getByText("外网已放行").waitFor();
  await page.waitForTimeout(1500);
  assert.equal(requests("/browser/navigate").length, 0);
});

run("browser: local addresses open, and a closure of its own keeps its way", {}, async ({ page, state, requests, openPage, prompt }) => {
  await openPage("http://localhost:3000/");
  await page.waitForFunction(() => document.querySelector(".browser-lane:not([hidden]) .address-bar input")?.value === "http://localhost:3000/");
  assert.equal(requests("/browser/navigate").length, 1);
  Object.assign(state.status, { network_paused: false, network_interruption: { reason: "宿主出口采样超时" } });
  delete state.status.network_paused_at;
  await chip(page).getByText("外网已关闭").waitFor();
  await openPage();
  await page.getByRole("dialog", { name: "网络与隔离检查" }).waitFor();
  assert.equal(await prompt.count(), 0);
  assert.equal(requests("/browser/navigate").length, 1);
});

run("网络与隔离检查: 恢复外网 is its main button", {}, async ({ page, state, checks, shot, row }) => {
  await chip(page).click();
  await page.locator(".status-network-menu").getByRole("button", { name: "网络检查", exact: true }).click();
  const panel = page.getByRole("dialog", { name: "网络与隔离检查" });
  assert.equal(await panel.locator(".safety-summary h3").innerText(), "外网已暂停");
  assert.equal(await panel.locator(".safety-summary.warning p").innerText(), `${clock} 手动暂停`);
  await page.waitForTimeout(250);
  await shot("safety");
  const main = panel.locator("footer .primary");
  assert.equal(await main.innerText(), "恢复外网");
  await main.evaluate((button) => { button.click(); button.click(); });
  await panel.locator(".safety-summary h3", { hasText: "正在检查" }).waitFor({ timeout: 700 });
  await panel.locator(".safety-summary", { hasText: STEP }).waitFor();
  assert.equal(await main.evaluate((button) => getComputedStyle(button).opacity), "1");
  passes(state.status);
  await panel.locator(".safety-summary h3", { hasText: "外网已放行" }).waitFor();
  await panel.getByRole("button", { name: "暂停外网", exact: true }).waitFor();
  assert.equal(checks.length, 1);
  await page.keyboard.press("Escape");
  await row.waitFor({ state: "detached", timeout: 5000 });
});

run("without a time only the name is said", { prepare: (page, state) => paused(state.status, "") }, async ({ page, row, openPage, prompt, shot }) => {
  assert.equal(await page.locator(".environment-status-line").innerText(), "外网已暂停");
  assert.equal(await row.locator(".home-paused-text").innerText(), "");
  await shot("home-no-time");
  await chip(page).click();
  assert.equal(await page.locator(".status-resume").innerText(), "恢复外网");
  await page.locator(".status-network-menu").getByRole("button", { name: "网络检查", exact: true }).click();
  const summary = page.locator(".safety-summary");
  assert.equal(await summary.locator("h3").innerText(), "外网已暂停");
  assert.equal(await summary.locator("p").count(), 0);
  await page.keyboard.press("Escape");
  await openPage();
  await prompt.waitFor();
  assert.doesNotMatch(await page.locator("body").innerText(), /手动|Invalid|NaN/);
  await shot("browse-no-time");
});

run("an environment that cannot be checked in place asks before it restarts", { prepare: (page, state) => { state.status.ready = false; } }, async ({ page, checks, requests, row }) => {
  const resume = row.getByRole("button", { name: "恢复外网", exact: true });
  await resume.click();
  const question = page.getByRole("dialog", { name: "重启并检查", exact: true });
  await question.getByText(/请确认你的工作已保存/).waitFor();
  await question.getByRole("button", { name: "取消", exact: true }).click();
  assert.equal(requests("/start").length, 0);
  assert.equal(await row.locator("button").innerText(), "恢复外网");
  await resume.click();
  await question.getByRole("button", { name: "重启并检查", exact: true }).click();
  await chip(page).getByText("外网已放行").waitFor();
  assert.equal(requests("/start").length, 1);
  assert.equal(checks.length, 0);
});

run("refused: the reason shows, and it can be asked again", {
  prepare: (page) => page.route("**/api/safety/check", (route) => route.fulfill({ status: 409, contentType: "text/plain; charset=utf-8", body: "另一个操作仍在进行，请稍候" })),
}, async ({ page, row }) => {
  await row.getByRole("button", { name: "恢复外网", exact: true }).click();
  await page.locator(".status-bar").getByText("另一个操作仍在进行，请稍候").waitFor();
  await row.getByRole("button", { name: "恢复外网", exact: true }).waitFor();
  assert.match(await chip(page).innerText(), /^外网已暂停/);
});

run("a check started elsewhere shows on the card too, and one called off is a pause again", {}, async ({ page, state, checks, row }) => {
  await row.waitFor();
  checking(state.status);
  await row.getByRole("button", { name: "检查中", exact: true }).waitFor();
  paused(state.status);
  Object.assign(state.status.job, { id: "check-" + jobs, kind: "safety", canceled: true, message: "已取消" });
  await row.getByRole("button", { name: "恢复外网", exact: true }).waitFor();
  assert.equal(checks.length, 0);
});

run("the workbench loses the backend during the check, and the network is paused again after it", {}, async ({ page, state, row }) => {
  let lost = false;
  await page.route("**/api/status", (route) => lost ? route.fulfill({ status: 502, contentType: "text/plain; charset=utf-8", body: "测试：连接中断" }) : route.fallback());
  await row.getByRole("button", { name: "恢复外网", exact: true }).click();
  await row.getByText(STEP).waitFor();
  lost = true;
  await page.getByRole("heading", { name: "工作台连接中断" }).waitFor();
  assert.match(await chip(page).innerText(), /外网状态待确认/);
  passes(state.status);
  lost = false;
  await row.getByRole("button", { name: "完成", exact: true }).waitFor();
  paused(state.status);
  await row.getByRole("button", { name: "恢复外网", exact: true }).waitFor();
  assert.match(await chip(page).innerText(), /^外网已暂停/);
});

run("browser: with nothing to check in place the restart is asked over the prompt", { prepare: (page, state) => { state.status.safety = {}; } }, async ({ page, requests, checks, openPage, prompt }) => {
  await openPage();
  await prompt.getByRole("button", { name: "恢复外网", exact: true }).click();
  const question = page.getByRole("dialog", { name: "重启环境并加载检测组件？", exact: true });
  await question.waitFor();
  await page.keyboard.press("Escape");
  await question.waitFor({ state: "detached" });
  await prompt.waitFor();
  assert.equal(requests("/start").length, 0);
  assert.equal(await prompt.locator("footer .primary").innerText(), "恢复外网");
  await prompt.getByRole("button", { name: "恢复外网", exact: true }).click();
  await question.getByRole("button", { name: "重启并检查", exact: true }).click();
  await prompt.waitFor({ state: "detached" });
  await page.waitForFunction((url) => document.querySelector(".browser-lane:not([hidden]) .address-bar input")?.value === url, TARGET);
  assert.deepEqual(requests("/browser/navigate").map((request) => request.body), [{ id: "page-1", url: TARGET }]);
  assert.deepEqual([requests("/start").length, checks.length], [1, 0]);
});

run("another operation: the button waits and says why", { prepare: (page, state) => { state.status.job = { id: "p-1", kind: "proxy-update", running: true, message: "正在更新订阅…" }; } }, async ({ row }) => {
  const button = row.locator("button");
  assert.equal(await button.innerText(), "恢复外网");
  assert.equal(await button.isDisabled(), true);
  assert.equal(await button.getAttribute("title"), "另一个操作仍在进行");
});

run("a stopping or stopped environment is not called paused", { prepare: (page, state) => {
  // A stop records a pause of its own, without a time.
  paused(state.status, "");
  state.status.job = { id: "stop-1", kind: "stop", running: true, message: "正在停止环境…" };
} }, async ({ page, state, row, traySays }) => {
  await traySays({ environment: "stopping", status: "停止中", network: "" });
  assert.equal(await page.getByText("外网已暂停").count(), 0);
  assert.equal(await row.count(), 0);
  Object.assign(state.status, { vm_running: false, ready: false, job: { id: "stop-1", kind: "stop", running: false } });
  await traySays({ environment: "stopped", status: "已停止", network: "" });
  assert.equal(await page.getByText("外网已暂停").count(), 0);
});

run("the time goes from today to yesterday at midnight", { prepare: async (page, state) => {
  const night = new Date();
  night.setHours(23, 59, 57, 0);
  const at = new Date(night);
  at.setHours(15, 20, 0, 0);
  paused(state.status, at.toISOString());
  await page.clock.install({ time: night });
} }, async ({ row }) => {
  await row.getByText("15:20 手动暂停", { exact: true }).waitFor();
  await row.getByText("昨天 15:20 手动暂停", { exact: true }).waitFor();
});

const failures = [];
let next = 0;
await Promise.all(Array.from({ length: 2 }, async () => {
  while (next < cases.length) {
    const failed = await play(cases[next++]);
    if (failed) failures.push(failed);
  }
}));
if (failures.length) throw new Error(`${failures.length} of ${cases.length} failed: ${failures.join("; ")}`);
console.log(`network paused smoke passed (${cases.length})`);
