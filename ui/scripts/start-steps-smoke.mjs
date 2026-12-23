// What a start says on the way (start-steps): the step under way, on one line
// of the home page or of the veil; from a minute and a half on, how long this
// step has taken and 操作日志. On the home page nothing else says the same:
// no line along the top, no 启动中 in the card, no sweep in the status bar.
import assert from "node:assert/strict";
import { run, runCases } from "./environment-run-fixture.mjs";

const line = (page) => page.locator(".home-greeting-state");
const swept = (bar) => bar.locator(".status-message-text").evaluate((node) => getComputedStyle(node).animationName.includes("status-message-shine"));
const started = async ({ page, env }) => {
  await page.getByRole("button", { name: "启动环境", exact: true }).click();
  await page.waitForFunction(() => document.querySelector('.welcome[data-environment="busy"]'));
  env.verifying();
};

run("a start from home names each step in one place", {}, async (it) => {
  const { page, env, home, bar, shows, shot } = it;
  await started(it);
  await shows(line(page).getByText("正在验证代理出口…"), "the exit check");
  env.booting();
  await shows(line(page).getByText("正在启动虚拟机…"), "the virtual machine");
  await shows(bar.getByText("启动环境", { exact: true }), "its short name in the status bar");
  assert.equal(await home.locator(".environment-status-line").count(), 0, "启动中 is not said again in the card");
  assert.equal(await page.locator(".home-floating-chrome .progress-line").count(), 0, "no line along the top");
  assert.equal(await swept(bar), false, "the status bar rests while home says it");
  assert.equal(await page.locator(".step-took").count(), 0, "no time on a step of a few seconds");
  await shot("boot");
  env.connecting();
  await shows(line(page).getByText("正在连接浏览器…"), "the browser's connection");
  await shows(bar.getByText("启动浏览器", { exact: true }), "its short name");
  // Elsewhere the status bar is what says it.
  await it.openBrowser();
  await shows(page.locator(".environment-veil").getByText("正在连接浏览器…"), "the step on the veil");
  assert.equal(await swept(bar), true, "the sweep on another page");
  env.checking();
  await shows(bar.getByText("检查网络", { exact: true }), "the network check");
  env.open();
});

run("a step of a minute and a half says its time, on home and on the veil", {}, async (it) => {
  const { page, env, home, bar, shows, gone, shot } = it;
  await started(it);
  // The job is a second old, its step a minute and a half: the step counts.
  env.booting(88000);
  await shows(line(page).getByText("正在启动虚拟机…"), "the step");
  assert.equal(await page.locator(".step-took").count(), 0, "not before a minute and a half");
  const took = page.locator(".step-took");
  await shows(home.locator(".step-took"), "the time on home");
  assert.match(await took.innerText(), /^已 1:3\d\s*操作日志$/);
  assert.equal(await took.locator("[aria-hidden=true]").innerText().then((text) => /^已 1:3\d$/.test(text)), true, "the number is not read out");
  assert.doesNotMatch(await bar.innerText(), /\d/, "no time in the status bar");
  // Each second changes the number alone; the line does not come in again.
  const still = async (selector) => {
    // The page's own arrival first.
    await page.waitForTimeout(600);
    await page.evaluate((s) => { window.kept = document.querySelector(s); window.comings = [];
      window.kept.closest(".home-greeting, .environment-veil").addEventListener("animationstart", (event) => { if (!event.target.closest(".cage-mark, .startup-splash-glow, .startup-splash-dots")) window.comings.push(event.animationName + " " + (event.target.className.baseVal ?? event.target.className)); }); }, selector);
    const first = await took.innerText();
    await page.waitForTimeout(2300);
    assert.notEqual(await took.innerText(), first, "the time goes on");
    assert.equal(await page.evaluate((s) => [window.kept === document.querySelector(s) ? "kept" : "replaced", ...window.comings].join(", "), selector), "kept", "the line stays as it is: " + selector);
  };
  await still(".home-greeting-state");
  await shot("long-home");
  await took.getByRole("button", { name: "操作日志", exact: true }).click();
  await shows(page.getByRole("dialog", { name: "操作日志", exact: true }), "the log");
  await page.keyboard.press("Escape");
  // The same on the browser page's veil.
  await it.openBrowser();
  await shows(page.locator(".environment-veil .step-took"), "the time on the veil");
  await still(".environment-veil-detail > span");
  await shot("long-veil");
  await page.locator(".environment-veil .step-took").getByRole("button", { name: "操作日志", exact: true }).click();
  await shows(page.getByRole("dialog", { name: "操作日志", exact: true }), "the log from the veil");
  await page.keyboard.press("Escape");
  // The next step has its own time.
  env.connecting();
  await gone(page.locator(".step-took"), "the time of the step before");
  await shows(page.locator(".environment-veil").getByText("正在连接浏览器…"), "the next step");
});

await runCases("start steps");
