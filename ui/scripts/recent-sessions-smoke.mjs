import assert from "node:assert/strict";
import { createWorkbench } from "./workbench-fixture.mjs";

// The home page's recent sessions (12-08), checked against the real backend
// on 12-09. A session already open in a terminal is shown there: the row
// used to do nothing, because opening ignores a running session. Others
// resume in a new terminal. Four rows, newest first.
const workspace = "/Users/shihao/.claude-cage-workspace";
const at = minutes => new Date(Date.now() - minutes * 60000).toISOString();
const id = n => `12345678-1234-4321-aaaa-12345678900${n}`;
const sessions = [
  { id: id(1), workspace, title: "已在终端里打开", updated_at: at(3), running: true, revision: 1 },
  { id: id(2), workspace, title: "可以继续的会话", updated_at: at(8), revision: 1 },
  { id: id(3), workspace, title: "第三条", updated_at: at(30), revision: 1 },
  { id: id(4), workspace, title: "第四条", updated_at: at(120), revision: 1 },
  { id: id(5), workspace, title: "第五条（不显示）", updated_at: at(3000), revision: 1 },
];
const opened = [];
let state;
const { browser, page, errors } = await createWorkbench({
  cliRequest: async (route, path) => {
    if (path === "/cli/sessions") return route.fulfill({ json: { sessions, notice: "" } });
    const account = path.match(/^\/cli\/sessions\/([^/]+)\/account$/);
    if (account) return route.fulfill({ json: { session: { id: account[1] }, supported: false, candidates: [] } });
    const session = sessions.find(item => path.includes(item.id));
    if (session && path.endsWith("/open")) {
      opened.push(session.id);
      const terminal = { id: "resumed-terminal", kind: "claude", workspace, title: session.title, cli_session_id: session.id };
      state.terminals = [...state.terminals, terminal];
      return route.fulfill({ json: { ...session, desktop_terminal_id: terminal.id } });
    }
    return route.fulfill({ json: { sessions: [], notice: "" } });
  },
  async beforeNavigate(page, fixtureState) {
    state = fixtureState;
    Object.assign(state.status, { ready: true, vm_running: true, safety: { gate: { mode: "open", until: new Date(Date.now() + 3600000).toISOString() } } });
    state.terminals = [{ id: "open-terminal", kind: "claude", workspace, title: "已在终端里打开", cli_session_id: id(1) }];
  },
});
const consoleErrors = [];
page.on("console", message => { if (message.type() === "error") consoleErrors.push(message.text().slice(0, 300)); });
const goHome = async () => {
  await page.locator(".sidebar-brand").click();
  await page.locator(".welcome").waitFor();
};
try {
  const rows = page.locator(".home-recent li .home-recent-title");
  await rows.first().waitFor();
  assert.deepEqual(await rows.allInnerTexts(), ["已在终端里打开", "可以继续的会话", "第三条", "第四条"]);
  // An open session: its terminal comes to the front, nothing is reopened.
  await page.locator(".home-recent li", { hasText: "已在终端里打开" }).locator("button").click();
  await page.locator(".welcome").waitFor({ state: "hidden" });
  assert.deepEqual(opened, []);
  // Back home; the menu's 继续会话 does the same.
  await goHome();
  await page.locator(".welcome").waitFor();
  await page.locator(".home-recent li", { hasText: "已在终端里打开" }).locator("button").click({ button: "right" });
  await page.locator(".home-recent-menu [role=menuitem]", { hasText: "继续会话" }).click();
  await page.locator(".welcome").waitFor({ state: "hidden" });
  assert.deepEqual(opened, []);
  // A closed session resumes in a new terminal.
  await goHome();
  await page.locator(".home-recent li", { hasText: "可以继续的会话" }).locator("button").click();
  await page.locator(".welcome").waitFor({ state: "hidden" });
  assert.deepEqual(opened, [id(2)]);
  // Renaming a session says so.
  await goHome();
  await page.locator(".home-recent li", { hasText: "第三条" }).locator("button").click({ button: "right" });
  await page.locator(".home-recent-menu [role=menuitem]", { hasText: "重命名" }).click();
  await page.getByRole("dialog", { name: "重命名会话" }).waitFor();
  assert.deepEqual(errors, []);
} catch (error) {
  if (process.env.SHOT) await page.screenshot({ path: process.env.SHOT });
  console.error("page errors:", errors, consoleErrors);
  throw error;
} finally {
  await browser.close();
}
console.log("recent sessions smoke passed");
