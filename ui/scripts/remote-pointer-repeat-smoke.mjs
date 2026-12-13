// A display connection made again (after the page was left, or a drop) first
// repeats where this page last put the pointer, without buttons, before any
// mouse movement. TigerVNC otherwise paints the guest's pointer into the
// picture of a connection that has not sent one (needRenderedCursor).
// Real noVNC over real WebSockets; the fixture owns every request.
import assert from "node:assert/strict";
import { createWorkbench, openSettings } from "./workbench-fixture.mjs";
import { startDisplay } from "./rfb-wire-fixture.mjs";

const display = await startDisplay(process.env.CAGE_UI_URL || "http://127.0.0.1:5199");
const { page, browser, errors } = await createWorkbench({ mockWebSockets: false, url: display.url });
page.setDefaultTimeout(10000);
const { stats } = display;
const pointers = (connection) => stats.events.filter((event) => event.type === "pointer" && event.connection === connection);
const waitFor = async (check, what, ms = 5000) => {
  const deadline = Date.now() + ms;
  while (!check()) {
    if (Date.now() > deadline) throw new Error("timed out: " + what);
    await new Promise((resolve) => setTimeout(resolve, 20));
  }
};
const shown = async () => {
  await page.getByText("正在连接画面", { exact: true }).waitFor({ state: "hidden" });
  await page.waitForFunction(() => document.querySelector(".remote-canvas canvas")?.width > 0);
};
try {
  await page.getByRole("button", { name: "启动环境", exact: true }).click();
  await page.locator('.welcome[data-environment="ready"]').waitFor();
  await page.getByRole("button", { name: "打开浏览器", exact: true }).click();
  await shown();
  const first = stats.connections;
  // The pointer crosses the picture and leaves it for the sidebar.
  const canvas = await page.locator(".remote-canvas canvas").boundingBox();
  await page.mouse.move(canvas.x + canvas.width * 0.4, canvas.y + canvas.height * 0.6);
  await page.mouse.move(canvas.x + canvas.width * 0.45, canvas.y + canvas.height * 0.55, { steps: 3 });
  await waitFor(() => pointers(first).length > 0, "pointer events of the first connection");
  await new Promise((resolve) => setTimeout(resolve, 100));
  const last = pointers(first).at(-1);
  await page.mouse.move(5, canvas.y + 5);
  assert.equal(pointers(first).at(-1), last, "leaving the picture sends no pointer event");

  // Settings for longer than the display is kept: the connection closes, and
  // coming back makes a new one. The mouse stays off the picture throughout.
  const closed = stats.closed;
  await openSettings(page);
  const settings = page.getByRole("region", { name: "设置", exact: true });
  await settings.waitFor();
  await waitFor(() => stats.closed > closed, "the hidden display to be released", 8000);
  await page.keyboard.press("Escape");
  await settings.waitFor({ state: "hidden" });
  await shown();
  const second = stats.connections;
  assert.ok(second > first, "coming back made a new connection");
  await waitFor(() => pointers(second).length > 0, "the repeated position on the new connection");
  assert.deepEqual(pointers(second)[0], { connection: second, type: "pointer", mask: 0, x: last.x, y: last.y },
    "the new connection first repeats the last position, without buttons");

  // A dropped connection that comes back repeats it as well.
  display.drop();
  await waitFor(() => stats.connections > second, "the reconnect after a drop", 15000);
  const third = stats.connections;
  await waitFor(() => pointers(third).length > 0, "the repeated position after the drop");
  assert.deepEqual(pointers(third)[0], { connection: third, type: "pointer", mask: 0, x: last.x, y: last.y });
  assert.deepEqual(errors, []);
  console.log(`PASS: connections ${second} and ${third} repeated the pointer at ${last.x},${last.y} before any movement`);
} catch (error) {
  console.error(JSON.stringify({ events: stats.events.slice(-20), connections: stats.connections, closed: stats.closed, errors }));
  throw error;
} finally {
  await browser.close();
  await display.close();
}
