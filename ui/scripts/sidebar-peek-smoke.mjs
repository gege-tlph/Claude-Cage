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
  await page.getByRole("button", { name: "收起侧栏", exact: true }).click();
  await showing(false, 50, "the sidebar did not go at once when collapsed");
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
  assert.deepEqual(await main.boundingBox(), alone, "the page changed its size");
  const panel = await page.locator(".sidebar-peek").boundingBox();
  assert.ok(panel.x === 0 && panel.y >= button.y + button.height && panel.y + panel.height < 760, "it is not between the header and the status bar");
  assert.equal(await page.locator(".icon-hint:visible").count(), 0, "a hint covers the sidebar");
  assert.equal(await page.locator(".sidebar-scroll").evaluate((node) => node.scrollTop), 120, "the list lost its place");
  await shot("floating");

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

  // Pinned by a click.
  await page.mouse.move(900, 300); await showing(false, 900, "it stayed");
  await expand.first().click();
  await page.getByRole("button", { name: "收起侧栏", exact: true }).waitFor();
  assert.ok((await main.boundingBox()).x > 200, "the page did not make room for the sidebar");

  // A page without a header has its button on the status bar.
  await page.getByRole("button", { name: "收起侧栏", exact: true }).click();
  await page.mouse.move(700, 300); await page.mouse.move(...at); await showing(true, 900, "it did not open on a terminal's page");
  await page.locator(".sidebar-link", { hasText: "Claude Desktop" }).click();
  await page.mouse.move(900, 200); await showing(false, 900, "it stayed after opening Claude Desktop");
  const reveal = page.locator(".status-sidebar-reveal"), low = await reveal.boundingBox();
  await reveal.locator(".sidebar-mark.done").waitFor();
  const desktop = await main.boundingBox();
  await page.mouse.move(low.x + 8, low.y + 10); await showing(true, 900, "the status bar's button did not open it");
  await page.waitForTimeout(300); await shot("desktop");
  const above = await page.locator(".sidebar-peek").boundingBox();
  assert.ok(above.y + above.height <= low.y, "the sidebar covers its button");
  assert.deepEqual(await main.boundingBox(), desktop, "Claude Desktop's page changed its size");
  await page.mouse.move(120, 500, { steps: 4 }); await page.waitForTimeout(400);
  assert.ok(await sidebar.isVisible(), "it went on the way from the status bar");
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
