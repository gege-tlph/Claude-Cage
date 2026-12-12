// Closing a project's last terminal goes to the home page and stays there,
// with the browser holding pages (user 12-13: it showed the home page, then
// the browser's page a moment later, when the next browser state found no
// tab shown and put the browser's own there). Archiving a shown Claude
// conversation gives way to the project's next terminal, as a close does.
// SMOKE_LANG=en runs the same checks in English.
import assert from "node:assert/strict";
import { createWorkbench } from "./workbench-fixture.mjs";

const lang = process.env.SMOKE_LANG || "zh-CN";
const en = lang === "en";
const t = en
  ? { close: "Close terminal", confirm: "Close terminal", home: "Home", archive: "Archive", archiveConfirm: "Archive session", actions: (name) => `Actions for ${name}` }
  : { close: "关闭终端", confirm: "关闭终端", home: "首页", archive: "归档", archiveConfirm: "归档会话", actions: (name) => `${name} 的操作` };
const workspace = "/Users/shihao/.claude-cage-workspace";
const { browser, page, state, errors } = await createWorkbench({
  beforeNavigate: async (page, fixture) => {
    Object.assign(fixture.status, { ready: true, vm_running: true });
    fixture.tabs = [{ id: "web-1", kind: "web", url: "https://example.com/", title: "Example" }];
    fixture.active = "web-1";
    fixture.terminals = [
      { id: "term-1", title: "终端 1", workspace },
      { id: "claude-1", kind: "claude", title: "会话一", workspace, cli_session_id: "12345678-1234-4321-aaaa-123456789abc" },
    ];
    await page.route("**/api/cli/sessions/*/archive", async (route) => {
      fixture.terminals = fixture.terminals.filter((item) => item.id !== "claude-1");
      await route.fulfill({ json: { ok: true } });
    });
    if (en) await page.route("**/api/client/language", route => route.fulfill({ json: { language: lang, active: lang, system: lang } }));
  },
});
try {
  const row = page.getByRole("tab", { name: "终端 1", exact: true });
  const conversation = page.getByRole("tab", { name: "会话一", exact: true });
  await conversation.click();
  await page.waitForFunction(() => [...document.querySelectorAll('[role="tab"]')].some((tab) => tab.textContent.includes("会话一") && tab.getAttribute("aria-selected") === "true"));
  // Archiving the shown conversation: the project's other terminal comes up.
  await conversation.hover();
  await page.getByRole("group", { name: t.actions("会话一") }).getByRole("button", { name: t.archive, exact: true }).click();
  await page.getByRole("dialog").getByRole("button", { name: t.archiveConfirm, exact: true }).click();
  await conversation.waitFor({ state: "detached" });
  await page.waitForFunction(() => [...document.querySelectorAll('[role="tab"]')].some((tab) => tab.textContent.includes("终端 1") && tab.getAttribute("aria-selected") === "true"));
  await page.waitForTimeout(1500);
  assert.equal(await row.getAttribute("aria-selected"), "true", "the project's next terminal is not shown after the archive");
  const browserShown = () => page.evaluate(() => Boolean(document.querySelector(".remote-view:not([hidden])")?.getClientRects().length));
  // Closing it: the terminal ran nothing the fixture knows of, so it asks.
  await row.hover();
  await page.getByRole("group", { name: t.actions("终端 1") }).getByRole("button", { name: t.close, exact: true }).click();
  await page.getByRole("dialog").getByRole("button", { name: t.confirm, exact: true }).click();
  await row.waitFor({ state: "detached" });
  // Through several status reads and browser states, the home page stays.
  const home = page.locator(".workspace-sidebar").getByRole("button", { name: t.home, exact: true });
  for (let i = 0; i < 12; i++) {
    await page.waitForTimeout(500);
    assert.equal(await browserShown(), false, `the browser's page came up ${(i + 1) * 0.5}s after the last terminal closed`);
    assert.equal(await home.getAttribute("aria-current"), "page", `the home page is not current ${(i + 1) * 0.5}s after the close`);
  }
  assert.deepEqual(state.terminals, []);
  assert.deepEqual(errors, []);
  console.log(`last terminal close (${lang}): archiving the shown conversation shows the next terminal; closing the last one goes home and stays with browser pages open`);
} finally {
  await browser.close();
}
