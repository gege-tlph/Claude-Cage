// The page of the plugin that moves accounts between computers, played by a
// stand-in with the same requests: the network step before an import asks only
// when the environment has to start, and the strip above the page says what
// the page does not: what was not carried over, a sign-in that is not
// confirmed, a failure, and the end of an export the page was left during.
import assert from "node:assert/strict";
import { join } from "node:path";
import { createWorkbench } from "./workbench-fixture.mjs";
import { smokeCaptureDirectory } from "./smoke-captures.mjs";

const shots = await smokeCaptureDirectory("plugin-transfer");
const stand = `<!doctype html><meta charset="utf-8"><body><h2>页面</h2><script>
  let id = 0; const waiting = new Map();
  addEventListener("message", ({ data }) => { waiting.get(data.id)?.(data); waiting.delete(data.id); });
  const call = (method, params) => new Promise(done => { waiting.set(++id, done); parent.postMessage({ jsonrpc: "2.0", id, method, params }, "*"); });
  const ready = call("ui/initialize", { protocolVersion: 1 });
</script>`;
const plugin = (name, title, extra) => ({ name, display_name: title, supported: true, enabled: true, loaded: true, kind: "host", source: "local", tools: [], permissions: [], contributes: { views: [{ id: name, title, url: `/api/host-tools/view/${name}` }] }, ...extra });
const view = {
  directory: "/plugins", available: true, enabled: false, folders: [], catalog: [], entries: [], drafts: [], problems: [], grants: [],
  plugins: [plugin("environment-import", "容器迁移", { standalone: true }), plugin("notes", "笔记")],
};

