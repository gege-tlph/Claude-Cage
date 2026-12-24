import assert from "node:assert/strict";
import { mkdir } from "node:fs/promises";
import { createWorkbench, openSettings } from "./workbench-fixture.mjs";

const failure = "联网检查未通过：浏览器语言（未通过）。语言与已保存的设置不一致。请核对语言设置后重新检测。外网保持关闭。";
const output = process.env.CAGE_SAFETY_SCREENSHOTS || "/tmp/cage-safety-checklist";
await mkdir(output, { recursive: true });
const platforms = process.env.CAGE_TEST_BROWSER === "webkit" ? ["darwin"] : ["darwin", "windows", "linux"];

for (const platform of platforms) {
  const { browser, page, state, errors } = await createWorkbench({
    clientContext: { mode: "local", connection_id: "local", client_platform: platform, server_platform: platform, connection: { state: "disconnected" } },
    // Session history is unrelated to this check. Resolve its poll immediately
    // so WebKit does not report a cancelled poll when this test reloads pages.
    beforeNavigate: page => page.addInitScript(() => {
      const fetch = window.fetch;
      window.fetch = (input, ...args) => String(input) === "/api/cli/sessions"
        ? Promise.resolve(new Response('{"sessions":[]}', { headers: { "Content-Type": "application/json" } }))
        : fetch(input, ...args);
    }),
  });
  const checklist = page.getByRole("dialog", { name: "网络与隔离检查", exact: true });
  const link = parent => parent.getByRole("button", { name: "查看检查清单", exact: true });
  const showChecklist = async (button, keyboard = false) => {
    if (keyboard) { await button.focus(); await button.press("Enter"); }
    else await button.click();
    await checklist.waitFor();
    assert.equal(await page.getByRole("dialog").evaluateAll(nodes => nodes.at(-1).getAttribute("aria-label")), "网络与隔离检查");
    await checklist.getByRole("heading", { name: "关键检查", exact: true }).waitFor();
    await checklist.getByText("1 / 2 通过", { exact: true }).waitFor();
    const failed = checklist.locator("details").filter({ hasText: "浏览器语言" });
    await failed.locator("summary").click();
    await failed.getByText("语言与已保存的设置不一致", { exact: true }).waitFor();
    await failed.getByText("请核对语言设置后重新检测", { exact: true }).waitFor();
  };
  const closeChecklist = async () => {
    await page.keyboard.press("Escape");
    await checklist.waitFor({ state: "hidden" });
  };
  try {
    Object.assign(state.status, {
      ready: true, vm_running: true,
      job: { id: "failed-check", kind: "safety", running: false, error: failure, message: "环境检查未完成", log: "fixture check log" },
      safety: {
        gate: { mode: "closed", reason: failure }, error: failure,
        report: { created_at: new Date().toISOString(), checks: [
          { id: "dns", title: "加密 DNS", critical: true, state: "passed", evidence: "DNS 通过指定代理" },
          { id: "browser", title: "浏览器语言", critical: true, state: "failed", evidence: "语言与已保存的设置不一致", remedy: "请核对语言设置后重新检测" },
        ] },
      },
    });
    await page.reload();
    const homeError = page.getByRole("alert").filter({ hasText: failure });
    await link(homeError).waitFor();
    await page.screenshot({ path: `${output}/${platform}-failure.png` });
    const postCount = () => state.requests.filter(r => r.method === "POST").length;
    const beforeOpening = postCount();
    await showChecklist(link(homeError), true);
    await page.screenshot({ path: `${output}/${platform}-checklist.png` });
    await closeChecklist();
    assert.equal(postCount(), beforeOpening, "viewing a checklist must not start checks or open networking");
    assert.equal(await link(homeError).evaluate(node => node === document.activeElement), true);

    const feedback = page.locator(".status-activity");
    state.status.job = { ...state.status.job, id: "failed-check-notification" };
    // Home has the failure and its link; the status bar has them where that
    // is out of sight.
    await page.waitForTimeout(3500);
    assert.equal(await link(feedback).count(), 0, "the link twice on home");
    await openSettings(page);
    await showChecklist(link(feedback));
    await closeChecklist();
    await page.keyboard.press("Escape");
    await page.getByRole("region", { name: "设置", exact: true }).waitFor({ state: "detached" });

    await page.getByRole("button", { name: "操作日志", exact: true }).click();
    const log = page.getByRole("dialog", { name: "操作日志", exact: true });
    await log.getByRole("button", { name: "简易", exact: true }).click();
    await log.getByText(failure, { exact: true }).waitFor();
    await page.keyboard.press("Escape");
    assert.equal(await log.count(), 0);

    state.status.job.setup_progress = { phase: "services", label: "环境服务" };
    await page.reload();
    const setup = page.getByRole("region", { name: "环境安装进度", exact: true });
    await showChecklist(link(setup));
    await closeChecklist();
    delete state.status.job.setup_progress;
    await page.reload();

    await page.route("**/api/settings/probe", route => route.fulfill({ status: 409, contentType: "text/plain; charset=utf-8", body: failure }));
    await openSettings(page);
    await page.getByRole("navigation", { name: "设置分组" }).getByRole("button", { name: "网络与代理", exact: true }).click();
    const settings = page.getByRole("region", { name: "设置", exact: true });
    // 加密 DNS sits in the 高级 fold since the new network layout (d6ef14b8).
    await settings.locator("summary").filter({ hasText: "高级" }).click();
    await settings.locator("summary").filter({ hasText: /^加密 DNS/ }).click();
    const dns = settings.getByLabel("加密 DNS", { exact: true });
    await dns.fill("https://example.com/dns-query");
    await settings.getByRole("button", { name: "检测出口", exact: true }).click();
    const settingsError = settings.getByRole("alert").filter({ hasText: failure });
    await showChecklist(link(settingsError), true);
    await closeChecklist();
    assert.equal(await dns.inputValue(), "https://example.com/dns-query", "viewing checks must preserve unsaved settings");
    assert.equal(await settings.isVisible(), true);
    await dns.fill(state.settings.dns_url);

    await page.route("**/api/proxy/route", route => route.fulfill({ status: 409, contentType: "text/plain; charset=utf-8", body: "关键检测证据不完整，外网保持关闭" }));
    // Settings has no 重新应用 since the submit bar (d6ef14b8): a node is picked in the list and
    // applied from the bar, so the source gets a second node to switch to.
    await page.route("**/api/proxy", route => route.fulfill({ json: {
      active: true, selected: "fixture-node", route: ["fixture-node"], port: 17896, core_available: true, running: true,
      state: "ready", state_label: "已联网", network_open: true,
      sources: [{ id: "fixture-source", name: "测试来源", remote: false, interval_hours: 0, nodes: [
        { id: "fixture-node", name: "测试节点", type: "http" }, { id: "fixture-node-2", name: "测试节点二", type: "http" },
      ] }],
    } }));
    await settings.getByRole("tab", { name: "订阅", exact: true }).click();
    await settings.getByRole("tab", { name: "节点", exact: true }).click();
    await settings.getByRole("button", { name: "选择节点 测试节点二", exact: true }).click();
    await page.getByRole("region", { name: "待应用的修改", exact: true }).locator("button.primary").click();
    const restart = page.getByRole("dialog").filter({ hasText: "重启" });
    if (await restart.count()) await restart.locator("button.primary, button.danger").last().click();
    const proxyError = settings.getByRole("alert").filter({ hasText: "关键检测证据不完整" });
    await showChecklist(link(proxyError));
    await closeChecklist();
    // The failed switch stays pending in the bar; it is given up before leaving.
    await page.getByRole("region", { name: "待应用的修改", exact: true }).getByRole("button", { name: "放弃修改", exact: true }).click();
    await page.waitForFunction(() => !document.querySelector(".settings-submit.open"));
    await settings.getByRole("button", { name: "返回", exact: true }).first().click();

    await page.route("**/api/projects/open", route => route.fulfill({ status: 409, contentType: "text/plain; charset=utf-8", body: failure }));
    await page.getByRole("button", { name: "添加项目", exact: true }).click();
    const projects = page.getByRole("dialog", { name: "打开项目", exact: true });
    await projects.getByRole("button", { name: "打开项目", exact: true }).click();
    await showChecklist(link(projects));
    await closeChecklist();
    assert.equal(await projects.isVisible(), true);
    await projects.getByRole("button", { name: "取消", exact: true }).click();

    for (const viewport of [{ width: 820, height: 558 }, { width: 560, height: 812 }]) {
      await page.setViewportSize(viewport);
      if (viewport.width === 560) await page.getByRole("button", { name: "收起侧栏", exact: true }).click();
      await showChecklist(link(homeError));
      assert.equal(await page.evaluate(() => document.documentElement.scrollWidth > innerWidth), false);
      await closeChecklist();
      await page.screenshot({ path: `${output}/${platform}-${viewport.width}.png` });
    }

    state.status.job = { ...state.status.job, id: "unrelated-error", error: "项目文件夹连接失败" };
    await page.reload();
    const unrelated = page.getByRole("alert").filter({ hasText: "项目文件夹连接失败" });
    await unrelated.waitFor();
    assert.equal(await link(unrelated).count(), 0);
    assert.equal(state.status.safety.gate.mode, "closed");
    assert.deepEqual(errors, []);
    console.log(`PASS ${platform}: home, notification, details, setup, settings, proxy, project, keyboard, return focus, compact layout and no mutations`);
  } finally { await browser.close(); }
}
