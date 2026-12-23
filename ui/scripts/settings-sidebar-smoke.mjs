// The settings sidebar in low windows, in both languages and at 界面字号 14 and
// 18: every section can be reached by wheel and by key, nothing scrolls
// sideways, no name leaves its row, no focus ring is cut, and choosing a
// section moves no other. A stand-in for the backend; nothing here reaches a
// running Cage.
import assert from "node:assert/strict";
import { createWorkbench, openSettings } from "./workbench-fixture.mjs";

for (const lang of ["zh", "en"]) {
  const { browser, page, errors } = await createWorkbench({
    beforeNavigate: async (page, state) => {
      if (lang === "en") state.language = { ...state.language, language: "en", active: "en" };
    },
  });
  const rows = page.locator(".settings-sidebar nav button");
  const places = () => rows.evaluateAll((all) => all.map((row) => { const { left, top, width, height } = row.getBoundingClientRect(); return [left, top, width, height].map(Math.round); }));
  try {
    await openSettings(page, { lang });
    // The page slides in; its places count once it stands.
    await page.waitForFunction(() => document.querySelector(".settings-page")?.getAnimations().length === 0);
    for (const font of [14, 18]) for (const [width, height] of [[804, 461], [804, 541], [820, 578], [1280, 700]]) {
      const at = `${lang} ${font}px ${width}x${height}`;
      await page.setViewportSize({ width, height });
      await page.evaluate((font) => { document.documentElement.style.setProperty("--ui-font-size", font + "px"); document.querySelector(".settings-sidebar nav").scrollTop = 0; document.activeElement.blur(); }, font);
      const last = rows.last();
      await last.focus();
      const keyed = await page.evaluate(() => {
        const nav = document.querySelector(".settings-sidebar nav"), box = nav.getBoundingClientRect();
        const row = document.activeElement.getBoundingClientRect();
        nav.scrollLeft = 99;
        // The ring is 4px around the row; the list's last 24px fade out.
        return { bottom: row.bottom - (Math.min(innerHeight, box.bottom) - 24), left: row.left - box.left, right: box.right - row.right, sideways: nav.scrollLeft, back: document.getElementById("settings-back").getBoundingClientRect().top };
      });
      assert.ok(keyed.bottom <= 1, `${at}: the last section is not in view by key (${keyed.bottom})`);
      assert.ok(keyed.left >= 4 && keyed.right >= 4, `${at}: the focus ring is cut (${keyed.left}, ${keyed.right})`);
      assert.equal(keyed.sideways, 0, `${at}: the list scrolls sideways`);
      assert.ok(keyed.back >= 0, `${at}: ← left the window`);
      const past = await rows.evaluateAll((all) => all.filter((row) => {
        const text = document.createRange();
        text.selectNodeContents(row);
        const box = row.getBoundingClientRect(), content = text.getBoundingClientRect();
        return content.right > box.right - 8 || content.top < box.top || content.bottom > box.bottom;
      }).map((row) => row.innerText));
      assert.deepEqual(past, [], `${at}: names past their row`);
      await page.evaluate(() => { document.querySelector(".settings-sidebar nav").scrollTop = 0; });
      await page.mouse.move(100, height - 60);
      await page.mouse.wheel(0, 600);
      await page.waitForFunction(() => document.querySelector(".settings-sidebar nav button:last-child").getBoundingClientRect().bottom <= innerHeight && [...document.querySelectorAll(".settings-sidebar nav button")].at(-1).getBoundingClientRect().bottom <= innerHeight - 20, undefined, { timeout: 3000 })
        .catch(() => assert.fail(`${at}: the wheel does not reach the last section`));
    }
    // The longest name, chosen: bolder, and nothing moves.
    await page.setViewportSize({ width: 820, height: 700 });
    for (const font of [14, 18]) {
      await page.evaluate((font) => { document.documentElement.style.setProperty("--ui-font-size", font + "px"); }, font);
      await rows.nth(3).click();
      await rows.nth(9).scrollIntoViewIfNeeded();
      const before = await places();
      await rows.nth(9).click();
      await page.locator(".settings-sidebar nav button.selected").and(rows.nth(9)).waitFor();
      assert.deepEqual(await places(), before, `${lang} ${font}px: choosing a section moved the list`);
    }
    // Opened on 关于 (the tray, 查看详情) in a low window: its row shows.
    await page.evaluate(() => { document.documentElement.style.setProperty("--ui-font-size", "14px"); });
    await page.setViewportSize({ width: 804, height: 461 });
    await rows.nth(3).click();
    await page.evaluate(() => window.dispatchEvent(new Event("cage-open-about")));
    await page.waitForFunction(() => { const row = document.querySelector('.settings-sidebar [aria-current="page"]').getBoundingClientRect(); return row.top > 0 && row.bottom <= innerHeight - 20; }, undefined, { timeout: 3000 })
      .catch(() => assert.fail(`${lang}: 关于 opened out of view`));
    assert.deepEqual(errors, []);
    console.log(`[${lang}] settings sidebar: every section in reach at 461, 541, 578 and 700, at 14 and 18 px, no name past its row.`);
  } finally {
    await browser.close();
  }
}
