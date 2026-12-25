// The workbench's own connection to the backend (src/workbench-connection.mjs)
// on the page: a short break changes nothing anywhere, a lasting one is named
// everywhere at the same time and gone everywhere at the same time.
// CAGE_SHOTS=<folder> saves screenshots there; ONLY=<text> runs the cases
// whose name holds it.
import assert from "node:assert/strict";
import fs from "node:fs/promises";
import { createWorkbench, openSettings } from "./workbench-fixture.mjs";

const shots = process.env.CAGE_SHOTS;
if (shots) await fs.mkdir(shots, { recursive: true });
const only = process.env.ONLY;
const workspace = "/Users/shihao/.claude-cage-workspace";
const failures = [];
const soon = () => new Date(Date.now() + 3600000).toISOString();
// What the desktop gateway answers for a backend that is gone
// (internal/workbench remote_gateway.go gatewayFailure).
const GONE = { status: 502, contentType: "text/plain; charset=utf-8", body: "与本机后台的连接已中断；已提交的操作请核对后再试" };

const cases = [];
const run = (name, options, scenario) => { if (!only || name.includes(only)) cases.push([name, options, scenario]); };
async function play([name, { lang = "zh-CN", scheme = "light", width = 1280, reduced = false }, scenario]) {
  const tray = [], actions = [];
  // What the backend does to a request: false lets it through.
  let backend = () => false;
  const { browser, page, state, errors } = await createWorkbench({
    viewport: { width, height: 820 },
    clientContext: { mode: "local", connection_id: "local", client_platform: "windows", server_platform: "windows", connection: { state: "disconnected" } },
    nativeRequest: async ({ action, environment, status }) => { actions.push(action); if (action === "trayState") tray.push(`${environment} ${status}`); return null; },
    async beforeNavigate(page, state) {
      page.setDefaultTimeout(12000);
      await page.emulateMedia({ colorScheme: scheme, reducedMotion: reduced ? "reduce" : "no-preference" });
      await page.addInitScript(() => Object.defineProperty(navigator, "platform", { get: () => "Win32" }));
      state.language = { language: lang, active: lang, system: "zh-CN" };
      Object.assign(state.status, { ready: true, vm_running: true, job: { id: "before", kind: "start", running: false },
        location: { ip: "203.0.113.24", country: "美国", city: "洛杉矶", checked_at: new Date().toISOString() },
        safety: { exit_ip: "203.0.113.24", gate: { mode: "open", until: soon() } } });
      state.terminals = [{ id: "one", title: "终端 1", workspace }];
      state.tabs = [{ id: "page-1", kind: "web", url: "https://docs.example.com/guide", title: "Guide" }];
      state.active = "page-1";
      await page.route("**/api/**", async (route) => {
        const path = new URL(route.request().url()).pathname.replace("/api", "");
        const answer = backend(path, route.request().method());
        // The gateway answers these itself, also with the backend gone.
        if (!answer || (answer === GONE && path.startsWith("/client/"))) return route.fallback();
        if (answer === "drop") return route.abort("connectionreset");
        if (answer === "silent") return undefined;
        return route.fulfill(answer);
      });
    },
  });
  const veil = page.locator(".workbench-veil:not(.leaving)");
  // Every frame's look, from now on: what it says and offers, when it changed.
  const watch = () => page.evaluate(() => {
    window.__looks = [];
    const look = () => {
      const text = JSON.stringify({
        bar: document.querySelector(".status-network")?.innerText.replace(/\s+/g, " "),
        message: document.querySelector(".status-message")?.innerText || "",
        dot: document.querySelector(".account-status-dot")?.className,
        off: [...document.querySelectorAll("button:disabled")].map((button) => button.innerText || button.title),
        veil: Boolean(document.querySelector(".workbench-veil:not(.leaving)")),
        browser: document.querySelector(".problem-veil:not(.workbench-veil) h2")?.innerText || "",
        notice: document.querySelector(".notice")?.innerText || "",
        above: document.querySelector(".client-error")?.innerText || "",
        sidebar: document.querySelector(".workspace-sidebar")?.innerText || "",
        // Not the greeting's line, which types itself.
        page: [...document.querySelectorAll(":not(.workbench-veil).environment-veil, .workspace h1, .home-greeting-state, .start-project-box, .home-recent, .failure-card, .start-error, .management-content, .settings-main, .remote-reconnecting")].map((part) => part.innerText).join("\n"),
      });
      if (window.__looks.at(-1)?.text !== text) window.__looks.push({ at: Date.now(), text });
      window.__looking = requestAnimationFrame(look);
    };
    cancelAnimationFrame(window.__looking);
    look();
  });
  const looks = async () => (await page.evaluate(() => window.__looks)).map(({ at, text }) => ({ at, ...JSON.parse(text) }));
  const until = async (condition, what, limit = 12000) => {
    for (const end = Date.now() + limit; Date.now() < end; await page.waitForTimeout(25)) if (await condition()) return;
    throw new Error("never: " + what);
  };
  const shot = (label) => shots && page.screenshot({ path: `${shots}/net-connection-${label}-${lang === "en" ? "en" : "zh"}-${scheme}-${width}.png` });
  // Breaks the connection from the next status read on, and says when it was.
  const breaks = async (answer, only = () => true) => {
    let first = 0;
    backend = (path, method) => {
      if (!only(path, method)) return false;
      if (path === "/status") first ||= Date.now();
      return answer;
    };
    await until(() => first, "a status read");
    return first;
  };
  try {
    await page.locator(".status-network").waitFor();
    await page.locator(".startup-splash").waitFor({ state: "detached" });
    await page.waitForTimeout(300);
    await scenario({ page, state, tray, actions, veil, watch, looks, until, shot, breaks, mend: (then = false) => { backend = () => then; }, answer: (next) => { backend = next; } });
    assert.deepEqual(errors, []);
    console.log("PASS: " + name);
  } catch (error) {
    failures.push(name);
    console.log(`FAIL: ${name}\n  ${error.message.split("\n").slice(0, 12).join("\n  ")}`);
  } finally {
    await browser.close();
  }
}

