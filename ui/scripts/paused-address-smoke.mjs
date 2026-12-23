// An address opened while external networking is paused, on its way to the
// page: through a repair from the failure card, under another dialog, and
// through a restart of the environment, which brings the browser's pages back
// under new ids (src/paused-network.jsx PausedPrompt, src/network-pause.mjs
// promptPage).
// CAGE_SHOTS, ONLY: network-paused-fixture.mjs.
import assert from "node:assert/strict";
import { chip, fails, focusedText, later, passes, PROXY_FAILURE, restart, run, runCases, says, STEP, TARGET, works } from "./network-paused-fixture.mjs";

// What the prompt shows from now on, frame by frame: its title, its main
// button while that works, and whether the keyboard is in the prompt.
const watchPrompt = (page) => page.evaluate(() => {
  window.__prompt = [];
  const look = () => {
    const prompt = document.querySelector(".paused-prompt .modal");
    if (prompt) {
      const button = prompt.querySelector(".primary"), working = button?.getAttribute("aria-busy") === "true";
      const seen = { title: prompt.getAttribute("aria-label"), working, faded: Boolean(button) && getComputedStyle(button).opacity !== "1", focus: prompt.contains(document.activeElement) };
      if (JSON.stringify(window.__prompt.at(-1)) !== JSON.stringify(seen)) window.__prompt.push(seen);
    }
    requestAnimationFrame(look);
  };
  look();
});
const watched = (page) => page.evaluate(() => window.__prompt.splice(0));

// 恢复外网 from an address, and a check that ends with failure.
const failedPrompt = async ({ state, openPage, prompt }, failure) => {
  await openPage();
  await prompt.getByRole("button", { name: "恢复外网", exact: true }).click();
  await prompt.getByText(STEP).waitFor();
  fails(state.status, failure);
  await prompt.locator(".failure-card").waitFor();
};
// From a repair's click to the open network the main button works and keeps
// its colour, and the keyboard stays in the prompt.
const keptGoing = async (page, titles) => {
  const seen = await watched(page), going = seen.filter((state) => state.title !== "外网已放行");
  assert.deepEqual(going.filter((state) => !state.working || state.faded || !state.focus), [], JSON.stringify(seen));
  assert.deepEqual([...new Set(going.map((state) => state.title))], titles);
};

run("browser: the suggested repair is the main button, shows its step to the end, and the address opens", { prepare: (page, state) =>
  page.route("**/api/proxy/route", async (route) => {
    works(state.status, "proxy", "正在验证节点配置…");
    await route.fulfill({ json: state.status.job });
  }) }, async (it) => {
  const { page, state, opened, checks, prompt, shot } = it;
  await failedPrompt(it, PROXY_FAILURE);
  const tools = prompt.locator(".failure-card-steps button");
  assert.deepEqual(await tools.allInnerTexts(), ["重新应用", "重新检测", "查看检查清单", "导出诊断包"]);
  assert.deepEqual(await tools.evaluateAll((buttons) => buttons.map((button) => button.classList.contains("primary"))), [true, false, false, false]);
  assert.equal(await focusedText(page), "重新应用");
  await page.waitForTimeout(300);
  await shot("repair-offered");
  await page.keyboard.press("Enter");
  await prompt.getByRole("button", { name: "应用中", exact: true }).waitFor();
  await watchPrompt(page);
  await prompt.getByText("正在验证节点配置…", { exact: true }).waitFor();
  assert.equal(await focusedText(page), "应用中");
  await page.keyboard.press("Enter");
  says(state.status, "正在应用内置代理节点…");
  await prompt.getByText("正在应用内置代理节点…", { exact: true }).waitFor();
  await prompt.getByText(TARGET).waitFor();
  await page.waitForTimeout(300);
  await shot("repair-working");
  state.status.safety.gate = { mode: "checking", until: later() };
  says(state.status, STEP);
  await prompt.getByText(STEP).waitFor();
  await prompt.getByRole("button", { name: "检查中", exact: true }).waitFor();
  passes(state.status);
  await prompt.waitFor({ state: "detached" });
  await opened("page-1");
  await keptGoing(page, ["外网已关闭", "正在检查"]);
  assert.equal(checks.length, 1, "the repair's own check, no other");
});

