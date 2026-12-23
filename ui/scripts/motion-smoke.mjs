// The interface's own motion (src/motion.css, fold.jsx, list-motion.mjs),
// against isolated API fixtures: what changes place passes through places in
// between, and with reduced motion it is there in one step. Rows that change
// twice in a row do not break the page.
import assert from "node:assert/strict";
import { createWorkbench, openSettings } from "./workbench-fixture.mjs";

const proxy = {
  sources: [
    { id: "a", name: "旅行订阅", kind: "url", updated_at: "2026-12-23T08:00:00Z", nodes: ["洛杉矶 01", "洛杉矶 02", "东京 01", "新加坡 01"].map((name, i) => ({ id: `n${i}`, name, type: "trojan" })) },
    { id: "b", name: "住宅代理", kind: "url", updated_at: "2026-12-23T08:00:00Z", nodes: [{ id: "exit", name: "住宅 01", type: "vless" }] },
  ],
  selected: "exit", route: ["n1", "exit"], active: true, running: true, core_available: true, port: 17896, state_label: "", route_error: "",
};

// watch: the elements whose places are read every frame; "::before" reads the
// left edge of a group's highlight. Returns the distinct places passed through.
const places = (page, watch, click, times = 1) => page.evaluate(async ({ watch, click, times }) => {
  const find = ([selector, text]) => [...document.querySelectorAll(selector)].find((node) => !node.disabled && (!text || node.textContent.trim() === text || node.getAttribute("aria-label") === text));
  const read = () => watch.endsWith("::before") ? getComputedStyle(document.querySelector(watch.slice(0, -8)), "::before").left
    : [...document.querySelectorAll(watch)].map((node) => { const box = node.getBoundingClientRect(); return `${Math.round(box.top)}+${Math.round(box.height)}`; }).join(" ");
  const seen = [read()];
  for (let time = 0; time < times; time++) {
    find(click).click();
    const until = performance.now() + (time === times - 1 ? 450 : 60);
    while (performance.now() < until) {
      await new Promise(requestAnimationFrame);
      const now = read();
      if (now !== seen.at(-1)) seen.push(now);
    }
  }
  return seen;
}, { watch, click, times });

const grants = ["first", "second", "third"].map((name) => ({ key: name, kind: "plugin", name, permissions: [] }));
const hostTools = { directory: "/tmp/plugins", enabled: true, running: true, available: true, folders: [], plugins: [], catalog: [], entries: [], drafts: [] };