for (const language of ["zh-CN", "en"]) {
  const zh = language === "zh-CN";
  // What the backend answers next.
  let status = { state: "running", excluded: [] }, network = { ready: true }, answer = { structuredContent: {} };
  const asked = [], problems = [];
  const { page, browser, errors, state } = await createWorkbench({
    viewport: { width: 1280, height: 800 },
    clientContext: { mode: "local", connection_id: "local", client_platform: "windows", server_platform: "windows", connection: { state: "disconnected" } },
    async beforeNavigate(page, state) {
      state.language = { language, active: language, system: language };
      state.status.local_vm_storage = true;
      await page.route("**/api/host-tools**", route => {
        const path = new URL(route.request().url()).pathname.replace("/api/host-tools", "");
        asked.push(path);
        if (path.startsWith("/view/")) return route.fulfill({ contentType: "text/html", body: stand });
        if (path === "/transfer-status") return route.fulfill({ json: status });
        if (path === "/transfer-network") return route.fulfill({ json: network });
        if (path === "/call") return route.fulfill({ json: answer });
        return route.fulfill({ json: view });
      });
      await page.route("**/api/start", route => {
        network = { waiting: true };
        state.status.job = { id: "start", kind: "start", running: true, message: "" };
        return route.fulfill({ json: state.status.job });
      });
    },
  });
  try {
    const strip = page.locator(".plugin-transfer"), lines = strip.locator(".plugin-transfer-lines p");
    const text = (chinese, english) => zh ? chinese : english;
    const frame = () => page.frames().find(item => item.url().includes("/host-tools/view/"));
    const ask = (method, params) => frame().evaluate(([method, params]) => ready.then(() => call(method, params)), [method, params]);
    const tool = name => ask("tools/call", { name, arguments: {} });
    const open = async (title) => {
      await page.getByRole("button", { name: `${text("打开", "Open")} ${title}`, exact: true }).click();
      await page.locator(".plugin-view-frame").waitFor();
      for (let i = 0; i < 100 && !frame(); i++) await page.waitForTimeout(100);
      await frame().waitForFunction(() => window.document.readyState === "complete");
    };
    const check = async (name) => {
      await page.waitForTimeout(400); // the strip has opened
      const wide = await page.evaluate(() => [document.documentElement, ...document.querySelectorAll(".plugin-transfer, .plugin-transfer *")]
        .filter(node => !node.closest?.("svg") && node.scrollWidth > node.clientWidth + 1 && getComputedStyle(node).display !== "inline").map(node => node.className || node.tagName));
      if (wide.length) problems.push(`${language} ${name}: ${wide.join(", ")}`);
      if (!zh) {
        const shown = await strip.innerText();
        assert.doesNotMatch(shown, /\p{Script=Han}/u, name);
      }
      await page.screenshot({ path: join(shots, `${language}-${name}.png`) });
    };
    // Left during an export: the strip waits for its end and tells it.
    await open("容器迁移");
    await lines.filter({ hasText: text("正在导出账号数据", "Exporting account data") }).waitFor();
    assert.equal(await strip.getByRole("button").count(), 0);
    await check("exporting");
    status = { state: "done", at: Math.floor(Date.now() / 1000), included: { browser: true, code: true, desktop: false }, excluded: [{ kind: "session_cookies", count: 12 }, { kind: "indexeddb", count: 3 }] };
    await lines.filter({ hasText: text("账号数据已导出", "Account data exported") }).waitFor();
    assert.deepEqual(await lines.allInnerTexts(), zh
      ? ["账号数据已导出", "已包含登录数据：浏览器、Claude Code", "本机没有登录数据：Claude Desktop", "未包含：网站数据库、临时 Cookie 12 条"]
      : ["Account data exported", "Sign-in data included: Browser, Claude Code", "No sign-in data on this computer: Claude Desktop", "Not included: Website databases, Session cookies (12)"]);
    await check("exported");
    // Another plugin's page has none of it, and knows no network step.
    const reads = asked.filter(path => path === "/transfer-status").length;
    await open("笔记");
    assert.equal((await ask("ui/configureNetwork", {})).error.code, -32601);
    assert.equal(await strip.count(), 0);
    assert.equal(asked.filter(path => path === "/transfer-status").length, reads);
    // Back again it is still there, until it is put away.
    await open("容器迁移");
    await strip.getByRole("button", { name: text("关闭", "Close"), exact: true }).click();
    await strip.waitFor({ state: "detached" });
    await open("笔记");
    await open("容器迁移");
    assert.equal((await frame().evaluate(() => ready)).result.capabilities.configureNetwork, true);
    await page.waitForTimeout(300);
    assert.equal(await strip.count(), 0);

    // Online: nothing to see.
    assert.deepEqual((await ask("ui/configureNetwork", {})).result, { configured: true });
    assert.equal(await page.getByRole("dialog").count() + await strip.count(), 0);
    // Stopped: asked first; the page stays as it is while it starts.
    network = { ready: false, can_start: true };
    await frame().evaluate(() => { window.kept = true; });
    const dialog = page.getByRole("dialog", { name: text("启动环境？", "Start the environment?"), exact: true });
    let configured = ask("ui/configureNetwork", {});
    assert.equal((await dialog.locator(".modal-body").innerText()).trim(), text("导入需要环境正在运行。", "Importing needs the environment running."));
    await dialog.getByRole("button", { name: text("取消", "Cancel"), exact: true }).click();
    assert.deepEqual((await configured).result, { configured: false });
    assert.equal(state.status.job.running, false);
    configured = ask("ui/configureNetwork", {});
    await dialog.getByRole("button", { name: text("启动", "Start"), exact: true }).click();
    await lines.filter({ hasText: text("正在启动环境", "Starting the environment") }).waitFor();
    await check("starting");
    network = { ready: true };
    state.status.job = { id: "start", kind: "start", running: false };
    assert.deepEqual((await configured).result, { configured: true });
    await strip.waitFor({ state: "detached" });
    assert.equal(await frame().evaluate(() => window.kept), true, "the page was loaded again");
    // Leaving the wait goes back to the preview.
    network = { waiting: true };
    configured = ask("ui/configureNetwork", {});
    await strip.getByRole("button", { name: text("停止等待", "Stop waiting"), exact: true }).click();
    assert.deepEqual((await configured).result, { configured: false });
    // A start that failed, with the start's own reason and buttons.
    network = { can_start: true, failure: { level: "error", lead: "启动环境失败", reason: "原因是代理端口已被占用", next: "启动环境后重试", tools: ["start", "settings:network", "diagnostics", "log"] } };
    configured = ask("ui/configureNetwork", {});
    await dialog.getByRole("button", { name: text("启动", "Start"), exact: true }).click();
    await lines.filter({ hasText: text("正在启动环境", "Starting the environment") }).waitFor();
    network = { can_start: true, failure: { level: "error", lead: "配置网络失败", reason: "原因是外网已手动暂停", next: "恢复外网，再点「下一步：配置网络」", tools: ["start", "settings:network", "diagnostics", "log"] } };
    assert.deepEqual((await configured).result, { configured: false });
    await strip.locator(".failure-card").waitFor();
    await check("failure");
    await strip.getByRole("button", { name: text("关闭", "Close"), exact: true }).click();
    await strip.waitFor({ state: "detached" });

    // The end of an import: all of it at once, on a wide and a narrow window.
    answer = {
      structuredContent: { cookies: "restored" },
      _cage: {
        code_unconfirmed: true, claude_web: true,
        failure: { level: "error", lead: "恢复 Claude Desktop 授权失败", reason: "原因是登录数据解不开", next: "在原来的电脑上重新导出环境包", tools: [] },
        excluded: ["indexeddb", "firefox_storage", "local_storage", "package_exit", "cpu_model", "region", "smbios", "terminal_browser", "own_network_browser", "from_later"].map(kind => ({ kind }))
          .concat(["session_cookies", "unreadable_cookies", "container_cookies", "isolated_cookies"].map(kind => ({ kind, count: 1234 }))),
      },
    };
    const result = await tool("import_here");
    assert.deepEqual(result.result, { structuredContent: { cookies: "restored" } });
    await strip.locator(".failure-card").waitFor();
    assert.deepEqual((await lines.allInnerTexts()).slice(0, 2), zh ? ["Claude 网页版登录数据已恢复", "Claude Code 登录未确认"] : ["claude.ai sign-in data restored", "Claude Code sign-in not confirmed"]);
    await check("import");
    const theme = async (scheme) => {
      await page.emulateMedia({ colorScheme: scheme });
      await page.waitForFunction(scheme => document.documentElement.dataset.theme === scheme, scheme);
    };
    await theme("dark");
    await check("import-dark");
    await page.setViewportSize({ width: 420, height: 640 });
    await page.getByRole("button", { name: text("收起侧栏", "Collapse sidebar") }).first().click();
    await check("import-narrow-dark");
    await theme("light");
    await check("import-narrow");
    assert.ok(await page.locator(".plugin-view-frame").evaluate(node => node.clientHeight) > 200, "no room left for the page");
    // The next thing the page begins puts it away.
    answer = { structuredContent: {} };
    await tool("preview_package");
    await strip.waitFor({ state: "detached" });
    assert.deepEqual(problems, []);
    assert.deepEqual(errors, []);
  } finally {
    await browser.close();
  }
}
console.log(`The page that moves accounts has its network step and its notices. ${shots}`);