run("browser: a repair of two jobs keeps its step between them, and its failure has the keyboard", { lang: "en", scheme: "dark", width: 820, checkDelay: 2500, prepare: (page, state) =>
  page.route("**/api/settings", async (route) => {
    if (route.request().method() !== "POST") return route.fallback();
    works(state.status, "settings", "正在验证新出口，现有环境保持运行…");
    await route.fulfill({ json: state.status.job });
  }) }, async ({ page, state, checks, navigated, openPage, prompt, shot }) => {
  await openPage();
  await prompt.getByRole("button", { name: "Resume internet access" }).click();
  await prompt.getByRole("button", { name: "Checking" }).waitFor();
  await page.waitForFunction(() => !document.querySelector(".paused-prompt-state")?.textContent.startsWith("Checking…"));
  fails(state.status, { level: "error", lead: "联网检查未通过", reason: "原因是出口网卡不可用", next: "改回自动", tools: ["interface-auto", "settings:network"] });
  const repair = prompt.locator(".failure-card button.primary");
  await repair.waitFor();
  await repair.click();
  await repair.and(page.locator("[aria-busy]")).waitFor();
  await watchPrompt(page);
  await prompt.locator("footer .primary", { hasText: "Applying" }).waitFor();
  await page.waitForTimeout(300);
  await shot("repair-working");
  Object.assign(state.status.job, { running: false, message: "设置已应用", settings_saved: true });
  // The check is sent, and takes a while to be taken.
  while (checks.length < 2) await page.waitForTimeout(50);
  await page.waitForTimeout(2300);
  await prompt.locator("footer .primary", { hasText: "Checking" }).waitFor();
  const seen = await watched(page);
  assert.deepEqual(seen.filter((state) => !state.working || state.faded || !state.focus), [], JSON.stringify(seen));
  await page.waitForTimeout(1600);
  fails(state.status, PROXY_FAILURE);
  await prompt.locator(".failure-card", { hasText: "Apply the node again" }).waitFor();
  assert.equal(await focusedText(page), "Reapply");
  assert.deepEqual(navigated(), []);
});

run("browser: a job started elsewhere shows its step, and a button that waits leaves the keyboard to 取消", {}, async (it) => {
  const { page, state, openPage, prompt } = it;
  await openPage();
  await prompt.waitFor();
  assert.equal(await focusedText(page), "恢复外网");
  works(state.status, "proxy-update", "正在下载节点订阅…");
  await page.waitForFunction(() => document.querySelector(".paused-prompt footer .primary")?.disabled);
  await page.waitForTimeout(100);
  assert.equal(await focusedText(page), "取消");
  state.status.job = { ...state.status.job, running: false, message: "已完成" };
  await page.waitForFunction(() => !document.querySelector(".paused-prompt footer .primary")?.disabled);
  await prompt.getByRole("button", { name: "恢复外网", exact: true }).click();
  await prompt.getByText(STEP).waitFor();
  fails(state.status, PROXY_FAILURE);
  await prompt.locator(".failure-card").waitFor();
  works(state.status, "proxy-update", "正在下载节点订阅…");
  await prompt.getByText("正在下载节点订阅…").waitFor();
  await prompt.getByRole("button", { name: "更新中", exact: true }).waitFor();
  assert.equal(await focusedText(page), "更新中");
  state.status.job = { ...state.status.job, running: false, message: "已完成" };
  await prompt.getByRole("button", { name: "重新检测", exact: true }).waitFor();
  assert.equal(await focusedText(page), "重新检测");
});

run("browser: a check passed under another dialog leaves the keyboard there, then the page gets it", { screen: true, scheme: "dark" }, async (it) => {
  const { page, state, opened, prompt, shot } = it;
  await page.route("**/api/vnc-credentials", (route) => route.fulfill({ json: { password: "fixture", display_scale: 1 } }));
  await failedPrompt(it, PROXY_FAILURE);
  await prompt.getByRole("button", { name: "查看检查清单", exact: true }).click();
  const panel = page.getByRole("dialog", { name: "网络与隔离检查" });
  const inPanel = () => page.evaluate(() => Boolean(document.activeElement?.closest('[aria-label="网络与隔离检查"]')));
  await panel.locator("footer .primary").click();
  await panel.locator(".safety-summary h3", { hasText: "正在检查" }).waitFor();
  assert.equal(await inPanel(), true);
  await page.evaluate(() => {
    window.__left = [];
    document.addEventListener("focusin", (event) => { if (!event.target.closest('[aria-label="网络与隔离检查"]')) window.__left.push(event.target.className); });
  });
  passes(state.status);
  await opened("page-1");
  // The picture is there, ready for the keyboard.
  await page.locator(".browser-lane .remote-canvas canvas").waitFor();
  await page.waitForTimeout(1200);
  assert.equal(await inPanel(), true, "the page took the keyboard from the dialog above it");
  assert.deepEqual(await page.evaluate(() => window.__left), []);
  await shot("under-dialog");
  await page.keyboard.press("Escape");
  await panel.waitFor({ state: "detached" });
  await page.waitForFunction(() => document.activeElement?.closest(".browser-lane .pane-body"), null, { timeout: 2000 });
});