const checks = [];
for (const reduced of [false, true]) {
  const { page, browser, errors } = await createWorkbench({
    beforeNavigate: async (page, state) => {
      state.status.local_vm_storage = true;
      let kept = grants;
      await page.route("**/api/host-tools**", (route) => {
        if (route.request().method() === "POST") kept = kept.filter((grant) => grant.key !== route.request().postDataJSON().revoke_grant);
        return route.fulfill({ json: { ...hostTools, grants: kept } });
      });
      await page.emulateMedia({ reducedMotion: reduced ? "reduce" : "no-preference" });
      await page.route("**/api/proxy", (route) => route.fulfill({ json: proxy }));
      await page.route("**/api/proxy/logs", (route) => route.fulfill({ json: { lines: [] } }));
    },
  });
  const crashes = [];
  page.on("pageerror", (error) => crashes.push(error.message));
  // At least three places in between, or at most one step.
  const moves = async (name, ...rest) => {
    const seen = await places(page, ...rest);
    if (reduced) assert.ok(seen.length <= 2, `${name} with reduced motion: ${seen.join(" | ")}`);
    else assert.ok(seen.length >= 5, `${name} did not move: ${seen.join(" | ")}`);
    checks.push(`${name}${reduced ? " (reduced)" : ""}`);
    return seen;
  };
  try {
    await openSettings(page);
    await page.getByRole("navigation", { name: "设置分组" }).getByRole("button", { name: "网络与代理", exact: true }).click();
    await page.getByRole("tab", { name: "节点", exact: true }).click();
    await page.locator(".proxy-region-group").first().waitFor();
    await page.waitForTimeout(400);

    await moves("the tab highlight", ".proxy-tabs::before", [".proxy-tabs button", "诊断"]);
    await page.getByRole("tab", { name: "节点", exact: true }).click();
    await page.waitForTimeout(400);
    await moves("a chain's rows trading places", ".proxy-route-hop", [".proxy-hop-tools button", "下移"]);
    await moves("a group of nodes folding", ".proxy-region-group", [".proxy-region-group-header"]);
    // Its rows are cut at the frame, not above it.
    const cut = await page.evaluate(async () => {
      const header = document.querySelector(".proxy-region-group-header");
      if (!header.closest(".proxy-region-group").querySelector(".fold")) { header.click(); await new Promise((done) => setTimeout(done, 400)); }
      header.click();
      let empty = 0, frames = 0;
      for (const until = performance.now() + 180; performance.now() < until;) {
        await new Promise(requestAnimationFrame);
        const fold = document.querySelector('.fold[data-moving="close"]');
        if (!fold) continue;
        frames += 1;
        const body = fold.firstElementChild, row = body.getBoundingClientRect(), frame = fold.getBoundingClientRect();
        if (getComputedStyle(body).overflowY !== "visible") empty = Math.max(empty, frame.height - row.height);
      }
      return { empty: Math.round(empty), frames };
    });
    if (!reduced) assert.ok(cut.frames > 3 && cut.empty <= 6, `an empty band while folding: ${JSON.stringify(cut)}`);
    await moves("高级", ".settings-disclosure-card", [".settings-disclosure-card > summary"]);
    // Twice, the second while the first still moves.
    const twice = await places(page, ".proxy-route-hop", [".proxy-hop-tools button", "下移"], 2);
    assert.equal(twice.at(-1), twice[0], "two moves in a row did not end where they started");

    // The page's 「?」 opens under its button and moves nothing.
    const help = page.getByRole("button", { name: "代理使用说明", exact: true });
    await page.waitForTimeout(400);
    const before = await page.locator(".proxy-tab-row").boundingBox();
    await help.click();
    const popup = page.getByRole("dialog", { name: "代理使用说明" });
    await popup.waitFor();
    assert.deepEqual(await page.locator(".proxy-tab-row").boundingBox(), before, "the help moved the page");
    const button = await help.boundingBox(), box = await popup.boundingBox();
    assert.ok(box.y >= button.y + button.height && box.y + box.height <= page.viewportSize().height, "the help is not under its button, in the window");
    await page.keyboard.press("ArrowDown");
    await page.waitForFunction(() => document.querySelector(".proxy-help-popover").scrollTop > 0);
    await page.keyboard.press("Escape");
    await popup.waitFor({ state: "detached" });
    assert.ok(await help.evaluate((node) => node === document.activeElement), "Escape did not return to the button");
    checks.push(`help popup${reduced ? " (reduced)" : ""}`);

    // The rows below a removed one move up and keep their height.
    await page.reload();
    await page.getByRole("button", { name: "插件", exact: true }).click();
    await page.locator(".plugin-market-entry", { hasText: "插件设置" }).click();
    await page.locator(".plugin-grant-row").nth(2).waitFor();
    await page.waitForTimeout(400);
    const rows = await moves("a grant taken back", ".plugin-grant-row", [".plugin-grant-row button"]);
    const heights = new Set(rows.flatMap((row) => row.split(" ").map((place) => place.split("+")[1])));
    assert.equal(heights.size, 1, `rows changed their height on the way: ${rows.join(" | ")}`);
    assert.deepEqual(crashes, []);
    assert.deepEqual(errors || [], []);
  } finally {
    await browser.close();
  }
}
console.log(JSON.stringify({ passed: true, checks }));
