// Who has the keyboard around a terminal: one that gets ready, connects again
// or shows with the window leaves it to a dialog or a field typed in elsewhere
// (views.jsx takeKeyboard), and gives nothing typed there to its program; a
// press on its tab or beside its text brings it back.
import assert from "node:assert/strict";
import { SESSION, lane, plain, run, runCases, wait } from "./environment-run-fixture.mjs";

const claude = { id: "t1", title: "整理发布说明", kind: "claude", cli_session_id: SESSION };
const first = { id: "t1", title: "构建" }, second = { id: "t2", title: "测试" };

// The terminals' streams, with what was typed into each kept in env.typed.
// preparing: the one whose session still starts.
const prepare = (preparing) => async (page, env) => {
  Object.assign(env, { typed: {}, connected: {} });
  await page.route("**/api/host-tools**", (route) => route.fulfill({ json: { available: true, enabled: true, folders: [], plugins: [], catalog: [], entries: [], drafts: [] } }));
  await page.routeWebSocket(/\/terminals\//, (socket) => {
    const id = /\/terminals\/([^/]+)\//.exec(new URL(socket.url()).pathname)[1];
    env.sockets.set(id, socket);
    env.connected[id] = (env.connected[id] || 0) + 1;
    socket.onMessage((message) => {
      const value = JSON.parse(message);
      if (value.type === "input") env.typed[id] = (env.typed[id] || "") + value.data;
    });
    if (preparing === id) socket.send(JSON.stringify({ type: "cli-startup", pending: true }));
    const output = Buffer.from("~/design-lab $ npm test\r\n");
    socket.send(JSON.stringify({ type: "history", offset: 0, size: output.length, reset: true }));
    socket.send(output);
  });
};
const where = (page) => page.evaluate(() => {
  const at = document.activeElement;
  return `${at.closest("[data-terminal-pane]")?.dataset.terminalPane || ""} ${at.tagName}.${at.className}`;
});
// What is typed next goes to the terminal's program, and nothing went before.
const typesIn = async (page, env, id, what) => {
  const before = env.typed[id] || "";
  await page.keyboard.type("ls");
  await wait(150);
  assert.equal((env.typed[id] || "").slice(before.length), "ls", `${what}: the keyboard is on ${await where(page)}`);
};
const shown = (page) => lane(page).locator(".terminal-host:not(.terminal-preparing) .xterm-rows").getByText("npm test").waitFor();
const showWindow = (page, visible) => page.evaluate((visible) => {
  window.cageWindowVisible = visible;
  window.dispatchEvent(new Event("cage-window-visibility"));
}, visible);
const renaming = async (page, id) => {
  const row = page.locator(`.workspace-sidebar [data-tab-id="terminal:${id}"]`);
  await row.hover();
  await row.getByRole("button", { name: "重命名", exact: true }).click();
  const field = page.getByRole("dialog", { name: "重命名标签", exact: true }).getByLabel("标签名称");
  await field.waitFor();
  return field;
};
const searching = async (page) => {
  await page.locator(".host-plugins-entry").click();
  await page.locator('#plugin-sidebar[data-open="true"]').waitFor();
  const field = page.locator("#plugin-sidebar input[type=search]");
  await field.click();
  return field;
};

run("a session that gets ready leaves the keyboard to the dialog", { running: true, terminals: [claude, second], prepare: prepare("t1") }, async ({ page, env, openTab }) => {
  await openTab("t1");
  await page.getByText("正在准备 Claude 会话…", { exact: true }).waitFor();
  const field = await renaming(page, "t1");
  await field.fill("");
  await page.keyboard.type("release ");
  env.sockets.get("t1").send(JSON.stringify({ type: "cli-startup", pending: false }));
  env.sockets.get("t1").send(Buffer.from("> "));
  await shown(page);
  await wait(200);
  await page.keyboard.type("notes");
  assert.equal(await field.inputValue(), "release notes");
  assert.deepEqual(env.typed, {}, "typed into Claude");
  await page.keyboard.press("Escape");
  await field.waitFor({ state: "detached" });
  await typesIn(page, env, "t1", "the dialog closed");
});

