// The workbench with external networking paused by hand, for its smokes
// (network-paused-smoke.mjs, paused-address-smoke.mjs): the states as the
// backend reports them, and the cases, two at a time.
// CAGE_SHOTS=<folder> saves screenshots there; ONLY=<text> runs the cases
// whose name holds it.
import assert from "node:assert/strict";
import fs from "node:fs/promises";
import { createWorkbench } from "./workbench-fixture.mjs";
import { startDisplay } from "./rfb-wire-fixture.mjs";

const shots = process.env.CAGE_SHOTS;
if (shots) await fs.mkdir(shots, { recursive: true });
const workspace = "/Users/shihao/.claude-cage-workspace";
export const later = () => new Date(Date.now() + 3600000).toISOString();
export const STEP = "正在检查代理出口和环境隔离…";
export const TARGET = "https://www.example.org/news";
// 15:20 today, or a minute ago when that is still to come.
export const today = new Date();
today.setHours(15, 20, 0, 0);
if (today > new Date()) today.setTime(Date.now() - 60000);
export const clock = today.toLocaleTimeString("en-GB", { hour: "2-digit", minute: "2-digit" });
export const FAILURE = { level: "error", lead: "联网检查未通过", reason: "原因是本次采样超时，未取得出口地址", next: "换一个节点", tools: ["recheck", "settings:network"] };
// What the backend suggests for a proxy that does not answer
// (internal/cage/safety_failure.go checkFailure): no 重新检测 among them.
export const PROXY_FAILURE = { level: "error", lead: "联网检查未通过", reason: "原因是终端检测通道未能确认", next: "重新应用节点", tools: ["reapply", "checklist", "diagnostics"] };

export const paused = (status, at = today.toISOString()) => {
  Object.assign(status, { network_paused: true, job: { id: "before", kind: "start", running: false },
    safety: { exit_ip: "203.0.113.24", gate: { mode: "closed", reason: "已手动暂停外网；离线终端和文件仍可使用", until: today.toISOString() } } });
  if (at) status.network_paused_at = at;
  else delete status.network_paused_at;
};
let jobs = 0;
export const checking = (status) => {
  Object.assign(status, { network_paused: false, job: { id: "check-" + ++jobs, kind: "safety", running: true, message: STEP } });
  delete status.network_paused_at;
  status.safety = { ...status.safety, gate: { mode: "checking", until: later() } };
};
export const passes = (status) => {
  Object.assign(status, { job: { ...status.job, running: false, message: "已完成" } });
  status.safety = { ...status.safety, gate: { mode: "open", until: later() } };
};
const closed = (status, reason) => { status.safety = { ...status.safety, gate: { mode: "closed", reason, until: today.toISOString() } }; };
export const fails = (status, failure = FAILURE) => {
  Object.assign(status, { job: { ...status.job, running: false, error: "本次采样超时", failure } });
  closed(status, "本次采样超时");
};
export const works = (status, kind, message) => { status.job = { id: kind + "-" + ++jobs, kind, running: true, message }; };
export const says = (status, message) => { status.job = { ...status.job, message }; };

// A restart of the environment, step by step as the backend goes through it
// (server.go start, runtime.go startEnvironmentDisk and
// stopEnvironmentContext): the request ends the pause; the environment and
// its browser stop; they come back, the pages under new ids; the check is the
// start's last step. While it is not ready every browser request is refused.
export const restart = {
  asked(status) {
    status.network_paused = false;
    delete status.network_paused_at;
    works(status, "start", "正在准备…");
  },
  stopping({ status }) {
    status.ready = false;
    closed(status, "环境正在停止");
    says(status, "正在停止环境…");
  },
  stopped({ status }) {
    status.vm_running = false;
    says(status, "正在验证代理出口…");
  },
  checking(state) {
    state.tabs = state.tabs.map((tab, index) => ({ ...tab, id: `again-${++jobs}-${index + 1}` }));
    state.active = state.tabs[0].id;
    Object.assign(state.status, { vm_running: true, ready: true });
    state.status.safety = { ...state.status.safety, gate: { mode: "checking", until: later() } };
    says(state.status, STEP);
  },
};

const cases = [];
const only = process.env.ONLY;
export const run = (name, options, scenario) => { if (!only || name.includes(only)) cases.push([name, options, scenario]); };
async function play([name, { lang = "zh-CN", scheme = "light", width = 1280, prepare, checked = checking, checkDelay = 150, screen = false }, scenario]) {
  const tray = [], checks = [];
  // screen: the environment's picture is there, and takes the keyboard.
  const display = screen ? await startDisplay(process.env.CAGE_UI_URL || "http://127.0.0.1:5198", { frameInterval: 200 }) : null;
  const fixture = await createWorkbench({
    ...(display && { url: display.url, mockWebSockets: false }),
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
        await new Promise((resolve) => setTimeout(resolve, checkDelay));
        checked(state.status);
        await route.fulfill({ json: state.status.job });
      });
      await page.route("**/api/start", async (route) => {
        state.requests.push({ path: "/start", method: "POST" });
        restart.asked(state.status);
        await route.fulfill({ json: state.status.job });
      });
      await page.route("**/api/browser/**", (route) => {
        const id = route.request().url().endsWith("/browser/navigate") ? route.request().postDataJSON().id : "";
        if (state.status.ready && (!id || state.tabs.some((tab) => tab.id === id))) return route.fallback();
        return route.fulfill({ status: 409, contentType: "text/plain; charset=utf-8", body: state.status.ready ? "标签页已关闭" : "环境尚未就绪" });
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
  const navigated = () => requests("/browser/navigate").map((request) => request.body);
  // The address opened, once, in the page id.
  const opened = async (id) => {
    for (let tries = 0; tries < 120 && !navigated().length; tries++) await page.waitForTimeout(100);
    assert.deepEqual(navigated(), [{ id, url: TARGET }]);
    await page.waitForFunction((url) => document.querySelector(".browser-lane:not([hidden]) .address-bar input")?.value === url, TARGET);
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
    await scenario({ ...fixture, checks, requests, navigated, opened, traySays, openPage, shot, row: page.locator(".home-paused"), prompt: page.locator(".paused-prompt .modal") });
    assert.deepEqual(errors, []);
    console.log("PASS: " + name);
    return "";
  } catch (error) {
    console.log(`FAIL: ${name}\n  ${error.message.split("\n").slice(0, 6).join("\n  ")}`);
    if (process.env.CAGE_FAIL_SHOTS) await page.screenshot({ path: `${process.env.CAGE_FAIL_SHOTS}/fail-${name.replace(/\W+/g, "-").slice(0, 60)}.png` }).catch(() => {});
    return name;
  } finally {
    await browser.close();
    await display?.close();
  }
}

export const chip = (page) => page.locator(".status-network");
export const focusedText = (page) => page.evaluate(() => document.activeElement?.closest("button")?.textContent || document.activeElement?.tagName);

export async function runCases(title) {
  const failures = [];
  let next = 0;
  await Promise.all(Array.from({ length: 2 }, async () => {
    while (next < cases.length) {
      const failed = await play(cases[next++]);
      if (failed) failures.push(failed);
    }
  }));
  if (failures.length) throw new Error(`${failures.length} of ${cases.length} failed: ${failures.join("; ")}`);
  console.log(`${title} smoke passed (${cases.length})`);
}
