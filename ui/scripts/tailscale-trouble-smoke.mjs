// The Tailscale page when the backend is slow or gives up waiting
// (internal/workbench/tailnet.go allows one call 15 s, and then answers 502
// although the plugin may still do what it was asked): 重试 waits for a read
// that is under way, and why an action failed stays until a state shows that
// it was done after all, or the user reads the state again.
// CAGE_SHOTS=<folder> saves screenshots there (CAGE_SHOTS_THEME, _LANGUAGE,
// _WIDTH); ONLY=<text> runs the cases whose name holds it.
import assert from "node:assert/strict";
import fs from "node:fs/promises";
import { createWorkbench } from "./workbench-fixture.mjs";

const shots = process.env.CAGE_SHOTS || "", theme = process.env.CAGE_SHOTS_THEME || "light";
const lang = process.env.CAGE_SHOTS_LANGUAGE || "zh-CN", width = Number(process.env.CAGE_SHOTS_WIDTH) || 1280;
const words = lang === "zh-CN" ? {} : JSON.parse(await fs.readFile(new URL("../src/locales/en.json", import.meta.url), "utf8"));
const tr = (text) => words[text] || text;
const gaveUp = "Tailscale 操作未完成。请在「插件」里确认 Tailscale 已启用并重新加载；原设备身份和 SSH 公钥会保留。";
const stopped = { installed: true, version: "1.104.5", enabled: false, backend: "Stopped", ips: [], peers: [], keys: [], forwards: [], user: "cage", ssh_port: 22 };
const linked = { ...stopped, enabled: true, backend: "Running", tailnet: "林间私网", name: "cage.test.ts.net", hostname: "cage", os: "linux", ips: ["100.88.2.3"], proxy_url: "socks5://127.0.0.1:1055" };
const wait = (ms) => new Promise((resolve) => setTimeout(resolve, ms));

const failures = [];
async function run(name, scenario) {
  if (process.env.ONLY && !name.includes(process.env.ONLY)) return;
  // read: what the next reads do ({ ms, fail }); act: what an action leaves
  // behind and how it answers.
  const net = { state: stopped, read: { ms: 0, fail: false }, reads: 0, act: null };
  const { browser, page, errors } = await createWorkbench({
    viewport: { width, height: 780 },
    beforeNavigate: async (page, fixture) => {
      page.setDefaultTimeout(8000);
      await page.emulateMedia({ colorScheme: theme });
      if (lang !== "zh-CN") fixture.language = { language: lang, active: lang, system: "zh-CN" };
      Object.assign(fixture.status, { ready: true, vm_running: true });
      await page.route("**/api/tailscale**", async (route) => {
        const no = { status: 502, contentType: "text/plain; charset=utf-8", body: gaveUp + "\n" };
        if (route.request().method() === "GET") {
          net.reads++;
          const { ms, fail } = net.read;
          await wait(ms);
          return route.fulfill(fail ? no : { json: net.state }).catch(() => {});
        }
        await wait(200);
        const ok = net.act?.(new URL(route.request().url()).pathname.split("/").at(-1));
        return route.fulfill(ok ? { json: net.state } : no).catch(() => {});
      });
    },
  });
  const panel = page.getByRole("main", { name: "Tailscale", exact: true });
  const shot = (label) => shots && page.screenshot({ path: `${shots}/acts-tailscale-${label}-${lang === "en" ? "en" : "zh"}-${theme}-${width}.png` });
  const press = (text) => panel.getByRole("button", { name: tr(text), exact: true }).click();
  const red = panel.locator(".error-message");
  const says = (text) => panel.locator(".tailscale-state strong", { hasText: tr(text) }).waitFor();
  try {
    await scenario({ page, panel, net, shot, press, red, says, open: () => page.getByRole("button", { name: tr("打开 Tailscale"), exact: true }).click() });
    assert.deepEqual(errors, []);
    console.log("PASS: " + name);
  } catch (error) {
    failures.push(name);
    console.log(`FAIL: ${name}\n  ${error.message.split("\n").slice(0, 6).join("\n  ")}`);
  } finally { await browser.close(); }
}

for (const works of [true, false]) await run(`重试 during the page's own read waits for it: ${works ? "read" : "refused again"}`, async ({ panel, net, open, shot, says }) => {
  net.read = { ms: 0, fail: true };
  await open();
  const row = panel.locator(".page-wait.is-failed"), button = row.getByRole("button");
  await row.waitFor();
  net.read = { ms: 2400, fail: !works };
  const before = net.reads;
  while (net.reads === before) await wait(10);
  await wait(300);
  await button.click();
  // Well before the answer: it is waited for, nothing has failed yet.
  await wait(1200);
  assert.equal(await button.getAttribute("aria-busy"), "true");
  assert.equal(await button.innerText(), tr("重试"), "it failed without an answer");
  await shot("retry");
  if (works) {
    await says("已断开");
    assert.equal(await row.count(), 0);
  } else await row.getByRole("button", { name: tr("失败"), exact: true }).waitFor({ timeout: 3000 });
  assert.equal(net.reads, before + 1, "it was read twice");
});

await run("connected after all: the reason goes by itself", async ({ net, open, press, red, says, shot }) => {
  await open();
  await says("已断开");
  net.act = () => { net.state = { ...linked, backend: "Starting", ips: [] }; return false; };
  await press("连接并登录");
  await red.waitFor();
  await says("正在连接");
  await wait(3300);
  assert.equal(await red.count(), 1, "it went before the network was joined");
  await shot("connecting");
  net.state = linked;
  await says("已连接");
  assert.equal(await red.count(), 0, "connected, and still red");
});

await run("nothing done: the reason stays, until the state is read by hand", async ({ page, panel, net, open, press, red, says, shot }) => {
  net.state = linked;
  await open();
  await says("已连接");
  net.act = () => false;
  await press("断开连接");
  await page.getByRole("dialog").getByRole("button", { name: tr("断开连接"), exact: true }).click();
  await red.waitFor();
  const reads = net.reads;
  while (net.reads < reads + 2) await wait(50);
  await wait(200);
  assert.equal(await red.count(), 1, "the same state took it away");
  await shot("failed");
  await panel.getByRole("button", { name: tr("刷新 Tailscale 状态"), exact: true }).click();
  await wait(400);
  assert.equal(await red.count(), 0, "刷新 leaves it");
  // Disconnected late.
  await press("断开连接");
  await page.getByRole("dialog").getByRole("button", { name: tr("断开连接"), exact: true }).click();
  await red.waitFor();
  net.state = stopped;
  await says("已断开");
  assert.equal(await red.count(), 0);
});

if (failures.length) throw new Error(`${failures.length} failed: ${failures.join("; ")}`);
console.log("tailscale trouble smoke passed");