run("the window back from the taskbar leaves the keyboard to the dialog", { running: true, terminals: [first, second], prepare: prepare() }, async ({ page, env, openTab }) => {
  await openTab("t1");
  await shown(page);
  const field = await renaming(page, "t1");
  await field.fill("");
  await page.keyboard.type("build ");
  await showWindow(page, false);
  await wait(200);
  await showWindow(page, true);
  await wait(300);
  await page.keyboard.type("server");
  assert.equal(await field.inputValue(), "build server");
  assert.deepEqual(env.typed, {}, "typed into the terminal");
  await page.keyboard.press("Escape");
  await field.waitFor({ state: "detached" });
  await typesIn(page, env, "t1", "the dialog closed");
  await showWindow(page, false);
  await wait(200);
  await showWindow(page, true);
  await wait(300);
  await typesIn(page, env, "t1", "the window came back with no dialog open");
});

run("a terminal that connects again leaves a field its keyboard", { running: true, terminals: [first, second], prepare: prepare() }, async ({ page, env, openTab }) => {
  await openTab("t1");
  await shown(page);
  const field = await searching(page);
  await page.keyboard.type("git");
  const { connected } = env, before = connected.t1;
  env.sockets.get("t1").close();
  for (let waited = 0; connected.t1 === before && waited < 8000; waited += 50) await wait(50);
  assert.equal(connected.t1, before + 1, "it did not connect again");
  await wait(300);
  await page.keyboard.type("hub");
  assert.equal(await field.inputValue(), "github");
  assert.deepEqual(env.typed, {}, "typed into the terminal");
  // Gone to another terminal, the user is done with the field.
  await page.keyboard.press("Control+Tab");
  await page.locator('[data-terminal-pane="terminal:t2"]:not([hidden])').waitFor();
  await wait(200);
  await typesIn(page, env, "t2", "Ctrl+Tab");
});

run("the tab of the terminal on screen brings the keyboard back", { running: true, terminals: [first, second], prepare: prepare() }, async ({ page, env, openTab }) => {
  await openTab("t1");
  await shown(page);
  const away = () => page.evaluate(() => document.activeElement.blur());
  await away();
  await openTab("t1");
  await typesIn(page, env, "t1", "a click on its tab");
  await page.locator('.workspace-sidebar [data-tab-id="terminal:t1"] [role=tab]').focus();
  await page.keyboard.press("Enter");
  await typesIn(page, env, "t1", "Enter on its tab");
});

run("a press beside the text keeps the keyboard in the terminal", { running: true, terminals: [first], prepare: prepare() }, async ({ page, env, openTab }) => {
  await openTab("t1");
  await shown(page);
  // Below the last line there is room at most heights: at one of these.
  const spots = () => lane(page).locator(".terminal-view").evaluate((view) => {
    const host = view.querySelector(".terminal-host").getBoundingClientRect(), edge = view.getBoundingClientRect();
    const below = { x: host.left + 60, y: host.bottom - 2 };
    return { edge: { x: edge.left + 6, y: edge.top + 60 },
      below: document.elementFromPoint(below.x, below.y)?.classList.contains("terminal-host") ? below : null };
  });
  let at = await spots();
  for (let height = 821; !at.below && height < 840; height += 3) {
    await page.setViewportSize({ width: 1280, height });
    await wait(150);
    at = await spots();
  }
  assert.ok(at.below, "no room below the last line at any height");
  await page.locator(".terminal-lane:not([hidden]) .xterm-screen").click();
  await page.evaluate(() => {
    window.left = 0;
    document.activeElement.addEventListener("blur", () => { window.left++; });
  });
  for (const [place, { x, y }] of Object.entries(at)) {
    await page.mouse.click(x, y);
    await typesIn(page, env, "t1", `a press ${place}, typing`);
    assert.equal(await page.evaluate(() => window.left), 0, `${place}: the keyboard left, which ends what an input method composes`);
  }
  for (const [place, { x, y }] of Object.entries(at)) {
    await page.evaluate(() => document.activeElement.blur());
    await page.mouse.click(x, y);
    await typesIn(page, env, "t1", `a press ${place}`);
  }
});

run("a new terminal is typed in at once", { running: true, terminals: [first], prepare: prepare() }, async ({ page, env, openTab }) => {
  await openTab("t1");
  await shown(page);
  await page.getByRole("button", { name: /^在 .* 新建终端$/ }).first().click();
  await plain(page).click();
  await page.locator('[data-terminal-pane="terminal:term-new-1"]:not([hidden])').waitFor();
  await shown(page);
  await typesIn(page, env, "term-new-1", "新建终端");
});

await runCases("terminal focus");
