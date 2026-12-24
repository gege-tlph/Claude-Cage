// What is copied in the environment goes to this computer's clipboard. A copy
// the user just made on its screen, with the copy keys or the mouse, is read
// out only: they know of it. One a program made by itself is shown as well,
// wherever the keyboard is. The shipped UI and noVNC, a fixture display and a
// recording native bridge: the system's clipboard is never touched.
// CAGE_SHOTS=<folder> saves screenshots there (CAGE_SHOTS_THEME, _LANGUAGE,
// _WIDTH).
import assert from "node:assert/strict";
import { createWorkbench } from "./workbench-fixture.mjs";
import { startDisplay } from "./rfb-wire-fixture.mjs";

const shots = process.env.CAGE_SHOTS || "", theme = process.env.CAGE_SHOTS_THEME || "light";
const english = process.env.CAGE_SHOTS_LANGUAGE === "en", width = Number(process.env.CAGE_SHOTS_WIDTH) || 1280;
const done = english ? "Copied to this computer" : "已复制到本机";
const workspace = "/Users/shihao/.claude-cage-workspace";
const account = { id: "a".repeat(24), account_id: "a".repeat(24), number: 1, label: "工作账号", running: true, dedicated: false };
const instances = [
  { id: "default", number: 0, label: "默认 Desktop", running: true, dedicated: false },
  { id: "b".repeat(24), account_id: account.id, number: 1, label: "工作账号", running: true, dedicated: false, generation: 1 },
];
const display = await startDisplay(process.env.CAGE_UI_URL || "http://127.0.0.1:5198", { sharedClipboard: true, accountScreens: true, frameInterval: 200 });
let revision = 1;
const writes = [];
const { browser, page, errors } = await createWorkbench({
  mockWebSockets: false, url: display.url, viewport: { width, height: 780 },
  nativeRequest: (request) => {
    if (request.action === "clipboardRevision") return revision;
    if (request.action === "clipboardSyncRead") return { text: "host text", revision };
    if (request.action === "clipboardSyncWrite") { writes.push(request.text); return { revision: ++revision }; }
    return true;
  },
  beforeNavigate: async (page, state) => {
    await page.emulateMedia({ colorScheme: theme });
    if (english) state.language = { language: "en", active: "en", system: "zh-CN" };
    Object.assign(state.status, { ready: true, vm_running: true, network_open: true, account_desktops_supported: true, desktop_catalog_revision: 1 });
    state.terminals = [{ id: "one", title: "终端 1", workspace, kind: "shell" }];
    // The sound stream opens and stays quiet: refused, it says so in a notice.
    await page.addInitScript(() => {
      const Socket = window.WebSocket;
      class Quiet extends EventTarget {
        readyState = 1;
        constructor() {
          super();
          setTimeout(() => {
            this.onopen?.(new Event("open"));
            this.onmessage?.({ data: JSON.stringify({ format: "s16le", sample_rate: 48000, channels: 2 }) });
          });
        }
        send() {}
        close() {}
      }
      // noVNC looks at the prototype: every other socket stays the browser's own.
      window.WebSocket = new Proxy(Socket, { construct: (target, args) =>
        String(args[0]).includes("/api/audio") ? new Quiet() : Reflect.construct(target, args) });
    });
    await page.route("**/api/claude-desktop", (route) => route.fulfill({ json: { installed: true, running: true, failed: false, managed: true, version: "fixture" } }));
    await page.route("**/api/desktop-instances**", (route) => {
      const url = new URL(route.request().url()).pathname.replace("/api", "");
      if (url === "/desktop-instances") return route.fulfill({ json: { supported: true, accounts: [account], instances, redirects: {} } });
      if (url.endsWith("/vnc-credentials")) return route.fulfill({ json: { password: "fixture", display_scale: 1 } });
      return route.fulfill({ json: url.endsWith("/resize") ? { ok: true } : { id: "job-instance", running: false } });
    });
  },
});
page.setDefaultTimeout(10000);
const notice = page.locator(".notice");
const wait = (ms) => page.waitForTimeout(ms);
let copies = 0;
// The guest's clipboard changed: whether a card shows for it here.
const shown = async () => {
  if (await notice.count()) await notice.locator("button").last().click();
  await page.evaluate(() => { document.querySelector(".status-announcer").textContent = ""; });
  const text = `copy ${++copies}`;
  display.sharedClipboard({ text });
  await page.waitForFunction((text) => document.querySelector(".status-announcer")?.textContent.startsWith(text), done);
  assert.equal(writes.at(-1), text, "it did not reach this computer");
  await wait(150);
  const cards = await notice.allInnerTexts();
  assert.ok(cards.every((card) => card.startsWith(done)), cards.join());
  return cards.length > 0;
};
const wrong = [];
const check = async (label, expected) => {
  const card = await shown();
  if (card !== expected) wrong.push(`${label}: ${card ? "shown" : "not shown"}`);
};
// The user's last act on the screen is over (1.5 s).
const idle = () => wait(1700);
try {
  await page.locator(".startup-splash").waitFor({ state: "detached" });
  await page.waitForFunction(() => window.cageSharedClipboardActive === true);
  // A terminal on screen.
  await page.locator(".workspace-sidebar").getByText("终端 1", { exact: true }).click();
  const keys = page.locator('[data-terminal-pane="terminal:one"] .xterm-helper-textarea');
  await keys.focus();
  await check("a program, the keyboard in the terminal", true);
  await page.locator(".workspace-sidebar button").first().focus();
  await check("a program, the keyboard in the sidebar", true);
  if (shots) await page.screenshot({ path: `${shots}/acts-guest-copy-${english ? "en" : "zh"}-${theme}-${width}.png` });

  await page.getByRole("button", { name: "Claude Desktop", exact: true }).click();
  await page.locator(".workspace-sidebar").getByText(/^(默认|Default) Desktop$/).click();
  const canvas = page.locator(".remote-canvas canvas").first();
  await canvas.waitFor();
  await idle();
  await check("a program, the Desktop in front", true);
  const box = await canvas.boundingBox(), at = [box.x + 60, box.y + 60];
  await page.mouse.click(...at);
  await check("a click on the screen", false);
  await idle();
  await check("a program, some time after a click", true);
  // Selected by dragging out of the screen.
  await page.mouse.move(...at);
  await page.mouse.down();
  await page.mouse.move(box.x - 80, box.y + 90, { steps: 4 });
  await idle();
  await page.mouse.up();
  await check("a drag that ends beside the screen", false);
  await idle();
  await page.keyboard.press("Control+c");
  await check("the copy keys", false);
  await idle();
  await page.keyboard.press("Control+x");
  await check("the cut keys", false);
  await idle();
  await page.keyboard.press("a");
  await check("a program, while the user types", true);
  // The application's 编辑 menu.
  assert.equal(await page.evaluate(() => window.cageEditAction("copy")), true);
  await check("复制 in the menu", false);
  // Beside the screen is not on it.
  await idle();
  await page.locator(".status-bar").click({ position: { x: 300, y: 5 } });
  await check("a click beside the screen", true);

  // An account's Desktop has a clipboard connection of its own.
  await page.locator(".workspace-sidebar").getByText("工作账号", { exact: true }).click();
  const panel = page.locator(".account-desktop-screen .remote-canvas canvas").first();
  await panel.waitFor();
  await page.waitForFunction(() => !document.querySelector(".screen-veil"));
  await wait(1700);
  await check("a program on an account's Desktop", true);
  await panel.click({ position: { x: 60, y: 60 } });
  await check("a click on an account's Desktop", false);
  await idle();
  await page.keyboard.press("Control+c");
  await check("the copy keys on an account's Desktop", false);
  assert.deepEqual(errors, []);
  assert.deepEqual(wrong, []);
  console.log("PASS: a copy the user made on the screen is read out only, a program's is shown");
} catch (error) {
  if (process.env.CAGE_FAIL_SHOTS) await page.screenshot({ path: `${process.env.CAGE_FAIL_SHOTS}/guest-copy-notice.png` }).catch(() => {});
  throw error;
} finally { await browser.close(); await display.close(); }
