// 设置 › 网络与代理's 应用并重启 against a stand-in for the backend
// (route-apply-fixture.mjs):
//   a restart is asked once, before anything is sent, and only when there is
//   one: another country, first use, another proxy address, a setting of the
//   environment changed with the node; 取消 leaves the button as it was;
//   a port typed in 诊断 is not applied with a node;
//   ← and the other sections leave while it applies, and it goes on; back on
//   the page it is still 应用中; what fails after that shows in the status bar
//   and on home.
// What comes of the page opened again: route-apply-left-smoke.mjs.
import assert from "node:assert/strict";
import { open, runScenes, until } from "./route-apply-fixture.mjs";
import { openSettings } from "./workbench-fixture.mjs";

const BODY = "停止环境时终端里正在运行的命令和 Claude Code 会话、浏览器、编辑器、Claude Desktop 将结束运行，请确认你的工作已保存。";

const scenes = {
  // Another country with 跟随出口时区: asked once, nothing sent before the answer.
  async "another country"() {
    const b = await open();
    await b.pick("伦敦 01");
    await until(async () => /时区跟随新出口/.test(await b.summary()), "the bar names the zone");
    assert.equal(await b.label(), "应用并重启");
    await b.button.click();
    await b.dialog.waitFor();
    assert.deepEqual(b.posts(), [], "sent before the answer");
    await b.agree();
    await until(() => b.restarts() === 1, "the restart after the node");
    assert.deepEqual(b.posts().slice(0, 2), ["/proxy/route", b.posts()[1]]);
    await until(() => !b.state.status.job.running && b.state.status.vm_running, "the environment runs again");
    await until(async () => !(await b.bar.getAttribute("class")).includes("open"), "the bar closes");
    assert.equal(b.restarts(), 1, "one restart");
    assert.equal(b.dialogs.length, 1, "asked once: " + b.dialogs.join(" | "));
    assert.ok(b.dialogs[0].includes(BODY), b.dialogs[0]);
    assert.doesNotMatch(b.dialogs[0], /后续只切换节点/);
    await b.close();
  },
  // The same country, and an exit whose country only its address tells: no
  // restart, and so no question.
  async "the same country"() {
    const b = await open();
    await b.pick("洛杉矶 02");
    await until(async () => await b.label() === "应用", "应用, without a restart");
    await b.button.click();
    await until(() => b.proxy.selected === "n1", "the node applied");
    await b.page.waitForTimeout(900);
    assert.deepEqual([b.posts(), b.dialogs], [["/proxy/route"], []]);
    await b.close();
    const c = await open({ proxy: { selected: "plain", route: ["plain"] }, status: { location: { country: "美国", country_code: "US", city: "洛杉矶", timezone: "America/Los_Angeles", ip: "203.0.113.4", checked_at: new Date().toISOString() } } });
    await c.pick("洛杉矶 02");
    await until(async () => await c.label() === "应用", "应用, the exit is in the US already");
    await c.pick("东京 01");
    await until(async () => await c.label() === "应用并重启", "应用并重启 for another country");
    await c.close();
  },
  // First use, and a proxy address the running environment does not have.
  async "first use"() {
    const b = await open({ proxy: { active: false, selected: "", route: [], restart_to_apply: true }, settings: { auto_timezone: false } });
    await b.pick("洛杉矶 01");
    assert.equal(await b.label(), "应用并重启");
    await b.button.click();
    await b.agree();
    await until(() => b.proxy.active, "the node applied");
    await b.page.waitForTimeout(700);
    assert.equal(b.dialogs.length, 1, "asked once: " + b.dialogs.join(" | "));
    assert.ok(b.dialogs[0].includes(BODY), b.dialogs[0]);
    // The route's own job restarts it.
    assert.equal(b.restarts(), 0);
    await b.close();
    // The route went with its subscription; the address is the same.
    const c = await open({ proxy: { active: false, selected: "", route: [], restart_to_apply: false }, settings: { auto_timezone: false } });
    await c.pick("洛杉矶 01");
    assert.equal(await c.label(), "应用");
    await c.button.click();
    await until(() => c.proxy.active, "the node applied");
    assert.deepEqual(c.dialogs, [], "asked without a restart");
    await c.close();
  },
  // A port typed in 诊断 waits for its own button; before any node is applied
  // that button is off, and the port goes with the first one.
  async "a typed port"() {
    const b = await open();
    const port = () => b.page.getByLabel("独立代理端口", { exact: true });
    await b.tab("诊断");
    await port().fill("18000");
    await b.tab("节点");
    await b.pick("洛杉矶 02");
    assert.equal(await b.label(), "应用");
    await b.button.click();
    await until(() => b.proxy.selected === "n1", "the node applied");
    assert.equal(b.sent[0].body.port, 17896, "the typed port went with the node");
    assert.deepEqual(b.dialogs, []);
    await b.tab("诊断");
    assert.equal(await port().inputValue(), "18000", "the typed port is kept");
    await until(() => b.page.getByRole("button", { name: "应用端口并重启核心", exact: true }).isEnabled(), "its button");
    await b.page.getByRole("button", { name: "应用端口并重启核心", exact: true }).click();
    await b.agree();
    await until(() => b.proxy.port === 18000, "the port applied by its button");
    assert.equal(b.dialogs.length, 1);
    await b.close();
    const c = await open({ proxy: { active: false, selected: "", route: [] }, settings: { auto_timezone: false }, status: { vm_running: false, ready: false } });
    await c.tab("诊断");
    await c.page.getByLabel("独立代理端口", { exact: true }).fill("18001");
    assert.ok(await c.page.getByRole("button", { name: "应用端口并重启核心", exact: true }).isDisabled());
    await c.tab("节点");
    await c.pick("洛杉矶 01");
    await c.button.click();
    await until(() => c.proxy.active, "the node applied");
    assert.equal(c.sent[0].body.port, 18001);
    assert.deepEqual(c.dialogs, []);
    await c.close();
  },
  // 取消 in the question: nothing sent, the button as it was.
  async "取消"() {
    const b = await open();
    await b.pick("伦敦 01");
    await b.button.click();
    await b.dialog.getByRole("button", { name: "取消", exact: true }).click();
    for (let i = 0; i < 12; i++) {
      assert.equal(await b.label(), "应用并重启", "the button after 取消");
      await b.page.waitForTimeout(100);
    }
    assert.deepEqual(b.posts(), []);
    assert.match(await b.summary(), /伦敦 01/);
    await b.close();
  },
  // A chain asks by its exit, a Ferry one included; another relay is no restart.
  async "a chain"() {
    const b = await open({ proxy: { selected: "ferry", route: ["n0", "ferry"] } });
    await b.page.locator(".proxy-hop-pick").first().click();
    await b.pick("伦敦 01");
    await until(async () => /伦敦 01\s*→\s*Ferry 新加坡/.test(await b.summary()), "another relay chosen");
    assert.equal(await b.label(), "应用");
    await b.button.click();
    await until(() => b.proxy.route[0] === "n2", "the chain applied");
    await until(async () => !(await b.bar.getAttribute("class")).includes("open"), "the bar closes");
    assert.deepEqual([b.dialogs, b.restarts()], [[], 0]);
    await b.close();
    const c = await open();
    await c.pick("Ferry 新加坡");
    assert.equal(await c.label(), "应用并重启");
    await c.button.click();
    await c.agree();
    await until(() => c.restarts() === 1, "the restart for the Ferry exit");
    assert.equal(c.dialogs.length, 1);
    await c.close();
  },
  // A setting that restarts, changed with the node: one question for both.
  async "with a setting"() {
    const b = await open();
    await b.pick("伦敦 01");
    await b.page.evaluate(() => window.dispatchEvent(new CustomEvent("cage-settings-section", { detail: "dns" })));
    await b.page.getByLabel("加密 DNS", { exact: true }).fill("https://dns.example/dns-query");
    await b.button.click();
    await b.agree();
    await until(() => b.posts().includes("/settings"), "the settings saved after the node");
    await until(async () => !(await b.bar.getAttribute("class")).includes("open"), "the bar closes");
    assert.equal(b.state.settings.dns_url, "https://dns.example/dns-query");
    assert.equal(b.proxy.selected, "n2");
    assert.equal(b.dialogs.length, 1, "asked once: " + b.dialogs.join(" | "));
    await b.close();
  },
  // Another section, ← and back while the node is applied.
  async "left while applying"() {
    const b = await open();
    b.hold = "proxy";
    await b.pick("伦敦 01");
    await b.button.click();
    await b.agree();
    await until(async () => await b.label() === "应用中", "应用中");
    await b.section("通用");
    await b.page.locator(".settings-sidebar button.selected", { hasText: "通用" }).waitFor({ timeout: 2000 });
    assert.equal(b.dialogs.length, 1, "asked on leaving the section: " + b.dialogs.slice(1).join(" | "));
    assert.deepEqual([await b.label(), /伦敦 01/.test(await b.summary())], ["应用中", true], "another section shows the apply");
    await b.network();
    assert.deepEqual([await b.label(), /伦敦 01/.test(await b.summary())], ["应用中", true], "the section again");
    await b.page.locator(".proxy-node.selected", { hasText: "伦敦 01" }).waitFor();
    await b.leave();
    await b.left();
    await b.network();
    assert.equal(b.dialogs.length, 1, "asked on ←: " + b.dialogs.slice(1).join(" | "));
    assert.deepEqual([await b.label(), /伦敦 01/.test(await b.summary())], ["应用中", true], "the page opened again");
    await b.page.locator(".proxy-node.selected", { hasText: "伦敦 01" }).waitFor();
    assert.equal(b.restarts(), 0);
    b.release();
    await until(() => b.restarts() === 1, "the restart, from a page opened again");
    await until(async () => await b.label() === "完成", "完成");
    await until(async () => !(await b.bar.getAttribute("class")).includes("open"), "the bar closes");
    assert.equal(await b.page.locator(".proxy-node.selected").count(), 0, "the applied node is no draft");
    // Away for good: it restarts all the same, and nothing is left to say.
    b.hold = "proxy";
    await b.pick("东京 01");
    await b.button.click();
    await b.agree();
    await until(async () => await b.label() === "应用中", "应用中");
    await b.leave();
    await b.left();
    b.release();
    await until(() => b.restarts() === 2, "the restart with settings closed");
    await until(() => !b.state.status.job.running, "restarted");
    await b.page.waitForTimeout(1200);
    assert.equal(await b.page.locator(".failure-card").count(), 0);
    assert.equal(b.dialogs.length, 2);
    await b.close();
  },
  // What fails with the page gone: the node's job, the restart's job and a
  // restart the backend refuses.
  async "failed after leaving"() {
    const start = async (options) => {
      const b = await open(options);
      b.hold = "proxy";
      await b.pick("伦敦 01");
      await b.button.click();
      await b.agree();
      await until(async () => await b.label() === "应用中", "应用中");
      await b.leave();
      await b.left();
      return b;
    };
    // Home has the card; the status bar says it over settings, where the
    // card is out of sight.
    const said = async (b, bar, card) => {
      await b.page.locator(".failure-card", { hasText: card }).waitFor({ timeout: 9000 });
      assert.equal(await b.page.locator(".status-message.is-fail").count(), 0, "said twice on home");
      await openSettings(b.page);
      await b.page.locator(".status-message.is-fail", { hasText: bar }).waitFor();
      await b.page.keyboard.press("Escape");
      await b.page.locator(".settings-page").waitFor({ state: "detached" });
    };
    const node = await start();
    node.fail.proxy = "节点没有通过检查";
    node.release();
    await said(node, "proxy失败", "节点没有通过检查");
    assert.equal(node.restarts(), 0, "restarted for a node not applied");
    await node.close();
    const job = await start();
    job.fail.restart = "虚拟机没有启动";
    job.release();
    await said(job, "restart失败", "虚拟机没有启动");
    await job.close();
    const refused = await start({ refuse: { "/environment/restart": "请先恢复环境存储" } });
    refused.release();
    await said(refused, "重启环境失败", "重启环境失败，原因是请先恢复环境存储");
    assert.equal(await refused.page.locator(".failure-card").getByRole("button", { name: "重启环境", exact: true }).count(), 1);
    // A later job is the newer news.
    refused.job("network-recovery");
    await refused.page.locator(".failure-card").waitFor({ state: "detached" });
    await refused.close();
  },
  // Failed while another section is open: that section says why.
  async "failed in another section"() {
    const b = await open();
    b.hold = "proxy";
    await b.pick("伦敦 01");
    await b.button.click();
    await b.agree();
    await until(async () => await b.label() === "应用中", "应用中");
    await b.section("通用");
    b.fail.proxy = "节点没有通过检查";
    b.release();
    await until(async () => await b.label() === "失败", "失败");
    await b.page.locator(".settings-content .failure-card", { hasText: "节点没有通过检查" }).waitFor();
    await until(async () => !(await b.bar.getAttribute("class")).includes("open"), "the bar closes");
    assert.equal(b.restarts(), 0);
    await b.close();
  },
  // 保存并启动环境 from a failed start starts it after the node, left or not.
  async "a start carried on"() {
    const failure = { level: "error", lead: "启动环境失败", reason: "原因是所选节点连不上", tools: ["settings:network"] };
    const b = await open({ status: { vm_running: false, ready: false, job: { id: "s0", kind: "start", running: false, error: "启动环境失败", failure } }, settingsPage: false });
    await b.page.locator(".failure-card").getByRole("button", { name: "网络与代理", exact: true }).click();
    await b.network();
    b.hold = "proxy";
    await b.pick("伦敦 01");
    assert.equal(await b.label(), "保存并启动环境");
    await b.button.click();
    await until(async () => await b.label() === "启动中", "启动中");
    await b.leave();
    await b.left();
    b.release();
    await until(() => b.posts().includes("/start"), "the start after the node");
    assert.deepEqual([b.posts(), b.dialogs], [["/proxy/route", "/start"], []]);
    await b.close();
  },
  // 停止环境 while the node is applied: no restart and nothing failed.
  async "stopped while applying"() {
    const b = await open();
    b.hold = "proxy";
    await b.pick("伦敦 01");
    await b.button.click();
    await b.agree();
    await until(async () => await b.label() === "应用中", "应用中");
    await b.leave();
    await b.left();
    await b.page.getByRole("button", { name: "停止环境", exact: true }).click();
    await b.agree();
    await until(() => !b.state.status.vm_running, "stopped");
    await b.page.waitForTimeout(1800);
    assert.deepEqual(b.posts().slice(1), ["/stop"], "restarted after 停止环境");
    assert.equal(await b.page.locator(".failure-card").count(), 0);
    await b.close();
  },
};

await runScenes(scenes, "route apply: a restart is asked once and only when there is one, 取消 changes nothing, a typed port stays typed, leaving lets the apply go on and its failure shows on home.");