// What changed from look to look, for a failure's message.
const changes = (seen) => JSON.stringify(seen.slice(1).map((look, index) => Object.fromEntries(Object.entries(look)
  .filter(([key, value]) => JSON.stringify(value) !== JSON.stringify(seen[index][key]))
  .map(([key, value]) => [key, key === "at" ? value - seen[0].at : [seen[index][key], value]]))));
const show = (page, visible) => page.evaluate((visible) => {
  window.cageWindowVisible = visible;
  window.dispatchEvent(new Event("cage-window-visibility"));
}, visible);

for (const [kind, answer] of [["the gateway's 502", GONE], ["a dropped connection", "drop"]])
  run(`a short break changes nothing (${kind})`, {}, async ({ page, state, tray, watch, looks, breaks, mend, until }) => {
    const said = tray.length;
    await watch();
    await breaks(answer);
    await page.waitForTimeout(3300);
    // The buttons work as before; a request that cannot go says so itself.
    assert.equal(await page.locator(".start-project-row .primary").isEnabled(), true);
    mend();
    const reads = () => state.requests.filter(({ path }) => path === "/status").length, before = reads();
    await until(() => reads() > before, "a status read", 1500);
    await page.waitForTimeout(500);
    const seen = await looks();
    assert.equal(seen.length, 1, "the page changed: " + changes(seen));
    assert.deepEqual(tray.slice(said), [], "the tray changed");
  });

run("a short break changes nothing on the other pages", {}, async ({ page, watch, looks, breaks, mend }) => {
  const section = (name) => () => page.getByRole("button", { name, exact: true }).click();
  const pages = [
    ["a terminal", () => page.locator(".workspace-sidebar").getByText("终端 1", { exact: true }).first().click()],
    ["Tailscale", () => page.locator(".workspace-sidebar").getByRole("button", { name: "打开 Tailscale", exact: true }).click()],
    ["Claude 账号管理", () => page.locator(".workspace-sidebar").getByRole("button", { name: "Claude 账号管理", exact: true }).click()],
    ["网络与代理", async () => { await openSettings(page); await section("网络与代理")(); }],
    ["环境与恢复", section("环境与恢复")],
  ];
  for (const [name, open] of pages) {
    await open();
    await page.waitForTimeout(700);
    await watch();
    await breaks(GONE);
    await page.waitForTimeout(3200);
    mend();
    await page.waitForTimeout(1500);
    assert.equal(changes(await looks()), "[]", name);
  }
});

