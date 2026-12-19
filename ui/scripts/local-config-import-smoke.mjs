import assert from "node:assert/strict";
import { createWorkbench, openSettings } from "./workbench-fixture.mjs";

for (const platform of ["darwin", "windows", "linux"]) {
  let imports = 0, applies = 0, scans = 0, stale = true;
  let proxy = { active: false, selected: "", route: [], sources: [], port: 17896, running: false, core_available: true };
  let openedGuide = "";
  const f = await createWorkbench({
    nativeRequest: async body => { if (body.action === "appReference") openedGuide = body.kind; return true; },
    viewport: { width: platform === "linux" ? 540 : 1280, height: 850 },
    clientContext: { mode: "local", connection_id: "local", client_platform: platform, server_platform: platform },
    initialization: { required: true, tracked: true, started: false },
    beforeNavigate: async (page, state) => {
      await page.route("**/api/environment/guest-systems", route => route.fulfill({ json: { fresh: true, available: false } }));
      await page.route("**/api/environment/storage", route => route.fulfill({ json: { directory: "/preview/state", has_environment: false } }));
      await page.route("**/api/environment/guest-profile", route => route.fulfill({ json: { editable: false } }));
      await page.route("**/api/proxy", route => route.fulfill({ json: proxy }));
      await page.route("**/api/proxy/local-configs", route => {
        scans++;
        const configs = platform === "linux" && scans === 1 ? [] : [{ id: `config-${scans}`, client: "Clash Verge Rev", name: "当前生效配置", current: true, nodes: 1, skipped: 0, refreshable: false }];
        // Upstream eff55824: the cache Vortex clients share on macOS.
        if (platform === "darwin") configs.push({ id: "shared-cache", client: "Vortex (蓝天云 / SakuraCat)", name: "本机配置", current: false, nodes: 0, skipped: 0, refreshable: false, error: "私有缓存不含可读的节点；用服务商的明文 YAML 或订阅链接添加订阅", migration_guide: true });
        return route.fulfill({ json: { configs } });
      });
      await page.route("**/api/proxy/import-local", async route => {
        imports++;
        assert.deepEqual(Object.keys(route.request().postDataJSON()), ["id"]);
        const job = { id: `import-${imports}`, kind: "proxy", running: true };
        state.status.job = job;
        setTimeout(() => {
          state.status.job = { ...job, running: false, ...(stale ? { error: "这份配置已经更新，请重新检测后再导入。" } : {}) };
          if (!stale) proxy = { ...proxy, sources: [{ id: "local-source", name: "Clash Verge Rev", nodes: [{ id: "independent", name: "独立出口", type: "ss" }], skipped: [] }] };
        }, 120);
        return route.fulfill({ json: job });
      });
      await page.route("**/api/proxy/route", route => {
        applies++;
        assert.deepEqual(route.request().postDataJSON().node_ids, ["independent"]);
        const job = { id: "apply", kind: "proxy", running: false };
        state.status.job = job; proxy = { ...proxy, active: true, selected: "independent", route: ["independent"], running: true };
        return route.fulfill({ json: job });
      });
    },
  });
  try {
    const { page } = f;
    await page.getByRole("button", { name: "下一步：配置代理", exact: true }).click();
    const local = page.getByRole("region", { name: "导入本机代理配置", exact: true });
    if (platform === "linux") {
      await local.getByText(/还没有找到可导入的配置/).waitFor();
      // Without a local config, sources are still added on the 订阅 tab.
      assert.ok(await page.getByRole("tab", { name: "订阅", exact: true }).isVisible());
      await local.getByRole("button", { name: "重新扫描", exact: true }).click();
    }
    const button = local.getByRole("button", { name: "导入此配置", exact: true });
    await button.waitFor();
    await button.evaluate(button => { button.click(); button.click(); });
    await page.getByRole("alert").filter({ hasText: "这份配置已经更新" }).waitFor();
    assert.equal(imports, 1, "double click must submit only one job");
    assert.equal(proxy.sources.length, 0);
    await local.getByRole("button", { name: "重新扫描", exact: true }).click();
    stale = false;
    await button.click();
    // After an import the page goes to 节点 (外部导入 stays one tab away).
    await page.getByRole("button", { name: "选择节点 独立出口", exact: true }).waitFor();
    assert.equal(await page.getByRole("tab", { name: "节点", exact: true }).getAttribute("aria-selected"), "true");
    assert.equal(imports, 2);
    assert.equal(applies, 0, "import must leave exit selection explicit");
    assert.ok(await page.getByRole("button", { name: "下一步：安装", exact: true }).isDisabled());
    await page.getByRole("button", { name: "选择节点 独立出口", exact: true }).click();
    await page.getByRole("button", { name: "应用代理", exact: true }).click();
    await page.getByRole("button", { name: "下一步：安装", exact: true }).waitFor({ state: "visible" });
    await page.waitForFunction(() => [...document.querySelectorAll("button")].some(button => button.textContent === "下一步：安装" && !button.disabled));
    assert.equal(applies, 1);
    assert.equal(await page.evaluate(() => document.documentElement.scrollWidth > innerWidth), false);
    if (process.env.CAGE_LOCAL_CONFIG_EVIDENCE) await page.screenshot({ path: `${process.env.CAGE_LOCAL_CONFIG_EVIDENCE}/${platform}.png`, fullPage: true });
    if (platform === "darwin") {
      // The private cache names its state (the reason is the tooltip) and
      // offers the guide and 添加订阅, not 导入此配置.
      await page.getByRole("tab", { name: "外部导入", exact: true }).click();
      const notice = local.getByRole("listitem").filter({ hasText: "Vortex" });
      const state = notice.getByText("私有缓存 · 不能导入", { exact: true });
      await state.waitFor();
      assert.equal(await state.getAttribute("title"), "私有缓存不含可读的节点；用服务商的明文 YAML 或订阅链接添加订阅");
      assert.equal(await notice.getByRole("button", { name: "导入此配置", exact: true }).count(), 0);
      const guide = notice.getByRole("link", { name: "使用文档", exact: true });
      assert.match(await guide.getAttribute("href"), /^https:\/\/github\.com\/gege-tlph\/Claude-Cage\/blob\/main\/docs\/guide\/network\.md#/);
      await guide.click();
      await page.waitForFunction(() => document.activeElement?.tagName === "A");
      assert.equal(openedGuide, "proxy-migration");
      if (process.env.CAGE_SHOTS) for (const theme of ["light", "dark"]) {
        await page.emulateMedia({ colorScheme: theme });
        await page.mouse.move(0, 0);
        await page.waitForTimeout(250);
        await local.screenshot({ path: `${process.env.CAGE_SHOTS}/7-import-${theme}.png` });
      }
      await page.emulateMedia({ colorScheme: "light" });
      // 添加订阅 opens 订阅 with an empty subscription-link form.
      await notice.getByRole("button", { name: "添加订阅", exact: true }).click();
      assert.equal(await page.getByRole("tab", { name: "订阅", exact: true }).getAttribute("aria-selected"), "true");
      await page.getByRole("dialog", { name: "添加订阅" }).waitFor();
      const form = page.locator(".proxy-import");
      assert.equal(await form.locator(".proxy-tabs button.selected").innerText(), "订阅链接");
      assert.equal(await form.getByLabel("订阅名称", { exact: true }).inputValue(), "");
      assert.equal(await form.getByLabel("订阅链接", { exact: true }).inputValue(), "");
      if (process.env.CAGE_SHOTS) for (const theme of ["light", "dark"]) {
        await page.emulateMedia({ colorScheme: theme });
        await page.waitForTimeout(250);
        await form.screenshot({ path: `${process.env.CAGE_SHOTS}/7-add-subscription-${theme}.png` });
      }
      await page.emulateMedia({ colorScheme: "light" });
    }
    assert.deepEqual(f.errors, []);
    console.log(`PASS ${platform}: discovery, stale import recovery, duplicate-click protection, independent node import and explicit application${platform === "darwin" ? ", Vortex shared cache with guide and 添加订阅" : ""}`);
  } finally { await f.browser.close(); }
}

// #806: a legacy loopback route links the guide in place of a sentence, even
// when discovery finds nothing. Opening the guide leaves the route untouched.
{
  const opened = [];
  const proxy = {
    active: false, selected: "old", route: ["old"], port: 17896, core_available: true,
    sources: [{ id: "legacy", name: "Legacy", nodes: [{ id: "old", name: "Local", type: "socks5", blocked_reason: "本机代理端口不能用作节点" }] }],
  };
  const f = await createWorkbench({
    nativeRequest: async body => { if (body.action === "appReference") opened.push(body.kind); return true; },
  });
  try {
    const { page } = f;
    await page.route("**/api/proxy", route => route.fulfill({ json: proxy }));
    await page.route("**/api/proxy/local-configs", route => route.fulfill({ json: { configs: [] } }));
    await openSettings(page);
    await page.getByRole("button", { name: "网络与代理", exact: true }).click();
    const summary = page.locator(".proxy-summary").filter({ hasText: "代理链需要迁移" });
    await summary.waitFor({ timeout: 5000 });
    const guide = summary.getByRole("link", { name: "使用文档", exact: true });
    assert.ok(await guide.isVisible());
    await guide.click();
    await page.waitForFunction(() => document.activeElement?.tagName === "A");
    assert.deepEqual(opened, ["proxy-migration"]);
    assert.ok(await summary.getByRole("button", { name: "导入节点", exact: true }).isEnabled());
    assert.deepEqual(f.errors, []);
    console.log("PASS legacy route: 代理链需要迁移 links the guide");
  } finally { await f.browser.close(); }
}