const noGate = (page, state) => { state.status.safety = {}; };
// 恢复外网 in the prompt, and 重启并检查 on the question over it.
const confirmRestart = async ({ page, openPage, prompt }) => {
  await openPage();
  await prompt.getByRole("button", { name: "恢复外网", exact: true }).click();
  await page.getByRole("dialog", { name: "重启环境并加载检测组件？", exact: true }).getByRole("button", { name: "重启并检查", exact: true }).click();
};
const veil = (page, title) => page.locator(".environment-veil h2", { hasText: title }).waitFor();
// The environment goes down and comes back to its check.
const goesDown = async ({ page, state, prompt }) => {
  restart.stopping(state);
  await veil(page, "正在启动环境");
  await prompt.waitFor({ state: "detached" });
  restart.stopped(state);
  await page.locator(".browser-held").waitFor();
};

run("browser: the restart asked over the prompt, and the address opens in the page that came back", { prepare: noGate }, async (it) => {
  const { page, state, requests, navigated, opened, checks, openPage, prompt, shot } = it;
  await openPage();
  await prompt.getByRole("button", { name: "恢复外网", exact: true }).click();
  const question = page.getByRole("dialog", { name: "重启环境并加载检测组件？", exact: true });
  await question.waitFor();
  await page.keyboard.press("Escape");
  await question.waitFor({ state: "detached" });
  await prompt.waitFor();
  assert.equal(requests("/start").length, 0);
  assert.equal(await prompt.locator("footer .primary").innerText(), "恢复外网");
  await prompt.getByRole("button", { name: "取消", exact: true }).click();
  await prompt.waitFor({ state: "detached" });
  await confirmRestart(it);
  await prompt.getByRole("button", { name: "检查中", exact: true }).waitFor();
  await goesDown(it);
  await page.waitForTimeout(400);
  await shot("restart-down");
  assert.equal(navigated().length, 0);
  restart.checking(state);
  // Back under the bar of the page that came back, with the address.
  await prompt.getByText(STEP).waitFor();
  await prompt.getByText(TARGET).waitFor();
  assert.equal(await prompt.getAttribute("aria-label"), "正在检查");
  assert.equal(await focusedText(page), "检查中");
  const [bar, box] = await Promise.all([page.locator(".browser-lane:not([hidden]) .address-bar").boundingBox(), prompt.evaluate((node) => ({ x: node.offsetLeft, y: node.offsetTop }))]);
  assert.ok(Math.abs(bar.x - box.x) <= 1 && box.y >= bar.y + bar.height && box.y <= bar.y + bar.height + 8, `under the address bar: ${JSON.stringify([bar, box])}`);
  await page.waitForTimeout(400);
  await shot("restart-back");
  passes(state.status);
  await prompt.waitFor({ state: "detached" });
  await opened(state.active);
  assert.notEqual(state.active, "page-1");
  assert.deepEqual([requests("/start").length, checks.length], [1, 0]);
});

run("browser: a restart over before it is seen still opens the address in the new page", { prepare: async (page, state) => {
  noGate(page, state);
  // The list of the pages takes a while after the environment is back.
  await page.route("**/api/browser/tabs", async (route) => {
    if (state.slowTabs) await new Promise((resolve) => setTimeout(resolve, 2500));
    return route.fallback();
  });
} }, async (it) => {
  const { state, opened } = it;
  await confirmRestart(it);
  await goesDown(it);
  state.slowTabs = true;
  restart.checking(state);
  passes(state.status);
  await opened(state.active);
});

