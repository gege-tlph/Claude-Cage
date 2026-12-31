// Random walks through the Ferry pages (ferry-setup.jsx), the settings card
// and the first run: 前置 that work, do not, are updated or gone, right and
// wrong passwords, chains that fail, 返回, 更换, 关闭, reloads. What must hold
// whatever the way:
//   - a source the user imported stays;
//   - in the settings, the route and its 前置 stay until a new chain is in;
//   - the 前置 a page names is the one the chain then goes through;
//   - once everything works, there is a way to the end from anywhere;
//   - the end leaves no 前置 of a try given up.
// CAGE_WALK_SEEDS="1-40" and CAGE_WALK_STEPS choose the walks; a failure
// prints the seed and the steps taken.
import assert from "node:assert/strict";
import { createWorkbench, openSettings } from "./workbench-fixture.mjs";
import { FERRY_SERVER, ferryBackend } from "./ferry-fixture.mjs";

const [from, to] = (process.env.CAGE_WALK_SEEDS || "1-6").split("-").map(Number);
const length = Number(process.env.CAGE_WALK_STEPS || 14);
const RIGHT = "correct-horse", WRONG = "wrong-password";
const FERRYS = "https://exits.example/sub/x"; // Ferry's own, on another host
const random = (seed) => () => { seed = (seed + 0x6d2b79f5) | 0; let t = Math.imul(seed ^ (seed >>> 15), 1 | seed); t = (t + Math.imul(t ^ (t >>> 7), 61 | t)) ^ t; return ((t ^ (t >>> 14)) >>> 0) / 4294967296; };