run("a short break is not said in the account menu of a session's title bar", {}, async ({ page, state, until, answer }) => {
  const account = { json: { session: { id: "chat", workspace, title: "账号测试", account_id: "a", account_label: "账号 A", desktop_terminal_id: "claude", revision: 1 },
    supported: true, source_id: "source", switch_policy: "ask", candidates: [{ id: "b", label: "账号 B" }] } };
  let down = false, refused = 0, read = 0;
  answer((path) => {
    const own = path === "/cli/sessions/chat/account";
    if (own) down ? refused++ : read++;
    return down ? GONE : own ? account : false;
  });
  state.terminals.push({ id: "claude", kind: "claude", title: "账号测试", workspace, cli_session_id: "chat", claude_account_id: "a", claude_account_label: "账号 A", claude_account_source: "managed" });
  await page.locator(".workspace-sidebar").getByText("账号测试", { exact: true }).first().click();
  await page.locator(".terminal-chrome .session-account-trigger").click();
  const panel = page.getByRole("dialog", { name: "会话账号" });
  await panel.getByRole("combobox", { name: "换成", exact: true }).waitFor();
  await page.evaluate(() => {
    window.__alerts = [];
    new MutationObserver(() => { for (const alert of document.querySelectorAll("[role=dialog] [role=alert]")) window.__alerts.push(alert.innerText); })
      .observe(document.body, { subtree: true, childList: true, characterData: true });
  });
  down = true;
  await until(() => refused, "a read in the break");
  await page.waitForTimeout(1200);
  down = false;
  const before = read;
  await until(() => read > before + 1, "the reads after the break");
  assert.deepEqual(await page.evaluate(() => window.__alerts), []);
  assert.equal(await panel.isVisible(), true);
});

run("a lasting break is named everywhere at once, and gone everywhere at once", {}, async ({ page, tray, veil, watch, looks, until, shot, breaks, mend }) => {
  await watch();
  const said = tray.length, first = await breaks(GONE);
  await veil.waitFor({ timeout: 8000 });
  let seen = await looks();
  assert.equal(seen.length, 2, "not everything changed together: " + changes(seen));
  const after = seen[1].at - first;
  assert.ok(after >= 5000 && after < 6300, `the veil came after ${after} ms`);
  assert.match(seen[1].bar, /外网状态待确认/);
  await until(() => tray.length > said, "the tray's report");
  assert.deepEqual(tray.slice(said), ["error 连接中断"]);
  assert.match(await veil.innerText(), /工作台连接中断[\s\S]*与本机后台的连接已中断[\s\S]*重新连接工作台/);
  await page.waitForTimeout(600);
  await shot("lost");
  // The gateway gone as well, nothing else says so.
  mend("drop");
  await page.waitForTimeout(2500);
  assert.equal((await looks()).length, 2, changes(await looks()));
  // Its last moments: opacity by the clock, and what is under it back already.
  await page.evaluate(() => {
    window.__fade = [];
    const look = () => {
      const going = document.querySelector(".workbench-veil.leaving");
      if (going) window.__fade.push([performance.now(), Number(getComputedStyle(going).opacity), Boolean(going.closest("[aria-hidden=true]")), getComputedStyle(going).pointerEvents]);
      if (going || !window.__fade.length) requestAnimationFrame(look);
      else window.__fade.push([performance.now(), 0, true, "none"]);
    };
    look();
  });
  mend();
  await veil.waitFor({ state: "detached" });
  await until(() => page.evaluate(() => window.__fade.length && !document.querySelector(".workbench-veil")), "the end of the fade");
  const fade = await page.evaluate(() => window.__fade);
  const lasted = fade.at(-1)[0] - fade[0][0];
  assert.ok(lasted >= 80 && lasted < 450, `the veil faded for ${lasted} ms`);
  assert.ok(fade.some(([, opacity]) => opacity > 0.05 && opacity < 0.95), "no fade: " + JSON.stringify(fade));
  assert.ok(fade.every(([, , hidden, pointer]) => hidden && pointer === "none"), "the going veil is still there for the pointer or a screen reader");
  seen = await looks();
  const { at, ...before } = seen[0], { at: later, ...now } = seen.at(-1);
  assert.ok(later > at);
  assert.deepEqual(now, before);
  assert.equal(seen.at(-1).notice, "", "the return was announced");
  await until(() => tray.length === said + 2, "the tray's report");
});

