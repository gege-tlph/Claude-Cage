// A failure is said beside the button pressed, stays until it is tried again
// or something is changed, and the button takes the next click at once; one
// that is still at work, or a form that has been saved, does not. 设置 ›
// 网络与代理: 检测出口 and one node's 测速; 时区与语言: 现在检测; 账户: 修改密码.
import assert from "node:assert/strict";
import { createWorkbench, openSettings } from "./workbench-fixture.mjs";

const nodes = ["洛杉矶 01", "洛杉矶 02", "东京中转", "新加坡 01", "香港 01", "伦敦 01", "法兰克福 01", "首尔 01", "台北 01", "悉尼 01", "多伦多 01", "巴黎 01"]
  .map((name, index) => ({ id: "n" + index, name, type: "trojan" }));
// As requestError sends a failure in three parts (server.go, job_failure.go).
const failure = { level: "warn", lead: "验证代理出口失败", reason: "原因是本次采样超时，未取得出口地址", next: "稍后再验证一次" };
const refused = {
  status: 400, contentType: "text/plain; charset=utf-8",
  headers: { "X-Cage-Failure": Buffer.from(JSON.stringify(failure)).toString("base64url") },
  body: `${failure.lead}，${failure.reason}。解决建议：${failure.next}。\n`,
};
const wait = (ms) => new Promise((resolve) => setTimeout(resolve, ms));
let probe = { ms: 250, fail: true }, delay = { ms: 900, fail: true }, probes = 0, tests = 0;
const { browser, page, state, errors } = await createWorkbench({
  viewport: { width: Number(process.env.CAGE_WIDTH || 1280), height: 860 },
  beforeNavigate: async (page, state) => {
    Object.assign(state.status, { ready: true, vm_running: true, safety: { gate: { mode: "open", until: new Date(Date.now() + 36e5).toISOString() } } });
    state.settings.auto_language = true;
    await page.route("**/api/proxy", (route) => route.fulfill({ json: {
      active: true, selected: "n0", route: ["n0"], port: 17896, core_available: true, running: true, state_label: "已联网", network_open: true,
      sources: [{ id: "s", name: "旅行订阅", remote: false, interval_hours: 0, nodes }],
    } }));
    await page.route("**/api/settings/probe", async (route) => {
      probes++;
      const { ms, fail } = probe;
      await wait(ms);
      return fail ? route.fulfill(refused) : route.fallback();
    });
    // One node that does not answer (proxy.go proxyDelay, proxyDelayResult).
    await page.route("**/api/proxy/delay", async (route) => {
      tests++;
      const { ms, fail } = delay;
      await wait(ms);
      const results = route.request().postDataJSON().node_ids.map((node_id) => fail
        ? { node_id, error: "测速超时：5 秒内没有响应", failure: "timeout" }
        : { node_id, delay: 168 });
      return route.fulfill({ json: { results, best: fail ? "" : results[0].node_id } });
    });
  },
});
page.setDefaultTimeout(8000);
const nav = (name) => page.getByRole("navigation", { name: "设置分组" }).getByRole("button", { name, exact: true });
const content = page.locator(".settings-content");
const reasons = () => content.getByText(/本次采样超时/).count();
const until = async (met, what) => { for (let i = 0; i < 80 && !met(); i++) await wait(25); assert.ok(met(), what); };
// Pressed now: a plain click() waits until the button takes clicks again.
const press = (button) => button.click({ force: true });
const wrong = [];
const check = async (label, run) => {
  try { await run(); }
  catch (error) { wrong.push(`${label}: ${error.message.split("\n")[0]}`); console.error(wrong.at(-1)); }
};
try {
  await openSettings(page);
  await nav("网络与代理").click();
  const exit = content.locator(".settings-exit-card"), button = exit.locator(".action-button");
  await button.waitFor();

  await check("检测出口, the reason under the button", async () => {
    const scrolled = await content.evaluate((element) => element.scrollTop);
    await button.click();
    await exit.getByRole("alert").filter({ hasText: "本次采样超时" }).waitFor();
    await wait(300); // unfolded
    const [at, note] = [await button.boundingBox(), await exit.getByRole("alert").boundingBox()];
    assert.ok(note.y >= at.y + at.height && note.y - at.y - at.height < 60, `the reason is ${Math.round(note.y - at.y - at.height)} px below`);
    assert.equal(await reasons(), 1, "said once on the page");
    assert.equal(await content.evaluate((element) => element.scrollTop), scrolled, "the page stays where it was");
  });

  await check("检测出口, tried again at once", async () => {
    await button.getByText("失败", { exact: true }).waitFor();
    const before = probes;
    // Pressed by the keyboard as well: the button kept the focus through the
    // probe, during which the page's fields are off.
    assert.equal(await button.evaluate((element) => document.activeElement === element), true, "the button lost the focus");
    probe = { ms: 700, fail: true };
    await page.keyboard.press("Enter");
    await until(() => probes === before + 1, "失败 held the next press back");
    await wait(300);
    assert.equal(await reasons(), 0, "the old reason stays while it is tried again");
    // Still at work: further presses are held.
    await press(button);
    await exit.getByRole("alert").waitFor();
    assert.equal(probes, before + 1);
  });

  await check("a changed setting takes the reason away", async () => {
    await content.locator(".settings-advanced > summary").click();
    await content.getByRole("switch", { name: "经所选节点下载订阅" }).click();
    await wait(300);
    assert.equal(await reasons(), 0);
    await content.getByRole("switch", { name: "经所选节点下载订阅" }).click();
    await content.locator(".settings-advanced > summary").click();
  });

  await check("完成 takes the next click too", async () => {
    probe = { ms: 50, fail: false };
    await button.click();
    await button.getByText("完成", { exact: true }).waitFor();
    const before = probes;
    await press(button);
    await until(() => probes === before + 1, "完成 held the next click back");
    await button.getByText("检测出口", { exact: true }).waitFor();
  });

  await check("现在检测, the reason in its own card", async () => {
    await nav("时区与语言").click();
    probe = { ms: 50, fail: true };
    const cards = content.locator(".settings-card");
    for (const index of [0, 1]) {
      await cards.nth(index).getByRole("button", { name: "现在检测", exact: true }).click();
      await cards.nth(index).getByRole("alert").filter({ hasText: "本次采样超时" }).waitFor();
      await wait(300);
      assert.equal(await reasons(), 1, "the other card says it as well");
    }
    await cards.nth(1).getByRole("button", { name: "手动设置时区和语言", exact: true }).click();
    await wait(300);
    assert.equal(await reasons(), 0);
    assert.equal(await content.getByRole("switch", { name: "跟随出口 IP 的时区" }).isChecked(), false);
    await page.locator(".settings-submit-bar").getByRole("button", { name: "放弃修改", exact: true }).click();
  });

  await nav("网络与代理").click();
  const row = content.locator(".proxy-node").filter({ hasText: "巴黎 01" }), test = row.getByRole("button", { name: "测速 巴黎 01", exact: true });
  const spins = () => row.locator('.status-icon[data-state="busy"]').count();
  await check("one node's 测速, slow", async () => {
    await test.click();
    await wait(150);
    assert.equal(await spins(), 0, "the spinner flashes for a quick answer");
    await row.locator('.status-icon[data-state="busy"]').waitFor({ timeout: 700 });
    assert.equal(await test.evaluate((element) => document.activeElement === element && !element.disabled), true, "the button at work is off");
    assert.equal(await content.locator(".proxy-progress").count(), 0, "said at the page's end as well");
    await press(test);
    await row.getByText("连接超时", { exact: true }).waitFor();
    assert.equal(tests, 1, "a second press while it runs");
    await row.locator('.status-icon[data-state="busy"]').waitFor({ state: "detached" });
    assert.equal(await content.getByRole("status").filter({ hasText: "巴黎 01 连接超时" }).count(), 1, "a screen reader hears the result");
  });
  await check("one node's 测速, quick", async () => {
    delay = { ms: 60, fail: false };
    await row.evaluate((element) => {
      window.spun = 0;
      new MutationObserver(() => { if (element.querySelector('.status-icon[data-state="busy"]')) window.spun++; }).observe(element, { subtree: true, childList: true, attributes: true });
    });
    await test.click();
    await row.getByText("168 ms", { exact: true }).waitFor();
    await wait(500);
    assert.equal(await page.evaluate(() => window.spun), 0, "the spinner flashed");
  });

  await check("a form is saved once", async () => {
    let saves = 0;
    await page.route("**/api/account/password", (route) => ++saves === 1
      ? route.fulfill({ status: 500, contentType: "text/plain; charset=utf-8", body: "账户文件暂时无法写入" }) : route.fallback());
    await nav("账户").click();
    await content.getByRole("button", { name: "修改密码", exact: true }).click();
    const dialog = page.getByRole("dialog", { name: "修改密码", exact: true });
    await dialog.getByLabel("当前密码", { exact: true }).fill(state.accountPassword);
    await dialog.getByRole("button", { name: "下一步", exact: true }).click();
    await dialog.getByLabel("新密码", { exact: true }).fill("another-password");
    await dialog.getByLabel("确认新密码", { exact: true }).fill("another-password");
    const save = dialog.locator('button[type="submit"]');
    await save.click();
    await save.getByText("失败", { exact: true }).waitFor();
    await press(save);
    await until(() => saves === 2, "失败 held the next click back");
    await save.getByText("完成", { exact: true }).waitFor();
    await press(save);
    await page.keyboard.press("Enter");
    await dialog.waitFor({ state: "detached" });
    assert.equal(saves, 2, "a saved form was sent again");
  });
  assert.deepEqual(errors, []);
  assert.deepEqual(wrong, []);
  console.log("PASS: failures beside their button, tried again at once; one node's test in its row; a saved form is not sent twice");
} finally {
  await browser.close();
}
