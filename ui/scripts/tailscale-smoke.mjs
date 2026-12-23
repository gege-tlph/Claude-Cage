import assert from "node:assert/strict";
import { mkdir, writeFile } from "node:fs/promises";
import { fileURLToPath } from "node:url";
import { createWorkbench } from "./workbench-fixture.mjs";
const engine = process.env.CAGE_TEST_BROWSER || "chromium";
const output = new URL(`../../docs/test-reports/2026-11-09-tailscale-redesign/${engine}/`, import.meta.url);
await mkdir(output, { recursive: true });
const controlURLs = [];
let copied = "", copyRefused = false, fail = false, delayed = false, failKey = false, failService = false, failBrowser = true;
const stopped = { installed: true, version: "1.104.5", enabled: false, backend: "Stopped", ips: [], peers: [], keys: [], forwards: [], user: "cage", ssh_port: 22 };
// Not installed (tailnet.go): the state's name without the reading line.
let tail = { installed: false, enabled: false, backend: "NotInstalled", ips: [], peers: [], keys: [] };
const { browser, page, state, errors } = await createWorkbench({ beforeNavigate: (_page, fixture) => { fixture.status.ready = fixture.status.vm_running = true; }, nativeRequest: body => { if (body.action === "clipboardWrite") { if (copyRefused) throw new Error("剪贴板正被另一个程序占用"); copied = body.text; return true; } } });
const checks = [];
const open = page.getByRole("button", { name: "打开 Tailscale", exact: true });
const panel = page.getByRole("main", { name: "Tailscale", exact: true });
const refresh = () => panel.getByRole("button", { name: "刷新 Tailscale 状态" }).click();
try {
  await page.route("**/api/browser/new", route => failBrowser ? route.fulfill({ status: 502, body: "浏览器暂未响应" }) : route.fallback());
  await page.route("**/api/tailscale**", async route => {
    const request = route.request(), action = new URL(request.url()).pathname.split("/").at(-1), body = request.postDataJSON();
    if (fail) return route.fulfill({ status: 502, contentType: "text/plain", body: "Tailscale 暂未响应，请稍后重试" });
    if (["connect", "login"].includes(action)) tail = { ...tail, enabled: true, backend: "NeedsLogin", ...(delayed ? {} : { auth_url: "https://login.tailscale.com/a/fixture-login" }) };
    if (["disconnect", "logout"].includes(action)) tail = { ...tail, enabled: false, backend: "Stopped", proxy_url: "", ips: [], peers: [], forwards: [], auth_url: "" };
    if (action === "add-key") {
      if (failKey) return route.fulfill({ status: 502, body: "请粘贴一条有效的 SSH 公钥" });
      tail.keys.push(body.key);
    }
    if (action === "remove-key") tail.keys = tail.keys.filter(key => key !== body.key);
    if (action === "control-server") { controlURLs.push(body.control_url); tail = { ...tail, control_url: body.control_url }; }
    if (action === "open-service") {
      if (failService) return route.fulfill({ status: 502, body: "设备未出现在当前 Tailscale 网络中" });
      assert.equal(body.host, "100.88.2.4"); assert.equal(body.port, 8080);
      tail.forwards = [{ host: body.host, port: body.port, address: "127.0.0.1:32123" }];
    }
    return route.fulfill({ json: tail });
  });
  await open.waitFor();
  const position = await open.boundingBox(), browserPosition = await page.getByRole("button", { name: "打开浏览器", exact: true }).boundingBox();
  // Tailscale's row sits below the browser's, after Claude Desktop and Claude
  // 账号管理 (the sidebar gained rows since this check was written).
  assert.ok(position.y > browserPosition.y, "Tailscale's row below the browser's");
  await open.focus(); await page.keyboard.press("Enter"); await panel.getByText("尚未安装", { exact: true }).waitFor();
  await panel.getByRole("button", { name: "安装 Tailscale", exact: true }).waitFor();
  assert.equal(await panel.getByText(/正在读取/).count(), 0, "尚未安装 says it is reading");
  await refresh();
  await page.waitForTimeout(300);
  assert.equal(await panel.getByText(/正在读取/).count(), 0, "尚未安装 says it is reading after 刷新");
  assert.equal(await panel.locator(".tailscale-overview > p").count(), 0);
  await page.screenshot({ animations: "disabled", path: fileURLToPath(new URL("not-installed.png", output)) });
  tail = stopped;
  await refresh(); await panel.getByText("已断开", { exact: true }).waitFor();
  assert.equal(await open.getAttribute("aria-current"), "page");
  assert.equal(await page.getByRole("dialog").count(), 0);
  assert.equal(await panel.locator("textarea").count(), 0);
  await panel.getByText("连接后查看你的设备", { exact: true }).waitFor();
  // No line under the empty device list or at the page's end, and no empty paragraph.
  assert.equal(await panel.locator(".tailscale-empty p").count(), 0);
  assert.equal(await panel.locator("p:empty").count(), 0);
  // 控制服务器 is a plain text field: a bare host is saved as HTTPS, with no
  // bubble of the browser's own (UI scan 12-14).
  await panel.getByRole("button", { name: /^控制服务器/ }).click();
  const control = panel.locator("#tailnet-control-server");
  const controlField = control.getByLabel("自建控制服务器地址（HTTPS，留空为官方）", { exact: true });
  assert.equal(await controlField.getAttribute("type"), "text");
  await controlField.fill("headscale.example.test");
  await control.getByRole("button", { name: "保存", exact: true }).click();
  await control.getByRole("button", { name: "恢复官方服务", exact: true }).click();
  await control.getByRole("button", { name: "恢复官方服务", exact: true }).waitFor({ state: "hidden" });
  assert.deepEqual(controlURLs, ["https://headscale.example.test", ""]);
  await panel.getByRole("button", { name: /^控制服务器/ }).click();
  await page.screenshot({ animations: "disabled", path: fileURLToPath(new URL("disconnected.png", output)) });
  await panel.getByRole("button", { name: "连接并登录", exact: true }).click();
  await panel.getByRole("alert").filter({ hasText: "登录页面未能打开" }).waitFor();
  failBrowser = false;
  await panel.getByRole("button", { name: "打开登录页面", exact: true }).click();
  await panel.waitFor({ state: "hidden" });
  assert.ok(state.requests.some(r => r.path === "/browser/new" && r.body.url === "https://login.tailscale.com/a/fixture-login" && r.body.incognito === false));
  checks.push("keyboard entry; enrollment precedes SSH; browser launch failure keeps login retry; official login opens in regular Cage browser");
  const connected = { ...tail, enabled: true, backend: "Running", tailnet: "林间私网", account: "owner@example.invalid", name: "cage-workbench.test.ts.net", hostname: "cage-workbench", os: "macOS", auth_url: "", ips: ["100.88.2.3"], proxy_url: "http://cage:fixture-credential@127.0.0.1:32100", peers: [{ name: "offline-server.test.ts.net", hostname: "offline-server", os: "linux", ip: "100.88.2.5", online: false }, { name: "my-computer.test.ts.net", hostname: "my-computer", os: "macOS", ip: "100.88.2.4", online: true }] };
  tail = structuredClone(connected);
  await panel.getByText("已连接", { exact: true }).waitFor();
  await panel.getByText("林间私网", { exact: true }).waitFor();
  await panel.getByText("登录账号 · owner@example.invalid", { exact: true }).waitFor();
  assert.equal(await panel.locator(".tailscale-peer").first().getByText("my-computer", { exact: true }).count(), 1);
  await panel.getByLabel("搜索设备").fill("100.88.2.5"); assert.equal(await panel.locator(".tailscale-peer").count(), 1);
  await panel.getByLabel("搜索设备").fill("missing"); await panel.getByText("没有匹配的设备，请尝试其他名称或地址。", { exact: true }).waitFor();
  await panel.getByLabel("搜索设备").fill("");
  await page.screenshot({ animations: "disabled", path: fileURLToPath(new URL("connected.png", output)) });
  await panel.getByRole("button", { name: "复制地址", exact: true }).click(); assert.equal(copied, "100.88.2.3");
  await panel.getByRole("button", { name: "复制 my-computer 的地址", exact: true }).click(); assert.equal(copied, "100.88.2.4");
  checks.push("network/account/self identity; online-first device list; name and IP search with empty feedback; address copy");
  const peer = panel.locator(".tailscale-peer").first();
  // A copy is said on its button only: the icon is a check for a moment, a
  // screen reader hears 已复制, nothing is written at the page's end.
  const copyPeer = peer.getByRole("button", { name: "复制 my-computer 的地址", exact: true });
  await panel.locator(".lucide-check").waitFor({ state: "detached" });
  await copyPeer.click();
  await copyPeer.locator(".lucide-check").waitFor();
  assert.equal(await panel.locator(".lucide-check").count(), 1, "another button says it as well");
  assert.equal(await panel.locator(".tailscale-notice").count(), 0);
  assert.equal(await panel.getByRole("status").filter({ hasText: "已复制" }).count(), 1);
  await copyPeer.locator(".lucide-copy").waitFor({ timeout: 2500 });
  assert.equal(await panel.getByRole("status").filter({ hasText: "已复制" }).count(), 0);
  // One that did not work says why in the row, until the next copy.
  copyRefused = true;
  await copyPeer.click();
  await peer.getByRole("alert").getByText("复制失败，原因是剪贴板正被另一个程序占用", { exact: true }).waitFor();
  await page.waitForTimeout(1500);
  assert.equal(await peer.getByRole("alert").count(), 1, "the reason went by itself");
  copyRefused = false;
  await copyPeer.click();
  await copyPeer.locator(".lucide-check").waitFor();
  assert.equal(await panel.getByRole("alert").count(), 0);
  checks.push("a copy shows on its button only; a refused one says why in its row");
  await peer.getByRole("button", { name: "使用设备", exact: true }).focus(); await page.keyboard.press("Enter");
  await peer.getByLabel("SSH 连接", { exact: true }).fill("local-user");
  await peer.getByRole("button", { name: "复制 SSH 命令", exact: true }).click(); assert.equal(copied, "ssh -l 'local-user' 100.88.2.4");
  await peer.getByLabel("服务端口", { exact: true }).fill("8080");
  failService = true;
  await peer.getByRole("button", { name: "创建连接地址", exact: true }).click(); await panel.getByRole("alert").waitFor();
  assert.equal(await peer.getByLabel("服务端口").inputValue(), "8080");
  failService = false;
  await peer.getByRole("button", { name: "创建连接地址", exact: true }).click();
  await peer.getByText("127.0.0.1:32123", { exact: true }).waitFor();
  await peer.getByRole("button", { name: "复制端口 8080 的连接地址", exact: true }).click(); assert.equal(copied, "127.0.0.1:32123");
  await peer.getByRole("button", { name: "打开 HTTP 页面", exact: true }).click(); await panel.waitFor({ state: "hidden" });
  assert.ok(state.requests.some(r => r.path === "/browser/new" && r.body.url === "http://127.0.0.1:32123"));
  checks.push("per-device SSH uses supplied username; service mapping errors preserve port; TCP mapping copied and HTTP page opened");
  await open.click(); await panel.getByText("已连接", { exact: true }).waitFor();
  await panel.getByRole("button", { name: "应用访问私网", exact: true }).click();
  await panel.getByRole("button", { name: "复制私网代理地址", exact: true }).click(); assert.equal(copied, tail.proxy_url);
  assert.equal(await panel.getByText(tail.proxy_url, { exact: true }).count(), 0);
  await panel.getByRole("button", { name: "从其他设备 SSH 到 Cage lite", exact: true }).focus(); await page.keyboard.press("Enter");
  await panel.getByRole("button", { name: "复制连接 Cage lite 命令" }).click(); assert.equal(copied, "ssh cage@100.88.2.3");
  await panel.getByLabel("连接设备的 SSH 公钥", { exact: true }).fill("ssh-ed25519 AAAAFixture local");
  failKey = true; await panel.getByRole("button", { name: "添加公钥", exact: true }).click(); await panel.getByRole("alert").waitFor();
  assert.equal(await panel.getByLabel("连接设备的 SSH 公钥").inputValue(), "ssh-ed25519 AAAAFixture local");
  failKey = false; await panel.getByRole("button", { name: "添加公钥", exact: true }).click(); await panel.locator(".tailscale-key").waitFor();
  await page.reload(); await open.click(); await panel.getByText("已连接", { exact: true }).waitFor();
  await panel.getByRole("button", { name: "从其他设备 SSH 到 Cage lite", exact: true }).click();
  await panel.locator(".tailscale-key").waitFor();
  await panel.getByRole("button", { name: "移除 SSH 公钥" }).click(); await panel.locator(".tailscale-key").waitFor({ state: "hidden" });
  checks.push("application proxy credential copied without rendering; SSH opt-in keyboard disclosure; failed key keeps input; saved key survives refresh and can be revoked");
  await page.getByRole("button", { name: "首页", exact: true }).click(); await panel.waitFor({ state: "hidden" });
  await open.click(); await panel.getByRole("button", { name: "断开连接", exact: true }).click();
  await page.getByRole("dialog", { name: "断开 Tailscale？", exact: true }).getByRole("button", { name: "取消", exact: true }).click(); assert.equal(tail.enabled, true);
  await panel.getByRole("button", { name: "断开连接", exact: true }).click();
  await page.getByRole("dialog", { name: "断开 Tailscale？", exact: true }).getByRole("button", { name: "断开连接", exact: true }).click();
  await panel.getByText("已断开", { exact: true }).waitFor(); assert.equal(await panel.locator("textarea").count(), 0);
  delayed = true; delete tail.auth_url;
  await panel.getByRole("button", { name: "连接并登录", exact: true }).click(); await panel.getByText("等待登录", { exact: true }).waitFor();
  tail.auth_url = "https://login.tailscale.com/a/delayed-login"; await panel.waitFor({ state: "hidden" });
  assert.ok(state.requests.some(r => r.path === "/browser/new" && r.body.url === tail.auth_url));
  tail.return_id = "fixture-return"; await panel.getByText("等待登录", { exact: true }).waitFor();
  assert.equal(await panel.getByText("已连接", { exact: true }).count(), 0);
  tail = { ...tail, auth_url: "", backend: "NeedsMachineAuth" }; await refresh(); await panel.getByText("等待管理员批准", { exact: true }).waitFor();
  assert.equal(await panel.getByRole("button", { name: "重新发起登录", exact: true }).count(), 0);
  checks.push("disconnect cancellation preserves network; confirmation clears device controls; delayed auth URL opens automatically; approval is distinct from login");
  tail = { ...connected, peers: [], forwards: [] }; await refresh(); await panel.getByText("私网已连接，还没有发现其他设备", { exact: true }).waitFor();
  fail = true; await refresh(); await panel.getByRole("alert").waitFor(); fail = false; await refresh(); await panel.getByRole("alert").waitFor({ state: "hidden" });
  tail = structuredClone(connected); await refresh();
  await page.setViewportSize({ width: 820, height: 600 });
  await page.screenshot({ animations: "disabled", path: fileURLToPath(new URL("compact.png", output)) });
  assert.ok(await panel.evaluate(node => node.scrollWidth <= node.clientWidth + 1));
  await page.setViewportSize({ width: 520, height: 700 });
  await open.click();
  await panel.getByRole("button", { name: "展开侧栏" }).waitFor();
  await panel.locator(".tailscale-peer").first().getByRole("button", { name: "使用设备", exact: true }).click();
  await page.screenshot({ animations: "disabled", path: fileURLToPath(new URL("narrow.png", output)) });
  assert.ok(await panel.evaluate(node => node.scrollWidth <= node.clientWidth + 1));
  assert.deepEqual(errors, []);
  checks.push("connected empty list guides adding device; API error refresh recovery; compact and narrow layouts have no horizontal overflow; no browser exceptions");
  await writeFile(new URL("result.json", output), JSON.stringify({ engine, checks, errors }, null, 2));
  console.log(JSON.stringify({ engine, checks, errors }, null, 2));
} finally { await browser.close(); }
