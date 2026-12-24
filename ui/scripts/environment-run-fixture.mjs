// The workbench through starts, stops and ends of the environment, for its
// smokes (start-steps-smoke.mjs, environment-trouble-smoke.mjs,
// resume-after-restart-smoke.mjs, reopen-in-place-smoke.mjs,
// reopen-split-smoke.mjs, new-terminal-in-front-smoke.mjs): the status, the
// job and the terminals as the backend reports them on the way.
// CAGE_SHOTS=<folder> saves screenshots there; ONLY=<text> runs the cases
// whose name holds it.
import assert from "node:assert/strict";
import fs from "node:fs/promises";
import { createWorkbench } from "./workbench-fixture.mjs";

const shots = process.env.CAGE_SHOTS;
if (shots) await fs.mkdir(shots, { recursive: true });
export const workspace = "/Users/shihao/.claude-cage-workspace";
export const SESSION = "12345678-1234-4321-aaaa-123456789001";
const later = () => new Date(Date.now() + 3600000).toISOString();
const text = (body, status = 400) => ({ status, contentType: "text/plain; charset=utf-8", body });

// What a start that failed says (internal/workbench environment_failure.go).
export const START_FAILURE = { level: "error", lead: "启动环境失败", reason: "卡在启动虚拟机，原因未识别", raw: "exit status 1", next: "重试启动", tools: ["start", "log", "diagnostics"], unknown: true };
export const LOST_FAILURE = { level: "error", lead: "启动环境失败", reason: "卡在启动浏览器，原因是浏览器连接未就绪（9 秒）", next: "重试启动", tools: ["start", "log"] };
const joined = (failure) => `${failure.lead}，${failure.reason}。解决建议：${failure.next}。`;

let jobs = 0;
// The environment as runtime.go and jobs.go go through it. The virtual
// machine counts as running once its host agent does, early in the boot;
// ready turns true when the browser answered; the network check is last. A
// stop ends every terminal and leaves it listed, closed.
function machine(state) {
  const sockets = new Map();
  let began = 0, stepped = 0, spoke = 0;
  const { status } = state;
  const env = {
    sockets,
    // ago: how long the step has been going on already, for one that takes long.
    say(message, stage, ago = 0) {
      stepped = spoke = Date.now() - ago;
      status.job = { ...status.job, message, stage };
    },
    begin(kind, stage) {
      began = Date.now();
      status.job = { id: `${kind}-${++jobs}`, kind, running: true, initiator: "desktop" };
      env.say("正在准备…", stage);
      return status.job;
    },
    end(more = {}) {
      status.job = { ...status.job, running: false, message: more.error ? "启动环境失败" : "已完成", stage: more.error ? "启动环境失败" : "", ...more };
    },
    fail(failure) { env.end({ error: joined(failure), failure }); },
    job: () => status.job?.id ? { ...status.job, elapsed_ms: Date.now() - began,
      ...(status.job.running && { quiet_ms: Date.now() - spoke, stage_ms: Date.now() - stepped }) } : status.job,
    verifying: () => env.say("正在验证代理出口…", "验证出口"),
    booting(ago) { env.say("正在启动虚拟机…", "启动环境", ago); status.vm_running = true; delete status.vm_end; },
    connecting: (ago) => env.say("正在连接浏览器…", "启动浏览器", ago),
    checking() {
      env.say("正在检查代理出口和环境隔离…", "检查网络");
      state.tabs = (env.saved || []).map((tab) => ({ ...tab, id: `again-${++jobs}` }));
      state.active = state.tabs[0]?.id || "";
      Object.assign(status, { ready: true, safety: { gate: { mode: "checking", until: later() } } });
    },
    open() { status.safety = { gate: { mode: "open", until: later() } }; env.end(); },
    // The stop of a running environment, the job already under way.
    stopping() { env.say("正在停止环境…", "停止环境"); },
    disconnect() {
      status.ready = false;
      status.safety = { gate: { mode: "closed", reason: "环境正在停止", until: new Date().toISOString() } };
      for (const terminal of state.terminals) env.leave(terminal.id);
    },
    // A terminal whose program ended: its stream says so, then closes.
    leave(id) {
      state.terminals.find((item) => item.id === id).closed = true;
      const socket = sockets.get(id);
      sockets.delete(id);
      socket?.send(JSON.stringify({ type: "exit" }));
      socket?.close();
    },
    // An ended terminal off the list: put away in another window, closed
    // after its program left, or by a Cage lite that takes the ended one away
    // before it makes the next.
    drop(id) { state.terminals = state.terminals.filter((item) => item.id !== id); },
    down() {
      env.saved = state.tabs.length ? state.tabs : env.saved;
      state.tabs = []; state.active = "";
      Object.assign(status, { ready: false, vm_running: false });
    },
    // It ended without being asked: the streams break, with no word of an
    // exit, and the record of the end is there a moment later.
    crash(end) {
      status.ready = false;
      for (const terminal of state.terminals) terminal.closed = true;
      for (const socket of sockets.values()) socket.close();
      sockets.clear();
      env.down();
      status.vm_end = { time: new Date().toISOString(), ...end };
    },
    async whole(page, kind = "start") {
      if (status.job?.kind !== kind || !status.job.running) env.begin(kind, "启动环境");
      env.verifying(); await page.waitForTimeout(700);
      env.booting(); await page.waitForTimeout(2200);
      env.connecting(); await page.waitForTimeout(500);
      env.checking(); await page.waitForTimeout(1600);
      env.open();
    },
  };
  return env;
}

