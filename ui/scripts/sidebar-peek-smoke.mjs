// The collapsed sidebar (src/sidebar-peek.mjs): it floats out while the
// pointer rests on 展开侧栏 and goes when the pointer leaves; the page under
// it keeps its size and place. A session that waits for the user marks the
// button and its row until it is looked at.
import assert from "node:assert/strict";
import { createWorkbench } from "./workbench-fixture.mjs";

const projects = Array.from({ length: 14 }, (_, index) => `/Users/me/Projects/project-${String(index + 1).padStart(2, "0")}`);
const terminal = (id, title, workspace) => ({ id, kind: "claude", workspace, title });
const shots = process.env.CAGE_SMOKE_SHOTS;
const { page, browser, errors } = await createWorkbench({
  viewport: { width: 1280, height: 760 },
  nativeRequest: async (body) => body?.action === "appUpdate"
    ? { phase: "available", currentVersion: "0.3.4", version: "0.3.5", latestVersion: "0.3.5" } : body?.action === "workbenchReady" ? true : null,
  async beforeNavigate(page, state) {
    Object.assign(state.status, { ready: true, vm_running: true, projects, environment_directory: projects[0] });
    state.settings.workspace = projects[0];
    state.terminals = [terminal("one", "整理发布说明", projects[0]), terminal("two", "修复滚动条", projects[0]), terminal("three", "检查更新", projects[1])];
    // Claude Desktop runs, its screen out of reach: its page's header is away
    // (app-page-header.jsx), and 展开侧栏 is in the page's corner.
    await page.route("**/api/claude-desktop**", (route) => route.fulfill({ json: { installed: true, running: true, managed: true, version: "1.0" } }));
    await page.addInitScript(() => {
      const streams = [];
      window.__streams = streams;
      window.EventSource = class {
        constructor(url) { this.url = url; this.handlers = {}; streams.push(this); }
        addEventListener(name, handler) { (this.handlers[name] ||= []).push(handler); }
        close() { this.closed = true; }
        emit(name, data) { for (const handler of this.handlers[name] || []) handler({ data: JSON.stringify(data) }); }
      };
    });
  },
});
const shot = (name) => shots && page.screenshot({ path: `${shots}/${name}.png` });
const notify = (id, kind) => page.evaluate(([id, kind]) => {
  for (const stream of window.__streams.filter((s) => !s.closed && s.url.includes("/notifications/events")))
    stream.emit("notification", { id: `${id}-${kind}`, kind, terminal_id: id, tab_id: `terminal:${id}` });
}, [id, kind]);
const sidebar = page.locator(".workspace-sidebar").first(), main = page.locator(".workbench-main");
const expand = page.getByRole("button", { name: "展开侧栏", exact: true });
// Nothing of the sidebar out of sight takes the pointer.
const free = () => page.evaluate(() => {
  for (let y = 45; y < innerHeight - 40; y += 12) for (const x of [6, 60, 130, 240]) {
    const hit = document.elementFromPoint(x, y)?.closest(".sidebar-peek");
    if (hit) return `${x},${y}`;
  }
  return "";
});
const showing = async (value, ms, message) => {
  const until = Date.now() + ms;
  while (await sidebar.isVisible() !== value) { assert.ok(Date.now() < until, message); await page.waitForTimeout(10); }
};
page.setDefaultTimeout(10_000);
try {
  await page.getByRole("button", { name: "首页", exact: true }).waitFor();
  await page.locator(".sidebar-project").nth(13).waitFor({ state: "attached" });
  await shot("docked");
  // The list fades out above the account row; the update's disc is larger
  // than the avatar.
  assert.match(await page.locator(".sidebar-scroll").evaluate((node) => getComputedStyle(node).maskImage), /linear-gradient/);
  const disc = await page.locator(".sidebar-footer-actions .app-update-button").boundingBox();
  assert.deepEqual([disc.width, disc.height], [24, 24]);

  await page.locator(".sidebar-scroll").evaluate((node) => { node.scrollTop = 120; });
  const collapse = page.getByRole("button", { name: "收起侧栏", exact: true });
  const place = async (button) => { const { x, y, width, height } = await button.first().boundingBox(); return [x, y, width, height]; };
  const bar = () => page.locator(".sidebar-toggle-icon").first().evaluate((node) => [node.dataset.state, parseFloat(getComputedStyle(node.lastElementChild).width)]);
  const spot = await place(collapse);
  const rows = [spot, await place(page.locator(".sidebar-brand")), await place(page.locator(".sidebar-navigation"))];
  assert.deepEqual(await bar(), ["docked", 5.2]);
  await collapse.click();
  await showing(false, 50, "the sidebar did not go at once when collapsed");
  // The same icon in the same place: another click brings the sidebar back.
  // The pointer that hid it still rests there and does not float it out.
  assert.deepEqual(await place(expand), spot, "the button moved when the sidebar was hidden");
  await page.waitForTimeout(600);
  assert.equal(await sidebar.isVisible(), false, "the sidebar just hidden floated out again");
  assert.deepEqual(await bar(), ["collapsed", 1.7]);
  await page.mouse.down(); await page.mouse.up();
  await collapse.waitFor();
  await page.mouse.down(); await page.mouse.up();
  await expand.waitFor();
  // By key: the focus stays on the button that takes the other's place.
  await expand.focus(); await page.keyboard.press("Enter"); await collapse.waitFor();
  assert.equal(await collapse.evaluate((node) => node === document.activeElement), true, "Enter lost the button's focus");
  await page.keyboard.press("Enter"); await expand.waitFor();
  assert.equal(await expand.evaluate((node) => node === document.activeElement), true, "Enter lost the button's focus");
  await page.evaluate(() => document.activeElement.blur());
  await page.mouse.move(700, 300);
  await expand.waitFor();
  assert.equal(await free(), "", "the collapsed sidebar takes the pointer");
  const alone = await main.boundingBox();
  assert.equal(alone.x, 0);

  // A pointer passing over the button opens nothing, nor does the window's edge.
  const button = await expand.boundingBox(), at = [button.x + button.width / 2, button.y + button.height / 2];
  await page.mouse.move(...at); await page.waitForTimeout(60); await page.mouse.move(700, 300);
  await page.waitForTimeout(450);
  assert.equal(await sidebar.isVisible(), false, "a pointer passing by opened the sidebar");
  await page.mouse.move(1, 400); await page.waitForTimeout(450);
  assert.equal(await sidebar.isVisible(), false, "the window's edge opened the sidebar");

  // Resting on it does; the page keeps its size, the button stays free.
  await page.mouse.move(...at);
  await showing(true, 900, "the sidebar did not float out");
  await page.waitForTimeout(300);
  assert.deepEqual(await bar(), ["floating", 5.2]);
  assert.deepEqual(await main.boundingBox(), alone, "the page changed its size");
  const panel = await page.locator(".sidebar-peek").boundingBox();
  assert.ok(panel.x === 0 && panel.y === (await main.boundingBox()).y && panel.y + panel.height < 760, "it is not between the top and the status bar");
  assert.equal(await page.locator(".icon-hint:visible").count(), 0, "a hint covers the sidebar");
  assert.equal(await page.locator(".sidebar-scroll").evaluate((node) => node.scrollTop), 120, "the list lost its place");
  await shot("floating");
  // It looks as it does beside the page: the same row at the top, its button
  // over the page's own.
  const home = page.locator(".sidebar-peek .sidebar-brand");
  assert.equal(await home.getAttribute("aria-current"), "page");
  assert.deepEqual([await place(page.locator(".sidebar-peek .sidebar-toggle")), await place(home), await place(page.locator(".sidebar-navigation"))], rows, "the floating sidebar's top differs from the fixed one's");
  assert.equal(await page.evaluate(([x, y]) => Boolean(document.elementFromPoint(x, y)?.closest(".sidebar-peek .sidebar-toggle")), at), true, "the page's button is over the sidebar's");

  // On into it, and into a menu it opened: it stays. Out: it goes.
  await page.mouse.move(120, 300, { steps: 4 }); await page.waitForTimeout(400);
  assert.ok(await sidebar.isVisible(), "it went on the way from the button");
  await page.locator(".account-trigger").click();
  await page.getByRole("menu").waitFor();
  await page.mouse.move(900, 200); await page.waitForTimeout(500);
  assert.ok(await sidebar.isVisible(), "its menu lost the sidebar under it");
  await page.keyboard.press("Escape");
  await showing(false, 1200, "it stayed after its menu had closed");

  // From the sidebar floating over the page: a project's row, SSH's list.
  await page.mouse.move(...at); await showing(true, 900, "it did not come back");
  await page.locator(".host-plugins-entry, .sidebar-link").first().hover();
  await page.mouse.move(900, 200); await showing(false, 900, "it stayed after the pointer had left");

  // Sessions that wait: the button and the row; gone once on screen.
  await notify("two", "turn_completed");
  await expand.locator(".sidebar-mark.done").waitFor();
  await notify("three", "approval_requested");
  await expand.locator(".sidebar-mark.approval").waitFor();
  await page.mouse.move(...at); await showing(true, 900, "it did not open for a mark");
  await page.locator(".sidebar-scroll").evaluate((node) => { node.scrollTop = 0; });
  await page.waitForTimeout(300); await shot("marks");
  assert.equal(await page.locator(".sidebar-tab .sidebar-mark").count(), 2);
  await page.locator(".sidebar-tab", { hasText: "检查更新" }).click();
  await page.locator(".sidebar-mark.approval").first().waitFor({ state: "detached" });
  assert.equal(await page.locator(".sidebar-tab .sidebar-mark.done").count(), 1, "the other session lost its mark");

  // 首页 leads back from another page without pinning the sidebar.
  await page.mouse.move(900, 300); await showing(false, 900, "it stayed after opening a session");
  assert.equal(await home.getAttribute("aria-current"), null);
  assert.deepEqual(await place(expand), spot, "the button is elsewhere in a terminal's header");
  await page.mouse.move(...at); await showing(true, 900, "it did not open on a terminal's page");
  await home.click();
  await page.locator(".home-floating-chrome").waitFor();
  assert.equal(await page.locator(".sidebar-peek.open").count(), 1, "首页 pinned or closed the sidebar");
  for (const name of ["浏览器", "Claude 账号管理"]) {
    if (!await sidebar.isVisible()) { await page.mouse.move(700, 300); await page.mouse.move(...at); await showing(true, 900, `it did not open before ${name}`); }
    await page.locator(".sidebar-peek .sidebar-navigation button", { hasText: name }).first().click();
    await page.mouse.move(900, 300); await showing(false, 900, `it stayed after opening ${name}`);
    assert.deepEqual(await place(expand), spot, `the button is elsewhere on ${name}`);
  }

  // Pinned by a click.
  await page.mouse.move(900, 300); await showing(false, 900, "it stayed");
  await expand.first().click();
  await page.getByRole("button", { name: "收起侧栏", exact: true }).waitFor();
  assert.ok((await main.boundingBox()).x > 200, "the page did not make room for the sidebar");

  // A page whose header is away: the button is in the same place, but only when
  // it is wanted. At rest a tab at the window's edge stands for it.
  await page.getByRole("button", { name: "收起侧栏", exact: true }).click();
  await page.mouse.move(700, 300); await page.mouse.move(...at); await showing(true, 900, "it did not open on a terminal's page");
  await page.locator(".sidebar-link", { hasText: "Claude Desktop" }).click();
  await page.mouse.move(900, 200); await showing(false, 900, "it stayed after opening Claude Desktop");
  const corner = page.locator(".sidebar-corner-panel"), tab = page.locator(".sidebar-corner-tab");
  const out = async () => { const { x, width } = await corner.boundingBox(); return x === 0 ? true : x + width <= 0 ? false : "moving"; };
  const gone = async () => { for (const until = Date.now() + 2500; await out() !== false;) { assert.ok(Date.now() < until, "the button stayed over the page"); await page.waitForTimeout(20); } };
  await gone();
  assert.equal(await page.locator(".status-bar").getByRole("button", { name: "展开侧栏" }).count(), 0, "the status bar has the button too");
  assert.equal(await tab.evaluate((node) => node.classList.contains("done")), true, "the tab does not say that a session waits");
  const edge = await tab.boundingBox(), desktop = await main.boundingBox();
  assert.ok(edge.x === 0 && edge.width <= 6 && edge.y >= spot[1] && edge.y + edge.height <= spot[1] + spot[3], "the tab is not beside the button's place");
  await shot("desktop-rest");
  // Nothing of it but the tab takes the pointer from the program under it.
  assert.equal(await page.evaluate(() => [[8, 20], [30, 20], [48, 38]].some(([x, y]) => document.elementFromPoint(x, y)?.closest(".sidebar-corner"))), false, "the hidden button takes the pointer");
  await page.mouse.move(2, edge.y + 10); await page.waitForTimeout(40); await page.mouse.move(700, 300); await page.waitForTimeout(400);
  assert.equal(await out(), false, "a pointer passing by brought the button out");
  // Resting on the tab brings the button, then the sidebar under it.
  await page.mouse.move(2, edge.y + 10); await showing(true, 900, "the tab did not open it");
  await page.waitForTimeout(300); await shot("desktop");
  assert.deepEqual(await place(expand), spot, "the button is elsewhere on Claude Desktop's page");
  await corner.locator(".sidebar-mark.done").waitFor();
  assert.deepEqual([await place(page.locator(".sidebar-peek .sidebar-toggle")), await place(home), await place(page.locator(".sidebar-navigation"))], rows, "the sidebar looks different over Claude Desktop's page");
  assert.deepEqual(await main.boundingBox(), desktop, "Claude Desktop's page changed its size");
  await page.mouse.move(120, 500, { steps: 4 }); await page.waitForTimeout(700);
  assert.ok(await sidebar.isVisible(), "it went on the way from the button");
  assert.equal(await out(), true, "the button went while the sidebar floats under it");
  await page.mouse.move(900, 300); await showing(false, 900, "it stayed on Claude Desktop's page"); await gone();
  // The tab itself shows the sidebar with one click, and 收起侧栏 can be taken
  // back on the spot: the button stays under the pointer.
  await tab.click(); await collapse.waitFor();
  await collapse.click(); await page.waitForTimeout(1600);
  assert.deepEqual(await place(expand), spot, "the button did not stay under the pointer");
  assert.equal(await sidebar.isVisible(), false, "the sidebar just hidden floated out again");
  await page.mouse.down(); await page.mouse.up(); await collapse.waitFor();
  await page.mouse.down(); await page.mouse.up(); await expand.waitFor();
  await page.mouse.move(700, 300); await gone();
  // The keyboard finds it out of sight and brings it out.
  await page.keyboard.press("Tab"); await expand.focus(); await page.waitForTimeout(300);
  assert.equal(await out(), true, "the keyboard's button stayed out of sight");
  await page.evaluate(() => document.activeElement.blur()); await gone();
  await page.mouse.move(2, edge.y + 10); await showing(true, 900, "the tab did not open it again");
  // SSH's list opens in the floating sidebar and does not pin it.
  await page.getByRole("button", { name: "SSH 主机", exact: true }).click();
  await page.locator('.ssh-sidebar[data-open="true"]').waitFor();
  await page.waitForTimeout(300); await shot("ssh");
  assert.equal(await page.locator(".sidebar-peek.open").count(), 1, "SSH's list pinned the sidebar");
  await page.mouse.move(900, 200); await showing(false, 900, "it stayed with SSH's list");
  await page.waitForTimeout(250);
  assert.equal(await page.locator(".ssh-sidebar").isVisible(), false, "SSH's list stayed without the sidebar");
  assert.equal(await free(), "", "the hidden sidebar takes the pointer");

  // Reduced motion: there and gone without a fade.
  await page.emulateMedia({ reducedMotion: "reduce" });
  assert.equal(await page.locator(".sidebar-peek").evaluate((node) => getComputedStyle(node).transitionDuration.split(", ").every((time) => time === "0s")), true);
  assert.deepEqual(errors, []);
  console.log("sidebar peek smoke passed");
} catch (error) {
  if (errors.length) console.error("page errors:", errors.slice(0, 3));
  await shot("failed");
  throw error;
} finally {
  await browser.close();
}