async function walk(seed) {
  const next = random(seed), any = (list) => list[Math.floor(next() * list.length)], chance = (p) => next() < p;
  const settings = seed % 3 !== 0; // every third is a first run
  const { browser, page, state, errors } = await createWorkbench({ viewport: { width: 1200, height: 900 } });
  page.setDefaultTimeout(10000);
  const taken = [];
  try {
    // Jobs are polled and pages settle on timers: 20 times as fast.
    await page.addInitScript(() => { const real = window.setTimeout.bind(window); window.setTimeout = (f, ms, ...rest) => real(f, (ms || 0) / 20, ...rest); });
    const { m, install, tell } = ferryBackend(page, state);
    const relays = { "airport-a.example": "https://airport-a.example/sub/a", "airport-b.example": "https://airport-b.example/sub/b", "exits.example": FERRYS };
    m.links[FERRYS] = [{ id: "x1", name: "X1", type: "ss" }];
    let made = 0;
    const local = (n) => ({ id: `l${n}-${++made}`, file: `f${n}`, client: n === 1 ? "Clash Verge Rev" : "FlClash", name: `本机${n}`, current: n === 1, refreshable: n === 1, list: [{ id: `n${n}-${made}`, name: `🇯🇵 节点 ${made}`, type: "ss" }] });
    m.locals = [local(1), local(2)];
    const mine = { id: "mine", name: "自建", remote: false, relay: false, host: "", interval_hours: 0, nodes: [{ id: "own1", name: "🇺🇸 自建 VPS", type: "ss" }] };
    m.sources.push(structuredClone(mine));
    let stable = null; // the route the settings must keep
    // The sign-in ends: the session runs out, or the computer is signed out,
    // here or from elsewhere.
    const end = () => {
      const how = any(["ended", "own", "elsewhere"]);
      Object.assign(m.ferry, { signed_in: false, session_ended: how === "ended", revoked: how !== "ended", revoked_own: how === "own", cleanup: how !== "ended" && m.route.at(-1) === "fj" });
      tell();
      return how;
    };
    if (settings) {
      m.sources.push({ id: "relayA", name: "前置订阅", remote: true, host: "airport-a.example", interval_hours: 24, nodes: structuredClone(m.links[relays["airport-a.example"]]) });
      m.sources.push({ id: "ferry", name: "Ferry", remote: true, host: "ferry.example", interval_hours: 12, nodes: structuredClone(m.ferryNodes) });
      m.route = chance(0.8) ? ["a2", "fj"] : ["own1"];
      m.running = chance(0.6);
      Object.assign(m.ferry, { server: FERRY_SERVER, user: "张三", source: "ferry", relay_source: "relayA", exits: [{ name: "🇯🇵 JP", region: "JP" }], signed_in: false, session_ended: true });
      end();
      stable = [...m.route];
    } else {
      m.ferry.last_server = m.ferry.last_user = "";
      Object.assign(state.account, { exists: false, unlocked: false, username: "", devices: {}, require_authentication: false });
    }
    let chainOK = true;
    m.pairWorks = () => chainOK;
    m.login = (body) => body.password !== RIGHT ? { status: 422, body: "Ferry 用户名或密码错误" }
      : m.sources.find(({ id }) => id === body.relay_source)?.host === "exits.example" ? { status: 409, body: "前置订阅不能用 Ferry 的订阅链接", recovery: "ferry-relay-is-ferry" } : undefined;
    await install();
    const box = page.locator(settings ? ".ferry-import" : ".ferry-card").first();
    const enter = async () => {
      if (settings) {
        await openSettings(page);
        await page.getByRole("button", { name: "网络与代理", exact: true }).click();
        await box.waitFor();
      } else await page.getByRole("button", { name: /从 Ferry 配置|继续/ }).first().waitFor();
    };
    if (settings) state.status = { ...state.status, ready: true, vm_running: false, job: { running: false } };
    await page.reload();
    await enter();
    const see = () => page.evaluate(() => {
      const shown = (el) => el && el.offsetParent !== null ? el : null, find = (q) => shown(document.querySelector(q));
      const text = document.body.innerText, submit = find("button.account-submit"), relay = find("input[name=relay]");
      const names = [...document.querySelectorAll("button")].filter(shown).map((b) => b.innerText.trim() || b.getAttribute("aria-label"));
      return { busy: Boolean(document.querySelector("button.account-submit[aria-busy=true]")), summary: text.includes("代理链已就绪"), relay: relay && { value: relay.value, hint: relay.placeholder },
        login: Boolean(find("input[type=password]")), submit: submit && { text: submit.innerText.trim(), off: submit.disabled }, names, line: find(".ferry-relay-line:not(.ferry-taken)")?.innerText.replace(/\s+/g, " ") || "" };
    });
    const settle = async () => { await page.waitForTimeout(60); await page.waitForFunction(() => !document.querySelector("button.account-submit[aria-busy=true]"), null, { timeout: 20000 }); await page.waitForTimeout(60); return see(); };
    const click = (name) => page.getByRole("button", { name, exact: true }).last().click({ timeout: 5000 });
    const fill = async (selector, value) => { const input = page.locator(selector); if (await input.isEditable()) await input.fill(value); };
    const named = (source) => (source ? source.host || source.name : "");
    const inUse = () => named(m.sources.find((source) => source.nodes.some((node) => node.id === m.route[0])));
    let want = "", signedIn = false;
    const note = (what) => taken.push(what);
    const kept = (view) => view.relay.hint.startsWith("填入") ? "" : view.relay.hint;
    // What the page says it will use, before it goes on.
    const submit = async (view) => {
      if (!view.submit || view.submit.off) return note("(off)");
      if (view.relay) want = view.relay.value ? (/^\S+:\/\/([^/]+)/.exec(view.relay.value)?.[1] || view.relay.value.split(" · ").slice(0, 2).join(" · ")) : kept(view);
      else if (view.login) want = /· (.+?) · \d+ 个节点/.exec(view.line)?.[1] || want;
      // One of this computer's with a link is named by its host once imported.
      if (want === "Clash Verge Rev · 本机1") want = "airport-l.example";
      note(`${view.submit.text} [${want}]`);
      await page.locator("button.account-submit").last().click();
    };
    const finish = () => { // a chain is in: what the end must be
      assert.equal(inUse(), want, "another 前置 than the page named");
      assert.deepEqual(m.route.slice(1), ["fj"]);
      assert.deepEqual(m.sources.filter((source) => source.relay && !source.nodes.some((node) => m.route.includes(node.id))).map(({ id }) => id), [], "a try given up left its 前置");
      if (settings) stable = [...m.route];
    };
    const hold = (view) => {
      assert.deepEqual(m.sources.find(({ id }) => id === "mine"), mine, "the user's own source changed");
      if (!settings || view.summary) return; // A new chain is in: finish() looks.
      const open = view.relay || view.login || view.names.includes("重试");
      for (const id of stable) assert.ok(m.sources.some((source) => source.nodes.some((node) => node.id === id)), `the route's ${id} is gone`);
      if (!open) assert.deepEqual(m.route, stable, "closed, and the route is another");
    };
    const open = async (view) => {
      const name = view.names.find((text) => /^(登录 Ferry|从 Ferry 配置)$/.test(text));
      // The card's own: the home behind the settings has one of that name, and
      // it opens the card.
      if (name) { note(name); return settings && await box.isVisible() ? box.getByRole("button", { name, exact: true }).click({ timeout: 5000 }) : click(name); }
      // Signed in: Ferry ends the session (a password reset), the card asks.
      note(`signed out: ${end()}`);
      await page.reload();
      await enter();
    };
    const step = async (view) => {
      if (view.summary) { finish(); note("the end"); await click(settings ? "完成" : "继续"); return settings ? "" : "over"; }
      if (chance(0.25)) { chainOK = chance(0.6); note(chainOK ? "exits up" : "exits down"); }
      if (chance(0.3)) { const n = any([1, 2]); m.locals = m.locals.map((config) => (config.file === `f${n}` ? local(n) : config)); note(`software ${n} updated`); }
      if (chance(0.35)) { const nodes = [...m.sources, ...m.locals].flatMap((source) => source.nodes || source.list).concat(Object.values(m.links).flat()); m.deadRelays = new Set(nodes.filter(() => chance(0.4)).map(({ id }) => id)); note(`dead: ${[...m.deadRelays].join(",")}`); }
      if (!settings && chance(0.08) && !state.account.exists) { note("reload"); await page.reload(); await enter(); return ""; }
      if (view.relay) {
        const back = view.names.find((text) => text === "返回" || text === "关闭");
        if (back && chance(0.2)) { note(back); await click(back); return ""; }
        if (!settings && !state.account.exists) await fill("#ferry-address", FERRY_SERVER).catch(() => {});
        const pick = any(["link", "link", "local", "local", "empty", "same"]);
        if (pick === "link") { const link = any([...Object.values(relays), "https://typo.example/x"]); await fill("input[name=relay]", link); note(`link ${link}`); await page.keyboard.press("Tab"); }
        else if (pick !== "same") {
          await page.locator("input[name=relay]").click();
          const option = page.getByRole("option", { name: pick === "empty" ? "自定义" : any([/本机1/, /本机2/]) });
          if (await option.count()) { note(await option.first().innerText()); await option.first().click(); } else await page.keyboard.press("Tab");
        }
        await submit(await see());
        return "";
      }
      if (view.login) {
        const leave = view.names.filter((text) => ["返回", "关闭", "更换"].includes(text));
        if (leave.length && chance(0.4)) { const name = any(leave); note(name); await click(name); return ""; }
        await fill("input[type=password]", chance(0.7) ? RIGHT : WRONG);
        if (await page.getByLabel("用户名", { exact: true }).count()) await page.getByLabel("用户名", { exact: true }).fill("张三");
        await submit(await see());
        return "";
      }
      if (view.names.includes("重试")) { const name = any(["重试", "修改", ...(settings ? ["关闭"] : [])]); note(name); if (name === "重试") want = ""; await click(name); return ""; }
      await open(view);
      return "";
    };
    // The steps page does not name its 前置: it is the last one connected.
    let over = false;
    for (let i = 0; i < length && !over; i++) {
      const view = await settle();
      hold(view);
      if (view.summary && !want) want = inUse();
      over = await step(view) === "over";
    }
    // Everything works now: any way in leads to the end.
    chainOK = true;
    m.deadRelays = new Set();
    note("-- all works --");
    for (let i = 0; i < 12 && !over; i++) {
      const view = await settle();
      hold(view);
      if (view.summary) { if (!want) want = inUse(); finish(); signedIn = true; over = true; break; }
      if (view.relay) {
        if (!settings && !state.account.exists) await fill("#ferry-address", FERRY_SERVER).catch(() => {});
        await fill("input[name=relay]", relays["airport-b.example"]);
        await page.keyboard.press("Tab");
        await submit(await see());
      } else if (view.login) {
        if (view.line.includes("exits.example")) { note("更换"); await click("更换"); continue; }
        await page.getByLabel("用户名", { exact: true }).fill("张三");
        await fill("input[type=password]", RIGHT);
        await submit(await see());
      } else if (view.names.includes("重试")) { note("重试"); want = ""; await click("重试"); } else await open(view);
    }
    assert.ok(over, "no way to the end");
    assert.deepEqual(errors.filter((text) => !/Failed to load resource/.test(String(text))), []);
    return signedIn;
  } catch (error) {
    const said = await page.locator(settings ? ".ferry-import" : ".ferry-card").first().innerText({ timeout: 1000 }).catch(() => "");
    throw new Error(`walk ${seed} (${settings ? "settings" : "first run"}): ${error.message.split("\n").slice(0, 6).join(" ")}\n  steps: ${taken.join(" > ")}\n  page: ${said.replace(/\s+/g, " ").slice(0, 300)}`);
  } finally {
    await browser.close();
  }
}

const seeds = Array.from({ length: to - from + 1 }, (_, i) => from + i), failures = [];
await Promise.all(Array.from({ length: Math.min(6, seeds.length) }, async () => { while (seeds.length) await walk(seeds.shift()).catch((error) => { failures.push(error.message); console.error("FAIL", error.message); }); }));
if (failures.length) process.exit(1);
console.log(`PASS ${to - from + 1} walks through the Ferry pages (${from}-${to})`);
