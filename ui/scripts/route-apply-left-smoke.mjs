// 设置's 应用并重启 with the page left before it ends (route-apply-fixture.mjs):
//   the page opened again shows the user's changes over what the backend
//   saved meanwhile, and nothing the user did not change waits afterwards;
//   a failure left on home goes with the next apply.
import assert from "node:assert/strict";
import { open, runScenes, until } from "./route-apply-fixture.mjs";

const scenes = {
  // Opened again later than the node: what the backend saved with it (the IP
  // rule of the new node, the time zone) is no change of the user's.
  async "opened again while it restarts"() {
    const b = await open();
    b.hold = "proxy";
    await b.pick("伦敦 01");
    await b.applyAndLeave();
    b.release();
    b.hold = "restart";
    await until(() => b.restarts() === 1, "the restart after the node");
    await b.network();
    assert.deepEqual([await b.label(), /伦敦 01/.test(await b.summary())], ["应用中", true], "the page opened again");
    assert.equal(await b.country(), "GB", "the new node's rule");
    b.release();
    await b.shut();
    // The settings read after the restart bring the new time zone.
    await until(() => b.state.settings.timezone === "Europe/London", "the new time zone");
    await b.page.waitForTimeout(1200);
    assert.ok(!(await b.bar.getAttribute("class")).includes("open"), "the bar opened again: " + await b.summary());
    assert.deepEqual(b.posts(), ["/proxy/route", "/environment/restart"]);
    await b.close();
  },
  // The same with a setting: it stays in its field, is saved over the new
  // node's rule, and nothing else is left, whichever step the page came back in.
  async "opened again with a setting"() {
    for (const step of ["proxy", "restart", "settings"]) {
      const b = await open();
      b.hold = "proxy";
      await b.pick("伦敦 01");
      await b.openDNS();
      await b.dns().fill("https://dns.example/dns-query");
      await b.applyAndLeave();
      if (step !== "proxy") {
        b.release();
        b.hold = step;
        await until(() => b.state.status.job.kind === step, step);
      }
      await b.network();
      assert.equal(await b.label(), "应用中", step);
      assert.equal(await b.dns().inputValue(), "https://dns.example/dns-query", `${step}: the edited setting`);
      b.release();
      await until(() => b.state.settings.dns_url === "https://dns.example/dns-query", `${step}: the setting saved`);
      await b.shut();
      await b.page.waitForTimeout(600);
      assert.ok(!(await b.bar.getAttribute("class")).includes("open"), `${step}: the bar opened again: ${await b.summary()}`);
      assert.equal(b.sent.find(({ path }) => path === "/settings").body.exit_policy.country_code, "GB", `${step}: the new node keeps its rule`);
      assert.equal(await b.country(), "GB");
      await b.close();
    }
  },
  // The IP rule edited with the node: the new node keeps its own, and the
  // user's still waits on the page opened again.
  async "opened again with an edited rule"() {
    for (const step of ["restart", "settings"]) {
      const b = await open();
      b.hold = "proxy";
      await b.pick("伦敦 01");
      await b.openDNS();
      await b.page.getByRole("switch", { name: "静态 IP", exact: true }).click();
      assert.match(await b.summary(), /IP 变化规则/);
      await b.applyAndLeave();
      b.release();
      b.hold = step;
      await until(() => b.state.status.job.kind === step, step);
      await b.network();
      assert.equal(await b.label(), "应用中", step);
      b.release();
      await until(async () => await b.label() === "应用并重启" && await b.summary() === "待应用：IP 变化规则", `${step}: the edit waits`);
      assert.ok(await b.page.getByLabel("静态 IP", { exact: true }).isChecked(), `${step}: the edited rule`);
      assert.deepEqual([b.state.settings.exit_policy.mode, b.state.settings.exit_policy.country_code], ["dynamic", "GB"], `${step}: the new node keeps its rule`);
      await b.close();
    }
  },
  // A failure left on home goes with the next apply, also one without a job.
  async "applied again after a failure"() {
    const b = await open({ refuse: { "/environment/resources": "磁盘空间不足" } });
    const later = async () => {
      await b.openResources();
      await b.cpus().fill("6");
      await b.bar.getByRole("button", { name: "下次启动生效", exact: true }).click();
    };
    let answer;
    b.answer = new Promise((resolve) => { answer = resolve; });
    await later();
    await until(() => b.posts().length === 1, "sent");
    await b.leave();
    await b.left();
    answer();
    await b.page.locator(".failure-card", { hasText: "应用资源配置失败" }).waitFor({ timeout: 9000 });
    await b.page.locator(".status-message.is-fail", { hasText: "应用资源配置失败" }).waitFor();
    delete b.refuse["/environment/resources"];
    await later();
    await until(() => b.allocation.cpus === 6, "saved");
    await b.shut();
    await b.leave();
    await b.left();
    await b.page.waitForTimeout(600);
    assert.equal(await b.page.locator(".failure-card").count(), 0, "the failure of an apply done since");
    assert.equal(await b.page.locator(".status-message.is-fail").count(), 0, "its line in the status bar");
    await b.close();
  },
};

await runScenes(scenes, "route apply left: a page opened again shows only the user's own changes, the next apply takes an old failure away.");
