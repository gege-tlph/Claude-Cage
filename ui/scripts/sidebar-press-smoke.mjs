// 展开侧栏 while the collapsed sidebar comes and goes around the pointer
// (src/sidebar-peek.mjs, src/sidebar-corner.jsx): one click pins the sidebar,
// however long the pointer rested before the press and whatever slid or faded
// in between press and release. With 插件 or SSH's list open in the floating
// sidebar the button is at the same point, and the click closes neither.
import assert from "node:assert/strict";
import { createWorkbench } from "./workbench-fixture.mjs";

// The rests before a press, around the times the button (80 ms) and the
// sidebar (250 ms) take to come; and how long a hand holds the button.
const RESTS = [40, 80, 150, 200, 250, 400, 700], HELD = 90;
const shots = process.env.CAGE_SMOKE_SHOTS;
const { page, browser, errors } = await createWorkbench({
  viewport: { width: 1280, height: 760 },
  async beforeNavigate(page, state) {
    const project = "/Users/me/Projects/one";
    Object.assign(state.status, { ready: true, vm_running: true, local_vm_storage: true, projects: [project], environment_directory: project });
    state.settings.workspace = project;
    state.terminals = [{ id: "one", kind: "claude", workspace: project, title: "整理发布说明" }];
    // Claude Desktop runs, its screen out of reach: its page's header is away
    // (app-page-header.jsx), and 展开侧栏 is in the page's corner.
    await page.route("**/api/claude-desktop**", (route) => route.fulfill({ json: { installed: true, running: true, managed: true, version: "1.0" } }));
    await page.route("**/api/host-tools**", (route) => {
      const { pathname } = new URL(route.request().url());
      return route.fulfill({ json: pathname.endsWith("/host-tools") ? { available: true, enabled: true, directory: "/plugins", plugins: [], catalog: [] }
        : pathname.endsWith("/market") ? { source: "", fetched: "2026-12-17T00:00:00Z", categories: [], entries: [] }
        : pathname.endsWith("/drafts") ? { items: [], ready: true } : {} });
    });
  },
});
const shot = (name) => shots && page.screenshot({ path: `${shots}/${name}.png` });
const wait = (ms) => page.waitForTimeout(ms);
const button = (name, in_ = page) => in_.getByRole("button", { name, exact: true }).first();
const floating = page.locator(".sidebar-peek"), docked = page.locator(".sidebar-docked"), corner = page.locator(".sidebar-corner-panel");

