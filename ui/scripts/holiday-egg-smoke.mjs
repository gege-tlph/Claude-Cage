import assert from "node:assert/strict";
import { createWorkbench } from "./workbench-fixture.mjs";
import { HOLIDAY_COLORS, holidayOn } from "../src/holiday.mjs";

// The holiday egg (holiday-logo.jsx): the development server takes the
// holiday from the address, so this runs on any day. The crab waves, breaks
// out, then snow falls or fireworks go off; the quip is a holiday one; the
// home page has its scene behind the content, lively during the show, and
// the interface the holiday's accent. Without motion it is out at once. An
// ordinary day shows the plain mark and none of it.
const base = (process.env.CAGE_UI_URL || "http://127.0.0.1:5198/").replace(/\/?$/, "/");
const lines = {
  christmas: ["圣诞特赦：小螃蟹放风一天", "笼门没锁，圣诞老人干的", "今年的 bug 都打包寄给圣诞老人了", "小螃蟹戴好帽子，横着去过节了", "平安夜，愿你的代码平平安安", "圣诞老人也在排队等编译"],
  newyear: ["新年大赦：小螃蟹出笼一天", "新的一年，bug 少一点，头发多一点", "旧年的 TODO，就留在旧年吧", "跨年请远离生产环境", "新年第一个 commit，写点好的", "小螃蟹出去看烟花了，笼子替它值班"],
  springfestival: ["新春特赦：小螃蟹出笼拜年", "小螃蟹给你发红包了，里面装的是 bug", "恭喜发财，编译通过", "今年的 bug 留给年兽吧", "过年不加班，代码也回家过年", "财神螃蟹到，横着走进来"],
};

async function open(query, { reduced = false, holidayTheme = true } = {}) {
  return createWorkbench({
    url: `${base}${query}`,
    clientContext: { mode: "local", connection_id: "local", client_platform: "windows", server_platform: "windows" },
    async beforeNavigate(page, state) {
      if (reduced) await page.emulateMedia({ reducedMotion: "reduce" });
      state.appearance.holidayTheme = holidayTheme;
      Object.assign(state.status, { ready: true, vm_running: true, local_vm_storage: true, safety: { gate: { mode: "open", until: new Date(Date.now() + 3600000).toISOString() } } });
      await page.route("**/api/environment/guest-systems", route => route.fulfill({ json: { fresh: false, available: false } }));
    },
  });
}

for (const holiday of ["christmas", "newyear", "springfestival"]) {
  const { browser, page, errors } = await open(`?holiday=${holiday}`);
  try {
    const mark = page.locator(`.home-greeting .holiday-mark.holiday-${holiday}`);
    await mark.waitFor();
    // The page's scene behind the content, and the holiday's colours.
    await page.locator(`.welcome > .holiday-scene.holiday-scene-${holiday} canvas`).waitFor();
    const root = await page.evaluate(() => ({ holiday: document.documentElement.dataset.holiday,
      dark: document.documentElement.dataset.theme === "dark",
      accent: getComputedStyle(document.documentElement).getPropertyValue("--accent").trim() }));
    assert.equal(root.holiday, holiday);
    assert.equal(root.accent, HOLIDAY_COLORS[holiday][root.dark ? "dark" : "light"].accent, `${holiday}: accent`);
    // In the cage the hat is pressed, drawn behind the cage's frame.
    const behind = svg => {
      const wear = svg.querySelector(".holiday-wear-pressed");
      return Boolean(wear?.querySelector(".holiday-hat rect")) && !svg.querySelector(".holiday-wear-worn")
        && Boolean(wear.compareDocumentPosition(svg.querySelector(".cage-mark-frame")) & Node.DOCUMENT_POSITION_FOLLOWING);
    };
    assert.ok(await mark.evaluate(behind), `${holiday}: hat pressed in the cage`);
    // The sidebar's mark stays as it is.
    assert.equal(await page.locator(".sidebar-brand .cage-mark").count(), 1, `${holiday}: sidebar mark`);
    assert.equal(await page.locator(".sidebar-brand [class*=holiday]").count(), 0, `${holiday}: sidebar plain`);
    await page.locator(`.home-greeting .holiday-mark.holiday-escape`).waitFor();
    await page.locator(`.home-greeting .holiday-mark.holiday-out.holiday-show`).waitFor({ timeout: 8000 });
    await page.locator(".holiday-scene.holiday-scene-lively").waitFor({ timeout: 2000 });
    assert.equal(await mark.locator(".holiday-props .holiday-prop").count(), 2, `${holiday}: props`);
    // Out of the cage the hat is worn, over the cage.
    assert.equal(await mark.locator(".holiday-wear-pressed").count(), 0, `${holiday}: pressed hat gone`);
    assert.ok(await mark.locator(".holiday-wear-worn .holiday-hat rect").count() > 0, `${holiday}: hat worn`);
    const show = holiday === "christmas" ? ".holiday-flake" : ".holiday-burst";
    assert.ok(await mark.locator(show).count() > 0, `${holiday}: show`);
    const quip = await page.locator(".home-greeting-sub .typed").getAttribute("aria-label");
    assert.ok(lines[holiday].includes(quip), `${holiday}: quip ${quip}`);
    // Back on the home page the crab is out already and all is calm: a few
    // things falling, no show.
    await page.getByRole("button", { name: "Claude Desktop", exact: true }).first().click();
    await page.locator(".holiday-scene").waitFor({ state: "detached" });
    await page.locator(".sidebar-brand").first().click();
    await page.locator(".home-greeting .holiday-mark.holiday-out").waitFor();
    await page.locator(".holiday-scene canvas").waitFor();
    for (let at = 0; at < 15; at += 1) {
      assert.equal(await page.locator(".holiday-scene-lively, .holiday-show").count(), 0, `${holiday}: the show plays again`);
      await page.waitForTimeout(100);
    }
    assert.deepEqual(errors, [], holiday);
  } finally {
    await browser.close();
  }
}