for (const [how, leave] of [
  ["another page opened while the environment restarts", async ({ page, state }) => {
    await page.locator(".workspace-sidebar").getByRole("button", { name: "Claude 账号管理", exact: false }).first().click();
    await page.locator(".browser-held").waitFor({ state: "hidden" });
    restart.checking(state);
  }],
  ["the environment stopped during the restart", async ({ page, state }) => {
    // As POST /stop does: the start is called off and a pause of its own recorded.
    state.status.network_paused = true;
    works(state.status, "stop", "正在停止环境…");
    await veil(page, "正在停止环境");
    Object.assign(state.status.job, { running: false, message: "已完成" });
    await veil(page, "环境已停止");
    // Started again later, on its own.
    restart.asked(state.status);
    await veil(page, "正在启动环境");
    restart.checking(state);
  }],
  ["取消 once the environment is back", async ({ state, prompt }) => {
    restart.checking(state);
    await prompt.getByText(STEP).waitFor();
    await prompt.getByRole("button", { name: "取消", exact: true }).click();
    await prompt.waitFor({ state: "detached" });
  }],
]) run(`browser: ${how}, nothing opens`, { prepare: noGate }, async (it) => {
  const { page, state, navigated, prompt } = it;
  await confirmRestart(it);
  await goesDown(it);
  await leave(it);
  await page.waitForTimeout(1600);
  passes(state.status);
  await chip(page).getByText("外网已放行").waitFor();
  await page.waitForTimeout(1800);
  assert.equal(await prompt.count(), 0);
  assert.deepEqual(navigated(), []);
});

run("browser: a restart whose check does not pass brings the prompt back with the address", { prepare: noGate, scheme: "dark" }, async (it) => {
  const { page, state, opened, checks, prompt, shot } = it;
  await confirmRestart(it);
  await goesDown(it);
  restart.checking(state);
  fails(state.status, PROXY_FAILURE);
  await prompt.locator(".failure-card", { hasText: "终端检测通道未能确认" }).waitFor();
  await prompt.getByText(TARGET).waitFor();
  await page.waitForTimeout(300);
  await shot("restart-failed");
  await prompt.getByRole("button", { name: "重新检测", exact: true }).click();
  await prompt.getByText(STEP).waitFor();
  passes(state.status);
  await opened(state.active);
  assert.equal(checks.length, 1);
});

run("browser: 重启环境 on the failure card opens the address after it", { prepare: async (page, state) => {
  await page.route("**/api/stop", async (route) => {
    // server.go stop: a pause of its own, then the job.
    state.status.network_paused = true;
    works(state.status, "stop", "正在停止环境…");
    Object.assign(state.status, { ready: false });
    await route.fulfill({ json: state.status.job });
  });
} }, async ({ page, state, opened, requests, openPage, prompt }) => {
  await openPage();
  await prompt.getByRole("button", { name: "恢复外网", exact: true }).click();
  await prompt.getByText(STEP).waitFor();
  fails(state.status, { level: "error", lead: "重新检测失败", reason: "原因是隔离浏览器重启后仍未就绪", next: "重启环境后再检测", tools: ["restart"] });
  await prompt.getByRole("button", { name: "重启环境", exact: true }).click();
  await page.getByRole("dialog", { name: "重启环境？", exact: true }).getByRole("button", { name: "重启环境", exact: true }).click();
  await veil(page, "正在停止环境");
  await prompt.waitFor({ state: "detached" });
  Object.assign(state.status, { vm_running: false });
  Object.assign(state.status.job, { running: false, message: "已完成" });
  await veil(page, "正在启动环境");
  assert.equal(requests("/start").length, 1);
  restart.checking(state);
  await prompt.getByText(TARGET).waitFor();
  passes(state.status);
  await opened(state.active);
});

run("browser: a check that restarts the environment's browser opens the address in the page that came back", {
  // The event stream breaks with the browser: the pages are read by polling.
  prepare: (page) => page.route("**/api/browser/events", (route) => route.fulfill({ status: 503, body: "" })),
}, async ({ page, state, opened, openPage, prompt }) => {
  await openPage();
  await prompt.getByRole("button", { name: "恢复外网", exact: true }).click();
  await prompt.getByText(STEP).waitFor();
  restart.checking(state);
  await page.waitForTimeout(2600);
  await prompt.getByText(TARGET).waitFor();
  passes(state.status);
  await opened(state.active);
});

await runCases("paused address");
