// 启动环境 on the veil after a stop on the browser or Desktop page (P0,
// cage-6d 12-12): the guest system choice is read by the home page's picker
// only, which forgets it while the environment runs, so the veil's button
// stayed grey until home was opened again. Not read yet is not a refusal:
// the start reads it then. An existing environment starts as it is; an
// installation to continue starts with its system; nothing installed yet,
// or an installation that cannot go on, goes home instead of starting.
import assert from "node:assert/strict";
import { createWorkbench } from "./workbench-fixture.mjs";

const gate = mode => ({ gate: { mode, until: new Date(Date.now() + 3600000).toISOString() } });
const desktop = { installed: true, running: false };
const starts = [];
let guestView = { fresh: false, available: false };
let guestDelay = 0;
const { browser, page, state, errors } = await createWorkbench({
  beforeNavigate: async (page, state) => {
    Object.assign(state.status, { ready: true, vm_running: true, local_vm_storage: true, safety: gate("open") });
    delete state.account.guest_system;
    state.tabs = [{ id: "web-1", kind: "web", title: "Example", url: "https://example.com/" }];
    state.active = "web-1";
    await page.route("**/api/environment/guest-systems", async route => {
      const json = guestView;
      if (guestDelay) await new Promise(resolve => setTimeout(resolve, guestDelay));
      return route.fulfill({ json });
    });
    await page.route("**/api/claude-desktop", route => route.fulfill({ json: desktop }));
    await page.route("**/api/desktop-instances", route => route.fulfill({ json: { supported: false, instances: [] } }));
    await page.route("**/api/start", route => {
      starts.push(route.request().postDataJSON() || {});
      state.status.job = { id: "start-" + starts.length, kind: "start", running: true, message: "正在验证代理出口…" };
      return route.fulfill({ json: { id: state.status.job.id } });
    });
  },
});
const veil = page.locator(".environment-veil:not(.screen-veil)");
const title = name => veil.getByRole("heading", { name, exact: true });
const startButton = () => veil.getByRole("button", { name: "启动环境", exact: true });
const home = page.locator(".welcome");
const stopHere = async () => {
  state.status.job = { id: "stop-" + starts.length, kind: "stop", running: true, message: "正在停止环境…" };
  await title("正在停止环境").waitFor();
  state.status.job = { id: "stop-" + starts.length, kind: "stop", running: false };
  Object.assign(state.status, { ready: false, vm_running: false });
  state.tabs = []; state.active = "";
  await title("环境已停止").waitFor();
};
const runAgain = async () => {
  Object.assign(state.status, { ready: true, vm_running: true, safety: gate("open") });
  state.status.job = { id: "start-" + starts.length, kind: "start", running: false };
  state.tabs = [{ id: "web-1", kind: "web", title: "Example", url: "https://example.com/" }];
  state.active = "web-1";
  await veil.waitFor({ state: "detached" });
};
try {
  // Opened straight on the browser page while running: home's picker never
  // mounted, then the environment stops.
  await page.getByRole("button", { name: "打开浏览器", exact: true }).click();
  await page.getByText("Example", { exact: true }).first().waitFor();
  await stopHere();
  assert.ok(await startButton().isEnabled(), "the veil's 启动环境 is not grey after a stop on the browser page");
  await startButton().click();
  await title("正在启动环境").waitFor();
  assert.deepEqual(starts, [{}], "an existing environment starts as it is");
  await runAgain();

  // The same on the Desktop page.
  await page.getByRole("button", { name: /^Claude Desktop/ }).first().click();
  const desktopVeil = page.locator(".desktop-veil");
  state.status.job = { id: "stop-d", kind: "stop", running: false };
  Object.assign(state.status, { ready: false, vm_running: false });
  state.tabs = []; state.active = "";
  await desktopVeil.getByRole("heading", { name: "环境已停止", exact: true }).waitFor();
  const desktopStart = desktopVeil.getByRole("button", { name: "启动环境", exact: true });
  assert.ok(await desktopStart.isEnabled(), "the Desktop veil's 启动环境 is not grey either");
  await desktopStart.click();
  await desktopVeil.getByRole("heading", { name: "正在启动环境", exact: true }).waitFor();
  assert.equal(starts.length, 2);
  await page.getByRole("button", { name: "打开浏览器", exact: true }).click();
  await runAgain();

  // An installation to continue: started with its system.
  guestView = { fresh: false, available: true, pending: { id: "p1", system: "debian-13" } };
  await stopHere();
  await startButton().click();
  await title("正在启动环境").waitFor();
  assert.deepEqual(starts.at(-1), { guest_system: "debian-13" }, "the installation goes on with its system");
  await runAgain();

  // One that cannot go on, and nothing installed yet: home, no start.
  for (const view of [{ fresh: false, available: false, pending: { id: "p2", system: "debian-13" }, reason: "原安装无法继续" }, { fresh: true, available: false }]) {
    guestView = view;
    await stopHere();
    const before = starts.length;
    await startButton().click();
    await home.waitFor();
    await page.waitForTimeout(500);
    assert.equal(starts.length, before, "no start without a valid choice: " + JSON.stringify(view));
    await page.getByRole("button", { name: "打开浏览器", exact: true }).click();
    await runAgain();
  }
  // On home, a new environment clicked before the picker has answered
  // starts as the picker would start it (Debian 13), on the first click.
  guestView = { fresh: true, available: false };
  await stopHere();
  guestDelay = 1500;
  await page.getByRole("button", { name: "首页", exact: true }).click();
  await home.waitFor();
  const before = starts.length;
  await home.getByRole("button", { name: "启动环境", exact: true }).click();
  await page.waitForTimeout(3500);
  assert.deepEqual(starts.slice(before), [{ guest_system: "debian-13" }], "the first click on home starts the new environment");
  guestDelay = 0;

  assert.deepEqual(errors, []);
  console.log("The veil's 启动环境 works after a stop on the browser and Desktop pages; it reads the guest system choice first and goes home without a valid one.");
} finally {
  await browser.close();
}