const cases = [];
const only = process.env.ONLY;
export const run = (name, options, scenario) => { if (!only || name.includes(only)) cases.push([name, options, scenario]); };
// opens(count, env) and creates(count, env): what happens before a session's
// terminal or a new one is on the list; its text, if any, refuses the request.
// The session's ended terminal leaves the list as the new one comes
// (terminal_service.go createTerminalLocked). listed(env): what happens
// between that and the answer.
async function play([name, { lang = "zh-CN", scheme = "light", width = 1280, height = 820, running = false, terminals = [], opens, creates, listed, prepare }, scenario]) {
  let env;
  const fixture = await createWorkbench({
    viewport: { width, height }, mockWebSockets: false,
    // Without WebGL the terminal's rows are text in the page.
    launchOptions: { args: ["--disable-webgl", "--disable-3d-apis"] },
    clientContext: { mode: "local", connection_id: "local", client_platform: "windows", server_platform: "windows", connection: { state: "disconnected" } },
    cliRequest: async (route, path) => {
      const { state } = env;
      if (path === `/cli/sessions/${SESSION}/open`) {
        env.opened = (env.opened || 0) + 1;
        const terminal = { id: `term-again-${env.opened}`, title: "整理发布说明", kind: "claude", workspace, cli_session_id: SESSION };
        const refused = await opens?.(env.opened, env);
        if (refused) return route.fulfill(text(refused, 409));
        state.terminals = [...state.terminals.filter((item) => item.cli_session_id !== SESSION), terminal];
        await listed?.(env);
        return route.fulfill({ json: { id: SESSION, desktop_terminal_id: terminal.id } });
      }
      if (path.endsWith("/account")) return route.fulfill({ json: { session: { id: path.split("/")[3] }, supported: false, candidates: [] } });
      return route.fulfill({ json: { sessions: path === "/cli/sessions" ? [
        { id: SESSION, workspace, title: "整理发布说明", updated_at: new Date(Date.now() - 600000).toISOString(), revision: 1 },
      ] : [], notice: "" } });
    },
    async beforeNavigate(page, state) {
      env = Object.assign(machine(state), { state });
      page.setDefaultTimeout(12000);
      await page.emulateMedia({ colorScheme: scheme });
      await page.addInitScript(() => Object.defineProperty(navigator, "platform", { get: () => "Win32" }));
      state.language = { language: lang, active: lang, system: "zh-CN" };
      state.status.job = { id: "before", kind: "start", running: false, message: "已完成" };
      Object.assign(state.status, { local_vm_storage: true, location: { ip: "203.0.113.24", country: lang === "en" ? "United States" : "美国", city: lang === "en" ? "Los Angeles" : "洛杉矶" } });
      delete state.account.guest_system;
      state.terminals = terminals.map((terminal) => ({ kind: "shell", workspace, title: "终端", ...terminal }));
      state.tabs = [{ id: "page-1", kind: "web", url: "https://docs.example.com/guide", title: "Guide" }];
      state.active = "page-1";
      if (running) Object.assign(state.status, { ready: true, vm_running: true, safety: { gate: { mode: "open", until: later() } } });
      else env.down();
      await page.route("**/api/status", (route) => route.fulfill({ json: { ...state.status, workspace: state.settings.workspace, job: env.job() } }));
      await page.route("**/api/environment/guest-systems", (route) => route.fulfill({ json: { fresh: false, available: false } }));
      await page.route("**/api/desktop-instances", (route) => route.fulfill({ json: { supported: false, instances: [] } }));
      await page.route("**/api/claude-desktop", (route) => state.status.vm_running
        ? route.fulfill({ json: { installed: true, running: false } }) : route.fulfill(text("请先启动环境", 409)));
      await page.route("**/api/start", (route) => {
        env.starts = (env.starts || 0) + 1;
        return route.fulfill({ json: { id: env.begin("start", "启动环境").id } });
      });
      await page.route("**/api/stop", (route) => { env.begin("stop", "停止环境"); env.stopping(); return route.fulfill({ json: { id: state.status.job.id } }); });
      await page.route("**/api/browser/**", (route) => state.status.ready || route.request().url().endsWith("/events") ? route.fallback() : route.fulfill(text("环境尚未就绪", 409)));
      await page.route("**/api/terminals", async (route) => {
        if (route.request().method() !== "POST") { env.lists = (env.lists || 0) + 1; return route.fallback(); }
        env.created = [...(env.created || []), route.request().postDataJSON()];
        const terminal = { id: `term-new-${env.created.length}`, title: "终端", kind: "shell", workspace: route.request().postDataJSON().workspace };
        const refused = await creates?.(env.created.length, env);
        if (refused) return route.fulfill(text(refused, 409));
        state.terminals.push(terminal);
        return route.fulfill({ json: terminal });
      });
      await page.routeWebSocket("**/api/**", (socket) => {
        const id = /\/terminals\/([^/]+)\//.exec(new URL(socket.url()).pathname)?.[1];
        const terminal = state.terminals.find((item) => item.id === id);
        if (!terminal) return socket.close();
        // The kept output, then for one that ended, its end.
        const output = Buffer.from("~/design-lab $ npm test\r\n");
        socket.send(JSON.stringify({ type: "history", offset: 0, size: output.length, reset: true }));
        socket.send(output);
        if (terminal.closed) { socket.send(JSON.stringify({ type: "exit" })); return socket.close(); }
        env.sockets.set(id, socket);
      });
      await prepare?.(page, env);
    },
  });
  const { page, state, browser, errors } = fixture;
  if (process.env.CAGE_CONSOLE) page.on("console", (message) => { if (message.type() === "error") console.log(message.text()); });
  const tag = `${lang === "en" ? "en" : "zh"}-${scheme}-${width}`;
  const shot = (label) => shots && page.screenshot({ path: `${shots}/run-${label}-${tag}.png` });
  const shows = async (locator, what) => {
    try { await locator.first().waitFor(); }
    catch { throw new Error("not shown: " + what); }
  };
  const gone = async (locator, what) => {
    try { await locator.first().waitFor({ state: "hidden" }); }
    catch { throw new Error("still shown: " + what); }
  };
  try {
    await page.locator(".startup-splash").waitFor({ state: "detached" });
    await scenario({ ...fixture, env, state, shot, shows, gone,
      home: page.locator(".welcome"), card: page.locator(".failure-card"), bar: page.locator(".status-message"),
      crab: (scope = ".welcome") => page.locator(`${scope} .cage-mark`).first().getAttribute("data-crab-mood"),
      openBrowser: () => page.locator(".workspace-sidebar .sidebar-browser-row .sidebar-link").first().click(),
      openDesktop: () => page.getByRole("button", { name: /^Claude Desktop/ }).first().click(),
      openTab: (id) => page.locator(`.workspace-sidebar [data-tab-id="terminal:${id}"] button`).first().click() });
    assert.deepEqual(errors, []);
    console.log("PASS: " + name);
    return "";
  } catch (error) {
    console.log(`FAIL: ${name}\n  ${error.message.split("\n").slice(0, 6).join("\n  ")}`);
    if (process.env.CAGE_FAIL_SHOTS) await page.screenshot({ path: `${process.env.CAGE_FAIL_SHOTS}/fail-${name.replace(/[^\w-]+/g, "-").slice(0, 60)}.png` }).catch(() => {});
    return name;
  } finally {
    await browser.close();
  }
}

