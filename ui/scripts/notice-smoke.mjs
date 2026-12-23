import assert from "node:assert/strict";
import { createWorkbench } from "./workbench-fixture.mjs";

// The block above the status bar, with the clipboard's own notices: a
// stand-in guest reports a failure, then copied files, which are told, and
// text the user copied, which is only read out (whose copy it is:
// guest-copy-notice-smoke.mjs). Nothing here reaches a running Cage.
// With CAGE_SHOTS set to a folder, each state is saved there.
const shots = process.env.CAGE_SHOTS || "";

for (const [width, height, theme, reducedMotion] of [[1280, 760, "light", "no-preference"], [820, 620, "dark", "reduce"]]) {
  let revision = 1, guest, copy = 0;
  const { browser, page, errors } = await createWorkbench({
    viewport: { width, height },
    mockWebSockets: false,
    nativeRequest: async ({ action }) => {
      if (action === "clipboardRevision") return revision;
      if (action === "clipboardSyncRead") return { text: "host", revision };
      if (action === "clipboardSyncWrite") return { revision: ++revision };
      return null;
    },
    beforeNavigate: async (page, state) => {
      await page.emulateMedia({ colorScheme: theme, reducedMotion });
      Object.assign(state.status, { ready: true, vm_running: true, network_open: true });
      await page.routeWebSocket("**/api/**", (socket) => {
        const path = new URL(socket.url()).pathname;
        // The sound stream is taken and stays quiet, as in workbench-fixture: a refused one
        // retries with backoff and then shows its own failure notice (7bf6195f), which
        // would replace the clipboard's in the middle of this test.
        if (path.endsWith("/api/audio")) {
          socket.send(JSON.stringify({ format: "s16le", sample_rate: 48000, channels: 2 }));
          return;
        }
        if (!path.endsWith("/api/clipboard")) return socket.close();
        guest = socket;
        socket.onMessage((data) => {
          const message = JSON.parse(data);
          if (message.serial) socket.send(JSON.stringify({ ack: message.serial }));
        });
        socket.send(JSON.stringify({ hello: { version: 1, os: "linux", session: "s", formats: ["text", "png", "files"], available: true, features: ["refusals", "copies", "resume"] } }));
      });
    },
  });
  const notice = page.locator(".notice");
  const fail = () => guest.send(JSON.stringify({ error: "剪贴板文件无法共享，请检查文件是否仍存在及读取权限。", copy: ++copy }));
  const succeed = () => guest.send(JSON.stringify({ files: "selection-" + copy, copy: ++copy }));
  const quiet = async () => {
    await page.evaluate(async () => (await import("/src/guest-hand.mjs")).handOnScreen());
    guest.send(JSON.stringify({ text: "copy " + copy, copy: ++copy }));
  };
  const done = "文件已复制到本机，可在本机粘贴";
  const heard = (text) => page.waitForFunction((text) => document.querySelector(".status-announcer")?.textContent === text, text);
  const shown = (visible) => page.evaluate((visible) => { window.cageWindowVisible = visible; window.dispatchEvent(new Event("cage-window-visibility")); }, visible);
  const gone = async () => {
    const started = Date.now();
    await notice.waitFor({ state: "detached", timeout: 15000 });
    return Date.now() - started;
  };
  const shot = async (name) => {
    if (shots) await page.screenshot({ path: `${shots}/${theme}-${width}-${name}.png`, animations: "disabled" });
  };
  try {
    await page.waitForTimeout(3000);
    await page.mouse.move(5, 5);
    // Another notice, such as the sound's, may show first.
    if (await notice.count()) await gone();

    // A failure: its whole text, above the status bar, for 10 seconds.
    fail();
    await notice.getByText("复制到本机失败", { exact: true }).waitFor();
    await notice.getByText("文件不存在或无法读取，请检查后重新复制", { exact: true }).waitFor();
    assert.equal(await notice.getAttribute("data-state"), "fail");
    const place = await notice.evaluate((element) => {
      const box = element.getBoundingClientRect(), bar = document.querySelector(".status-bar").getBoundingClientRect();
      const cut = [...element.querySelectorAll("p")].some((p) => p.scrollWidth > p.clientWidth + 1);
      return { inside: box.left >= 0 && box.right <= innerWidth, above: box.bottom <= bar.top, cut };
    });
    assert.deepEqual(place, { inside: true, above: true, cut: false });
    const at = Date.now();
    await page.waitForTimeout(500);
    await shot("failure");
    // Nothing that worked takes its place; it is read out all the same.
    succeed();
    await heard(done);
    assert.equal(await notice.locator("p").first().innerText(), "复制到本机失败");
    // Its time does not run while the window is not to be seen.
    await shown(false);
    await page.waitForTimeout(3000);
    await shown(true);
    // How it goes: faded within 130 ms, or at once without motion.
    await page.evaluate(() => {
      window.__leaving = [];
      const look = () => {
        const card = document.querySelector(".notice");
        if (card?.matches(".leaving")) window.__leaving.push([performance.now(), Number(getComputedStyle(card).opacity)]);
        if (card || !window.__leaving.length) requestAnimationFrame(look);
        else window.__leaving.push([performance.now(), 0]);
      };
      look();
    });
    await gone();
    const failure = Date.now() - at;
    assert.ok(failure > 12800 && failure < 14000, `a failure stayed ${failure} ms, 3000 of them out of sight`);
    const leaving = await page.evaluate(() => window.__leaving);
    // Without motion it can be gone before the next frame.
    const took = leaving.length ? leaving.at(-1)[0] - leaving[0][0] : 0;
    if (reducedMotion === "reduce") assert.ok(took < 60 && leaving.slice(0, -1).every(([, opacity]) => opacity === 1), `it faded: ${JSON.stringify(leaving)}`);
    else assert.ok(took > 90 && took < 260 && leaving.some(([, opacity]) => opacity > 0.1 && opacity < 0.9), `it did not fade: ${JSON.stringify(leaving)}`);

    // Copied text can be seen where it was copied: it is only read out.
    await quiet();
    await heard("已复制到本机");
    await page.waitForTimeout(300);
    assert.equal(await notice.count(), 0, "a copy that worked shows a card");

    // A success: 2.5 seconds.
    succeed();
    await notice.getByText(done, { exact: true }).waitFor();
    assert.equal(await notice.getAttribute("data-state"), "done");
    await page.waitForTimeout(400);
    await shot("success");
    // On one line it is lower than the points that look for layers over the
    // environment's picture are apart: it is looked for by name.
    assert.equal(await notice.evaluate(async (element) => {
      const { BY_NAME, STEP } = await import("/src/gpu-head.mjs");
      return element.offsetHeight > STEP || element.matches(BY_NAME);
    }), true, "the picture may not open for the card");
    const success = await gone();
    assert.ok(success > 1200 && success < 3500, `a success stayed ${success + 400} ms`);

    // Not while the pointer is on it. Away from it, its time starts again.
    succeed();
    await notice.waitFor();
    await notice.hover();
    await page.waitForTimeout(4000);
    assert.equal(await notice.count(), 1, "it went away under the pointer");
    await page.mouse.move(5, 5);
    const left = await gone();
    assert.ok(left > 1500 && left < 3500, `it stayed ${left} ms after the pointer left`);

    // A failure takes a success's place, and the cross closes it at once.
    succeed();
    await notice.getByText(done, { exact: true }).waitFor();
    fail();
    await notice.getByText("复制到本机失败", { exact: true }).waitFor();
    assert.equal(await notice.count(), 1);
    assert.equal(await notice.evaluate((element) => {
      [...element.querySelectorAll("button")].at(-1).click();
      return new Promise((resolve) => requestAnimationFrame(() => requestAnimationFrame(() => resolve(document.querySelectorAll(".notice").length))));
    }), 0, "its X does not take it away at once");
    assert.deepEqual(errors, []);
    console.log(`PASS: ${width} px, ${theme}`);
  } finally { await browser.close(); }
}

