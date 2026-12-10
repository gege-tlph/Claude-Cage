import assert from "node:assert/strict";
import { mkdir } from "node:fs/promises";
import { createWorkbench } from "./workbench-fixture.mjs";

// Project selection serves the home page only (user 12-11):
// - home: the one highlight is the current project; a click on another
//   project makes it current, a click on the current one opens/closes it;
// - elsewhere: project rows carry no highlight and a click only opens/closes;
//   opening a terminal makes its project current; a collapsed project that
//   holds the terminal on screen shows a dot.
const engine = process.env.CAGE_TEST_BROWSER || "chromium";
const output = process.env.CAGE_TEST_CAPTURE || "/tmp/cage-sidebar-project-select";
const docsPath = "/Users/shihao/Projects/docs";
let state;
const fixture = await createWorkbench({ url: process.env.CAGE_UI_URL || "http://127.0.0.1:5217",
  beforeNavigate: (_page, current) => {
    const workspace = current.settings.workspace;
    current.status.project_groups = [
      { workspace, name: "工作区", folders: [workspace] },
      { workspace: docsPath, name: "产品文档", folders: [docsPath] },
    ];
  },
});
state = fixture.state;
const { page, browser, errors } = fixture;
try {
  state.status.ready = state.status.vm_running = true;
  state.terminals = [{ id: "docs-term", workspace: docsPath, title: "文档终端" }];
  const heading = name => page.locator(".project-disclosure").filter({ hasText: name });
  const work = heading("工作区"), docs = heading("产品文档");
  const docsTab = page.getByRole("region", { name: "项目 产品文档", exact: true }).getByRole("tab", { name: "文档终端" });
  await docsTab.waitFor();
  const currentCount = () => page.locator(".project-heading.current-project").count();

  // Home.
  assert.equal(await work.getAttribute("aria-current"), "true");
  assert.equal(await currentCount(), 1);
  await docs.click();
  assert.equal(await docs.getAttribute("aria-current"), "true", "home: a click on another project makes it current");
  assert.equal(await work.getAttribute("aria-current"), null);
  assert.equal(await docs.getAttribute("aria-expanded"), "true", "selecting does not open or close");
  await docs.click();
  assert.equal(await docs.getAttribute("aria-expanded"), "false", "home: a click on the current project closes it");
  await docs.press("Enter");
  assert.equal(await docs.getAttribute("aria-expanded"), "true", "Enter is a click");
  await work.click();
  assert.equal(await work.getAttribute("aria-current"), "true");

  // A terminal on screen.
  await docsTab.click();
  await page.locator(".project-heading.current-project").waitFor({ state: "detached" });
  assert.equal(await currentCount(), 0, "other pages: no project row is highlighted");
  assert.equal(await docsTab.getAttribute("aria-selected"), "true", "the terminal on screen is the highlight");
  const workExpanded = await work.getAttribute("aria-expanded");
  await work.click();
  assert.notEqual(await work.getAttribute("aria-expanded"), workExpanded, "other pages: a click opens or closes");
  assert.equal(await currentCount(), 0, "other pages: a click does not select");
  assert.equal(await docsTab.getAttribute("aria-selected"), "true", "the main area keeps its terminal");

  // The dot: a collapsed project holding the terminal on screen.
  const dot = docs.locator(".project-screen-dot");
  assert.equal(await dot.count(), 0);
  await docs.click();
  assert.equal(await docs.getAttribute("aria-expanded"), "false");
  await dot.waitFor();
  await page.mouse.move(600, 400);
  await page.waitForTimeout(400);
  await mkdir(output, { recursive: true });
  await page.locator(".workspace-sidebar, aside").first().screenshot({ path: `${output}/${engine}-dot.png` });
  await docs.press("ArrowRight");
  assert.equal(await docs.getAttribute("aria-expanded"), "true");
  assert.equal(await dot.count(), 0);

  // Back home: the terminal's project is current.
  await page.getByRole("button", { name: "首页", exact: true }).first().click();
  await page.locator(".project-heading.current-project").waitFor();
  assert.equal(await docs.getAttribute("aria-current"), "true", "opening a terminal made its project current");
  assert.equal(await dot.count(), 0, "no dot on the home page");
  assert.deepEqual(errors, []);
  console.log(`${engine}: home selects, other pages only open/close, terminal makes its project current, on-screen dot`);
} finally { await browser.close(); }