export const wait = (ms) => new Promise((resolve) => setTimeout(resolve, ms));
// The terminal list asked for after this, at most 3 s later, and shown.
export const listRead = async (env, shown = 500) => {
  const before = env.lists || 0;
  for (let waited = 0; env.lists === before && waited < 8000; waited += 20) await wait(20);
  assert.notEqual(env.lists, before, "the terminal list is not read any more");
  await wait(shown);
};
// opens of a backend that takes the ended terminal t1 off the list before it
// makes the next, as a Cage lite on another host may, with a reading of the
// list in between.
export const early = (after = "") => async (count, env) => { env.drop("t1"); await listRead(env); return typeof after === "function" ? after(count) : after; };
export const lane = (page) => page.locator(".terminal-lane:not([hidden])");
export const plain = (page) => page.getByRole("menuitem", { name: "普通终端", exact: true });
// The panes on screen, left to right: terminal, share of the width in
// percent, * for the one with the keyboard.
export const panes = (page) => page.evaluate(() => {
  const shown = [...document.querySelectorAll("[data-terminal-pane]:not([hidden])")].map((pane) => ({ pane, box: pane.getBoundingClientRect() }));
  const all = document.querySelector(".workspace").getBoundingClientRect().width;
  return shown.sort((a, b) => a.box.left - b.box.left).map(({ pane, box }) =>
    `${pane.dataset.terminalPane.replace("terminal:", "")} ${Math.round(100 * box.width / all)}${pane.dataset.focused === "true" ? "*" : ""}`);
});
// Every arrangement of them, watched all the while.
export const watchPanes = (page) => page.evaluate(() => {
  window.arrangements = [];
  window.watching = setInterval(() => {
    const at = [...document.querySelectorAll("[data-terminal-pane]:not([hidden])")].map((pane) => pane.dataset.terminalPane.replace("terminal:", "")).sort().join(" ")
      || (document.querySelector(".welcome") ? "home" : document.querySelector(".browser-lane:not([hidden])") ? "browser" : "nothing");
    if (window.arrangements.at(-1) !== at) window.arrangements.push(at);
  }, 20);
});
export const arrangements = (page) => page.evaluate(() => { clearInterval(window.watching); return window.arrangements; });

export async function runCases(title) {
  const failures = [];
  for (const item of cases) {
    const failed = await play(item);
    if (failed) failures.push(failed);
  }
  if (failures.length) throw new Error(`${failures.length} of ${cases.length} failed: ${failures.join("; ")}`);
  console.log(`${title} smoke passed (${cases.length})`);
}