// The settings lie over the workbench, which is inert then: the veil lies over
// them, beside their sidebar, and its button is pressed there too.
for (const [lang, scheme, words] of [["zh-CN", "light", "重新连接工作台"], ["en", "dark", "Reconnect workbench"]])
  run(`the veil's button works over the settings (${lang})`, { lang, scheme }, async ({ page, actions, veil, shot, breaks, mend }) => {
    await breaks(GONE);
    await veil.waitFor({ timeout: 8000 });
    // Opened while the veil is there, and closed: it is where it was.
    const over = () => page.evaluate(() => {
      const button = document.querySelector(".workbench-veil:not(.leaving) button"), box = button?.getBoundingClientRect();
      const top = box && document.elementFromPoint(box.x + box.width / 2, box.y + box.height / 2);
      return { pressed: Boolean(top && button.contains(top)), inert: Boolean(button?.closest("[inert]")), count: document.querySelectorAll(".workbench-veil").length };
    });
    await openSettings(page, { lang });
    await page.locator(".settings-page").waitFor();
    await page.waitForTimeout(500);
    assert.deepEqual(await over(), { pressed: true, inert: false, count: 1 });
    await shot("lost-settings");
    const [left, edge] = await page.evaluate(() => [document.querySelector(".workbench-veil").getBoundingClientRect().left, document.querySelector(".settings-sidebar").getBoundingClientRect().right]);
    assert.ok(Math.abs(left - edge) < 1, `the veil starts at ${left}, the sidebar ends at ${edge}`);
    assert.ok(!actions.includes("reconnect"));
    await page.getByRole("button", { name: words, exact: true }).click({ timeout: 3000 });
    await page.waitForTimeout(100);
    assert.equal(actions.filter((action) => action === "reconnect").length, 1);
    await page.locator("#settings-back").click();
    await page.locator(".settings-page").waitFor({ state: "detached" });
    assert.deepEqual(await over(), { pressed: true, inert: false, count: 1 });
    // Back while the settings are open: gone, and they are in use again.
    await openSettings(page, { lang });
    mend();
    await page.locator(".workbench-veil").waitFor({ state: "detached", timeout: 8000 });
  });

run("without motion the veil goes at once", { reduced: true, lang: "en", scheme: "dark", width: 820 }, async ({ page, veil, shot, breaks, mend }) => {
  await breaks(GONE);
  await veil.waitFor({ timeout: 8000 });
  await page.waitForTimeout(300);
  await shot("lost");
  await page.evaluate(() => {
    window.__left = 0;
    new MutationObserver(() => { if (document.querySelector(".workbench-veil.leaving")) window.__left++; }).observe(document.body, { subtree: true, childList: true, attributes: true });
  });
  mend();
  await page.locator(".workbench-veil").waitFor({ state: "detached" });
  assert.equal(await page.evaluate(() => window.__left), 0);
});

run("a backend that never answers is named after ten seconds", {}, async ({ page, veil, watch, looks, breaks, mend, shot }) => {
  await watch();
  const first = await breaks("silent");
  await veil.waitFor({ timeout: 14000 });
  const seen = await looks(), after = seen[1].at - first;
  assert.ok(after >= 9900 && after < 11500, `the veil came after ${after} ms`);
  assert.match(await veil.innerText(), /等待后台响应超时/);
  await page.waitForTimeout(400);
  await shot("silent");
  mend();
  await page.locator(".workbench-veil").waitFor({ state: "detached", timeout: 8000 });
});

run("an answer that says the backend failed is named at once", {}, async ({ veil, watch, looks, breaks }) => {
  await watch();
  const first = await breaks({ status: 500, contentType: "text/plain; charset=utf-8", body: "boom" }, (path) => path === "/status");
  await veil.waitFor({ timeout: 2000 });
  const seen = await looks();
  assert.ok(seen[1].at - first < 1000);
});

// One read alone fails, the status does not: what was read before stays, it is
// read again, and nothing is said.
const boom = { status: 500, contentType: "text/plain; charset=utf-8", body: "后台处理请求时出错" };
run("a list that cannot be read stays as it was", {}, async ({ page, state, watch, looks, until, answer, mend }) => {
  const row = (name) => page.locator(".workspace-sidebar").getByText(name, { exact: true }).first();
  await row("终端 1").waitFor();
  for (const [failing, reply] of [["/terminals", GONE], ["/terminals", boom], ["/browser/tabs", GONE]]) {
    let asked = 0;
    await watch();
    answer((path, method) => path === failing && method === "GET" && ++asked ? reply : false);
    // The pages are read with every status while their stream is away, as here.
    await until(() => asked >= 2, "a second read of " + failing);
    await page.waitForTimeout(200);
    assert.equal(changes(await looks()), "[]", failing);
  }
  // The backend's own 502 is news of the environment's browser, and is said.
  await page.locator(".workspace-sidebar .sidebar-browser-row .sidebar-link").first().click();
  answer((path) => path === "/browser/tabs" ? { ...GONE, body: "浏览器没有响应" } : false);
  await page.locator(".problem-veil:not(.workbench-veil)", { hasText: "浏览器没有响应" }).waitFor();
  // Read again as soon as it can be.
  state.terminals.push({ id: "two", title: "终端 2", workspace });
  mend();
  await row("终端 2").waitFor({ timeout: 5000 });
});