{
  const { browser, page, errors } = await open("?holiday=christmas", { reduced: true });
  try {
    await page.locator(".home-greeting .holiday-mark.holiday-out").waitFor();
    assert.equal(await page.locator(".holiday-escape").count(), 0);
    await page.locator(".holiday-scene canvas").waitFor();
    assert.equal(await page.locator(".holiday-scene-lively").count(), 0);
    assert.deepEqual(errors, []);
  } finally {
    await browser.close();
  }
}

// The status bar has the sidebar's colour on every page, and its trim only
// under the home page's scene: not on another page, not under settings.
for (const holiday of ["christmas", "newyear", "springfestival"]) {
  const { browser, page, errors } = await open(`?holiday=${holiday}`);
  const bar = () => page.evaluate(() => {
    const style = getComputedStyle(document.querySelector("footer.status-bar"));
    // The pages' paper is tinted too: not the plain white or grey.
    const paper = getComputedStyle(document.documentElement).getPropertyValue("--paper").trim();
    return { tinted: paper.slice(1, 3) !== paper.slice(3, 5), same: style.backgroundColor === getComputedStyle(document.querySelector(".workspace-sidebar")).backgroundColor,
      trim: style.backgroundImage !== "none" };
  });
  try {
    await page.locator(".welcome > .holiday-scene canvas").waitFor();
    assert.deepEqual(await bar(), { tinted: true, same: true, trim: true }, `${holiday}: home`);
    await page.keyboard.press("Control+,");
    await page.locator(".status-bar-host.is-overlay > .status-bar").waitFor();
    assert.deepEqual(await bar(), { tinted: true, same: true, trim: false }, `${holiday}: settings`);
    await page.locator(".back-to-workspace").click();
    await page.locator(".status-bar-host:not(.is-overlay) > .status-bar").waitFor();
    assert.deepEqual(await bar(), { tinted: true, same: true, trim: true }, `${holiday}: home again`);
    await page.getByRole("button", { name: "Claude Desktop", exact: true }).first().click();
    await page.locator(".holiday-scene").waitFor({ state: "detached" });
    assert.deepEqual(await bar(), { tinted: true, same: true, trim: false }, `${holiday}: another page`);
    assert.deepEqual(errors, []);
  } finally {
    await browser.close();
  }
}

// Turned off in settings over the home page, the page drops all of it at
// once, the quip too; turned on again, it is back.
{
  const { browser, page, errors } = await open("?holiday=christmas");
  const quip = () => page.locator(".home-greeting-sub .typed").getAttribute("aria-label");
  const turn = async () => {
    await page.keyboard.press("Control+,");
    await page.getByRole("button", { name: "外观" }).first().click();
    await page.getByRole("switch", { name: "节日主题" }).click();
    await page.locator(".back-to-workspace").click();
  };
  try {
    await page.locator(".welcome > .holiday-scene canvas").waitFor();
    assert.ok(lines.christmas.includes(await quip()));
    await turn();
    await page.locator(".holiday-mark, .holiday-scene").first().waitFor({ state: "detached" });
    assert.ok(!lines.christmas.includes(await quip()), `off: ${await quip()}`);
    await turn();
    await page.locator(".welcome > .holiday-scene canvas").waitFor();
    assert.ok(lines.christmas.includes(await quip()), `on again: ${await quip()}`);
    assert.deepEqual(errors, []);
  } finally {
    await browser.close();
  }
}

// With the holiday theme off (外观 › 节日主题), a holiday looks like any
// other day.
{
  const { browser, page, errors } = await open("?holiday=springfestival", { holidayTheme: false });
  try {
    await page.locator(".home-greeting .welcome-logo").waitFor();
    await page.waitForTimeout(500);
    assert.equal(await page.locator(".holiday-mark, .holiday-scene").count(), 0);
    assert.equal(await page.evaluate(() => document.documentElement.dataset.holiday), undefined);
    assert.ok(!lines.springfestival.includes(await page.locator(".home-greeting-sub .typed").getAttribute("aria-label")));
    assert.deepEqual(errors, []);
  } finally {
    await browser.close();
  }
}

if (!holidayOn(new Date())) {
  const { browser, page, errors } = await open("");
  try {
    await page.locator(".home-greeting .welcome-logo").waitFor();
    assert.equal(await page.locator(".holiday-mark, .holiday-scene").count(), 0);
    assert.equal(await page.evaluate(() => document.documentElement.dataset.holiday), undefined);
    assert.deepEqual(errors, []);
  } finally {
    await browser.close();
  }
}
console.log("holiday egg smoke passed");