// The hand: a press soon after the last one at the same point is its second,
// as the system counts them.
let last = { time: 0, x: 0, y: 0, count: 0 }, at = [0, 0];
const move = async (x, y, steps = 4) => { await page.mouse.move(x, y, { steps }); at = [x, y]; };
const down = async () => {
  const time = Date.now(), again = time - last.time < 500 && Math.hypot(at[0] - last.x, at[1] - last.y) < 4;
  last = { time, x: at[0], y: at[1], count: again ? last.count + 1 : 1 };
  await page.mouse.down({ clickCount: last.count });
};
const up = () => page.mouse.up({ clickCount: last.count });
const press = async (held = HELD) => { await down(); await wait(held); await up(); };
const until = async (test, message, ms = 3000) => {
  for (const end = Date.now() + ms; !await test();) { assert.ok(Date.now() < end, message); await wait(20); }
};
const pinned = async () => await docked.count() === 1;
// The pointer over the page, the sidebar and the corner's button gone.
const away = async () => {
  await move(700, 300);
  await until(async () => await floating.count() === 1 && await floating.evaluate((node) => getComputedStyle(node).visibility) === "hidden", "the sidebar stayed");
  await until(async () => await corner.count() === 0 || await corner.evaluate((node) => node.getBoundingClientRect().right <= 0), "the corner's button stayed");
  await wait(Math.max(0, 520 - (Date.now() - last.time)));
};
const collapse = async () => {
  await wait(Math.max(0, 520 - (Date.now() - last.time)));
  await button("收起侧栏").click();
  last = { time: Date.now(), x: 0, y: 0, count: 0 };
  await away();
};
const missed = [];
// after(): what else has to hold once pinned; again(): back to where the next
// press starts.
const presses = async (name, spot, { rests = RESTS, arrive, after, again = collapse } = {}) => {
  for (const rest of rests) {
    await arrive?.();
    await move(...spot);
    await wait(rest);
    await press();
    await wait(60);
    const held = await pinned();
    await wait(200);
    if (!held || !await pinned()) {
      missed.push(`${name}, ${rest} ms`);
      // As a hand would: the same click once more.
      await press(); await wait(60);
      if (!await pinned()) { missed.push(`${name}, ${rest} ms, the second click`); await wait(520); await button("展开侧栏").click(); }
    } else if (after) { const wrong = await after(); if (wrong) missed.push(`${name}, ${rest} ms: ${wrong}`); }
    await again();
  }
};
page.setDefaultTimeout(10_000);
try {
  await button("收起侧栏").waitFor();
  const { x, y, width, height } = await button("收起侧栏").boundingBox(), spot = [x + width / 2, y + height / 2];
  await collapse();
  await presses("首页", spot);
  await button("展开侧栏").click(); await page.locator(".sidebar-tab", { hasText: "整理发布说明" }).click();
  await collapse();
  await presses("a terminal's page", spot, { rests: [200, 250] });

  // A press that ends elsewhere pins nothing, and the next click still does.
  await move(...spot); await wait(100); await down(); await move(500, 400); await up(); await wait(200);
  assert.equal(await pinned(), false, "a press that ended elsewhere pinned the sidebar");
  await move(...spot); await press(); await wait(60);
  if (!await pinned()) { missed.push("the click after a press that ended elsewhere"); await wait(520); await button("展开侧栏").click(); }
  await collapse();
  // Whatever comes over the button under the press, the click is the button's.
  await move(...spot); await wait(100); await down();
  await page.evaluate(() => { const over = document.createElement("div"); over.className = "press-cover"; over.style.cssText = "position:fixed;inset:0;z-index:99"; document.body.append(over); });
  await wait(HELD); await up(); await wait(60);
  await page.evaluate(() => document.querySelector(".press-cover").remove());
  if (await pinned()) await collapse(); else { missed.push("a press the page covered"); await away(); }
  // A double click shows the sidebar once.
  await move(...spot); await wait(200); await press(); await wait(60); await press(); await wait(200);
  if (await pinned()) await collapse(); else { missed.push("a double click"); await away(); }

  // A page whose header is away: the tab, and the corner that slides over it.
  await move(...spot); await until(() => floating.evaluate((node) => node.classList.contains("open")), "it did not open");
  await page.locator(".sidebar-peek .sidebar-link", { hasText: "Claude Desktop" }).click();
  await away();
  const tab = await page.locator(".sidebar-corner-tab").boundingBox(), edge = [2, tab.y + tab.height / 2];
  await presses("the tab", edge);
  // From the tab onto the corner it brought out, on the button and beside it.
  const out = { arrive: async () => { await move(...edge); await wait(130); } };
  await presses("the corner's button", spot, out);
  await presses("the corner beside its button", [8, 36], { ...out, rests: [40, 150, 400] });
  await presses("the corner under its button", [spot[0], 37], { ...out, rests: [40, 150, 400] });
  // Nothing of the guest's screen beside it is taken.
  assert.equal(await page.evaluate(() => [[8, 20], [30, 20], [48, 37], [60, 20]].some(([x, y]) => document.elementFromPoint(x, y)?.closest(".sidebar-corner, .sidebar-peek"))), false, "the hidden corner takes the pointer");

  // A sub-panel of the floating sidebar: it stays as it is, the button too.
  const open = async (entry, panel) => {
    await move(...spot); await until(() => floating.evaluate((node) => node.classList.contains("open")), "it did not open");
    await page.locator(".sidebar-peek").getByRole("button", { name: entry, exact: true }).first().click();
    await page.locator(`${panel}[data-open="true"]`).waitFor(); await wait(300);
  };
  const back = async (panel) => {
    if (!await page.locator(`${panel}[data-open="true"]`).count()) return;
    await wait(Math.max(0, 520 - (Date.now() - last.time)));
    await button("返回", page.locator(panel)).click();
    await page.locator(`${panel}[data-open="true"]`).waitFor({ state: "detached" });
    await wait(260);
  };
  await out.arrive(); await move(...spot);
  await until(() => floating.evaluate((node) => node.classList.contains("open")), "it did not open");
  await button("首页", floating).click(); await away();
  for (const [name, entry, panel, hasPage] of [["插件", "插件", ".plugin-sidebar", true], ["SSH 主机", "SSH 主机", ".ssh-sidebar", false]]) {
    const show = async () => {
      if (await pinned()) await collapse();
      if (hasPage) {
        await open(entry, panel);
        await page.locator(`${panel} .plugin-market-entry`).first().click();
        await page.locator(".management-page").waitFor();
      } else await open(entry, panel);
      await away();
    };
    const kept = async () => await page.locator(`${panel}[data-open="true"]`).count() !== 1 ? `${name} was closed`
      : hasPage && await page.locator(".management-page").count() !== 1 ? `the page of ${name} was closed` : "";
    await presses(`with ${name} open`, spot, { arrive: show, after: kept, again: () => back(panel) });
    // The button is where it always is, and 返回 beside it goes back.
    await show(); await move(...spot);
    await until(() => floating.evaluate((node) => node.classList.contains("open")), "it did not open");
    await wait(260); await shot(`press-${name}`);
    const there = await page.evaluate(([x, y]) => {
      const button = document.elementFromPoint(x, y)?.closest("button"), box = button?.getBoundingClientRect();
      return button && [button.getAttribute("aria-label"), box.x, box.y, box.width, box.height];
    }, spot);
    if (`${there}` !== `${["展开侧栏", x, y, width, height]}`) missed.push(`${there} is at the button's place with ${name} open`);
    await back(panel);
    assert.equal(await floating.count(), 1, "返回 pinned the sidebar");
    // A double click pins it and closes nothing either.
    await away(); await show(); await move(...spot); await wait(400); await press(); await wait(60); await press(); await wait(250);
    if (!await pinned() || await kept()) missed.push(`a double click with ${name} open`);
    await back(panel);
  }
  assert.deepEqual(missed, [], "clicks on 展开侧栏 that did not do their work");
  assert.deepEqual(errors, []);
  console.log("sidebar press smoke passed");
} catch (error) {
  if (errors.length) console.error("page errors:", errors.slice(0, 3));
  if (missed.length) console.error("missed:", missed);
  await shot("press-failed");
  throw error;
} finally {
  await browser.close();
}