run("settings that cannot be read after a job stay, and are read again", {}, async ({ page, state, watch, looks, until, answer, mend }) => {
  let asked = 0;
  await watch();
  answer((path, method) => (path === "/settings" || path === "/proxy") && method === "GET" && ++asked ? GONE : false);
  state.settings.timezone = "Asia/Tokyo";
  state.status.job = { id: "another", kind: "settings", running: false };
  await until(() => asked >= 3, "a second read of the settings");
  await page.waitForTimeout(200);
  assert.equal(changes(await looks()), "[]");
  mend();
  await page.locator(".status-network").click();
  await page.locator(".status-network-menu").getByText("Asia/Tokyo").waitFor({ timeout: 6000 });
});

run("a window out of sight counts nothing, and reads at once when it is back", {}, async ({ page, tray, veil, breaks, until }) => {
  const said = tray.length;
  await show(page, false);
  // Long enough to be named, had it been counted.
  await page.evaluate(() => { window.__veils = 0; new MutationObserver(() => { if (document.querySelector(".workbench-veil")) window.__veils++; }).observe(document.body, { subtree: true, childList: true }); });
  const broken = breaks(GONE);
  await show(page, true);
  await broken;
  await page.waitForTimeout(2000);
  await show(page, false);
  await page.waitForTimeout(7000);
  assert.equal(await page.evaluate(() => window.__veils), 0);
  assert.deepEqual(tray.slice(said), []);
  const back = Date.now();
  const again = breaks(GONE);
  await show(page, true);
  assert.ok(await again - back < 500, "the return did not read at once");
  await page.waitForTimeout(3500);
  assert.equal(await page.evaluate(() => window.__veils), 0, "the time out of sight was counted");
  await veil.waitFor({ timeout: 4000 });
  assert.ok(Date.now() - back > 4900);
  await until(() => tray.length > said, "the tray's report");
});
// The lock reads the account, the only thing it asks for: the same rule.
for (const [lang, scheme, width, words] of [["zh-CN", "light", 1280, ["已锁定", "连接中断", "重新连接"]], ["en", "dark", 820, ["Locked", "Connection lost", "Reconnect"]]])
  run(`the lock screen says a break only once it has lasted (${lang})`, { lang, scheme, width }, async ({ page, state, tray, until, shot, answer }) => {
    state.account = { ...state.account, unlocked: false };
    await page.evaluate(() => window.dispatchEvent(new Event("cage-account-locked")));
    await page.locator(".account-lock input").first().waitFor();
    await until(() => tray.at(-1)?.endsWith(words[0]), "the tray's report of the lock");
    await page.evaluate(() => {
      window.__said = [];
      const look = () => {
        const text = document.querySelector(".account-error")?.innerText || "";
        if (window.__said.at(-1)?.[1] !== text) window.__said.push([Date.now(), text]);
        requestAnimationFrame(look);
      };
      look();
    });
    const said = () => page.evaluate(() => window.__said), before = tray.length;
    // Down from the next account read on, for ms, or until it is mended.
    let first = 0, reads = 0;
    const breaks = async (ms) => {
      first = reads = 0;
      answer((path) => {
        if (path === "/account") { first ||= Date.now(); if (Date.now() - first >= ms) reads++; }
        return first && Date.now() - first < ms ? GONE : false;
      });
      await until(() => first, "an account read");
    };
    for (const ms of lang === "en" ? [1000] : [1000, 3500]) {
      await breaks(ms);
      await until(() => reads > 1, "reads after the break");
      assert.deepEqual((await said()).map(([, text]) => text), [""], `after a break of ${ms} ms`);
      assert.deepEqual(tray.slice(before), [], "the tray changed");
    }
    await breaks(Infinity);
    const reconnect = page.locator(".account-lock").getByRole("button", { name: words[2] });
    await reconnect.waitFor({ timeout: 8000 });
    const [at, text] = (await said()).at(-1);
    assert.ok(at - first >= 5000 && at - first < 6300, `said after ${at - first} ms`);
    assert.ok(text);
    await until(() => tray.length > before, "the tray's report");
    assert.deepEqual(tray.slice(before), ["error " + words[1]]);
    await shot("lock-lost");
    answer(() => false);
    await reconnect.waitFor({ state: "detached" });
    await until(() => tray.length === before + 2, "the tray's report");
    assert.ok(tray.at(-1).endsWith(words[0]), tray.at(-1));
    await shot("lock-back");
  });

// Two at a time, or CAGE_SMOKE_PARALLEL.
let next = 0;
await Promise.all(Array.from({ length: Number(process.env.CAGE_SMOKE_PARALLEL) || 2 }, async () => {
  while (next < cases.length) await play(cases[next++]);
}));
if (failures.length) throw new Error("failed: " + failures.join("; "));
console.log("workbench connection smoke passed");