// Closing several tabs offers 恢复, on its card only: a failure on screen puts
// the card off, and does not lose it.
{
  const lang = process.env.CAGE_SHOTS_LANGUAGE || "zh-CN", width = Number(process.env.CAGE_SHOTS_WIDTH) || 1280;
  const english = lang === "en";
  const words = { open: english ? "Open browser" : "打开浏览器", right: english ? "Close tabs to the right" : "关闭右侧标签", back: english ? "Restore" : "恢复",
    closed: (count) => english ? `Closed ${count} tabs` : `已关闭 ${count} 个标签` };
  const { browser, page, state, errors } = await createWorkbench({
    viewport: { width, height: 760 },
    beforeNavigate: async (page, state) => {
      await page.emulateMedia({ colorScheme: process.env.CAGE_SHOTS_THEME || "light" });
      if (english) state.language = { language: lang, active: lang, system: "zh-CN" };
      Object.assign(state.status, { ready: true, vm_running: true, network_open: true });
      state.tabs = ["a", "b", "c", "d"].map((id) => ({ id, kind: "web", url: `https://${id}.example.com/`, title: "page " + id }));
      state.active = "a";
    },
  });
  try {
    const notice = page.locator(".notice"), back = notice.getByRole("button", { name: words.back, exact: true });
    const shot = async (name) => { if (shots) await page.screenshot({ path: `${shots}/acts-notice-${name}-${english ? "en" : "zh"}-${process.env.CAGE_SHOTS_THEME || "light"}-${width}.png` }); };
    await page.getByRole("button", { name: words.open, exact: true }).click();
    const tab = (id) => page.locator(".browser-tab-bar").getByRole("tab", { name: "page " + id, exact: true });
    const closeRightOf = async (id) => {
      await tab(id).click({ button: "right" });
      await page.getByRole("menuitem", { name: words.right, exact: true }).click();
    };
    await tab("d").waitFor();
    await page.route("**/api/browser/new", (route) => route.fulfill({ status: 409, contentType: "text/plain; charset=utf-8", body: "浏览器正在更新" }), { times: 1 });
    await page.locator(".sidebar-claude-shortcut").click();
    await page.locator('.notice[data-state="fail"]').waitFor();
    const failed = Date.now(), failure = await notice.innerText();
    await notice.evaluate((card) => { card.dataset.first = ""; });
    await closeRightOf("c");
    await tab("d").waitFor({ state: "detached" });
    await closeRightOf("a");
    await tab("b").waitFor({ state: "detached" });
    await page.waitForFunction((text) => document.querySelector(".status-announcer")?.textContent === text, words.closed(2));
    assert.equal(await notice.innerText(), failure, "the failure is not left its time");
    await page.mouse.move(5, 5);
    // The failure over, the last of them has its whole time.
    await back.waitFor({ timeout: 12000 });
    const from = Date.now();
    assert.ok(from - failed > 9000, `the failure stayed ${from - failed} ms`);
    assert.ok((await notice.innerText()).startsWith(words.closed(2)), await notice.innerText());
    assert.equal(await notice.count(), 1);
    // It comes in as its own card: the failure's would turn from red.
    assert.equal(await notice.getAttribute("data-first"), null, "the failure's card turned into it");
    await page.waitForTimeout(500);
    await shot("restore");
    await page.waitForTimeout(8000);
    assert.equal(await back.count(), 1, "its time ran while it could not be seen");
    await back.click();
    await tab("c").or(page.getByRole("tab", { name: "新标签页" })).first().waitFor({ timeout: 3000 }).catch(() => {});
    const opened = state.requests.filter(({ path, method, body }) => path === "/browser/new" && method === "POST" && /example\.com/.test(body?.url)).map(({ body }) => body.url);
    assert.deepEqual(opened, ["https://b.example.com/", "https://c.example.com/"]);
    assert.equal(await notice.count(), 0, "it comes back");
    assert.deepEqual(errors, []);
    console.log("PASS: 恢复 waits for a failure to be over");
  } finally { await browser.close(); }
}
