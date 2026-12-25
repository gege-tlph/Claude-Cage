// A settings save that fails puts the fields back to the saved settings and
// closes the submit bar; 已改回 names what went back and 恢复刚才的修改
// brings the attempt back (settings.jsx revert). Left while its job runs and
// opened again, the page shows the draft it sent and 应用中 until the job
// ends. 开启分段传输并重试 on a failed save checks what the save tried and
// leaves it waiting in the bar. A stand-in for the backend; nothing here
// reaches a running Cage.
import assert from "node:assert/strict";
import { createWorkbench, openSettings } from "./workbench-fixture.mjs";

const waitUntil = async (page, check, what) => {
  for (let i = 0; i < 100 && !(await check()); i++) await page.waitForTimeout(50);
  assert.ok(await check(), what);
};

const SAVED = "https://cloudflare-dns.com/dns-query";
const TRIED = "tcp://223.5.5.5";
let hold = false;
let refuse = false;
let cutOff = false;
const probed = [];
const handshake = { level: "error", lead: "应用设置失败", reason: "代理链路在 TLS 握手阶段中断", next: "开启分段传输后重试", tools: ["split-retry", "diagnostics"] };
const { browser, page, state, errors } = await createWorkbench({
  beforeNavigate: async (page, fixture) => {
    Object.assign(fixture.status, { vm_running: false, ready: false });
    await page.route("**/api/settings", (route) => {
      if (route.request().method() !== "POST") return route.fallback();
      if (refuse) return route.fulfill({ status: 400, contentType: "text/plain; charset=utf-8", body: "DNS URL must be an HTTPS DNS-over-HTTPS endpoint" });
      if (!hold) return route.fallback();
      state.status.job = { id: "save-1", kind: "settings", running: true, message: "正在验证新出口，现有环境保持运行…" };
      return route.fulfill({ json: { id: "save-1" } });
    });
    await page.route("**/api/settings/probe", (route) => {
      const { dns_url, tls_client_hello_split } = route.request().postDataJSON();
      probed.push([dns_url, Boolean(tls_client_hello_split)]);
      if (cutOff) return route.fulfill({ status: 502, contentType: "text/plain; charset=utf-8", headers: { "X-Cage-Failure": Buffer.from(JSON.stringify({ ...handshake, lead: "检测出口失败" })).toString("base64url") }, body: "检测出口失败，原因是代理链路在 TLS 握手阶段中断。解决建议：开启分段传输后重试。" });
      return route.fulfill({ json: { ip: "203.0.113.9", country: "美国", country_code: "US", timezone: "Asia/Shanghai", checked_at: new Date().toISOString() } });
    });
  },
});
const bar = page.locator(".settings-submit");
const barOpen = () => bar.evaluate((element) => element.classList.contains("open"));
const field = () => page.getByLabel("加密 DNS", { exact: true });
const openNetworkDNS = async () => {
  await page.getByRole("navigation").getByRole("button", { name: "网络与代理", exact: true }).click();
  await page.evaluate(() => window.dispatchEvent(new CustomEvent("cage-settings-section", { detail: "dns" })));
  await field().waitFor();
};
try {
  await openSettings(page);
  await openNetworkDNS();
  await field().fill(TRIED);
  await waitUntil(page, barOpen, "the bar opens for the change");
  hold = true;
  await bar.getByRole("button", { name: "保存", exact: true }).click();
  await waitUntil(page, async () => (await bar.locator("button.primary").innerText()).includes("保存中"), "保存中 while the job runs");

  // ← while the job runs leaves at once; opened again, the page waits for
  // the same job with the draft it sent.
  // ← leaves at once once the polled status shows the page's job running.
  for (let i = 0; i < 60 && await page.locator(".settings-page").count(); i++) {
    await page.locator(".settings-page .back-to-workspace").click();
    await page.waitForTimeout(250);
  }
  await page.locator(".settings-page").waitFor({ state: "detached" });
  await openSettings(page);
  await openNetworkDNS();
  assert.equal(await field().inputValue(), TRIED, "the draft sent comes back with the page");
  await waitUntil(page, async () => (await barOpen()) && (await bar.locator("button.primary").innerText()).includes("保存中"), "保存中 again after coming back");
  assert.match(await bar.locator(".settings-submit-text").innerText(), /加密 DNS/);

  // The job fails: the field goes back, the bar closes, 已改回 says what.
  state.status.job = { id: "save-1", kind: "settings", running: false, message: "应用设置失败", error: "应用设置失败，原因是连不上本机代理核心。解决建议：重新应用节点。" };
  await waitUntil(page, async () => (await field().inputValue()) === SAVED, "the field back to the saved DNS");
  await waitUntil(page, async () => !(await barOpen()), "the bar closes after the failure");
  const reverted = page.locator(".settings-reverted");
  await reverted.waitFor();
  assert.equal((await reverted.innerText()).replace(/\s+/g, ""), "已改回：加密DNS");
  await page.getByText("连不上本机代理核心").first().waitFor();

  // 恢复刚才的修改: the attempt is back and waits in the bar again.
  await page.getByRole("button", { name: "恢复刚才的修改", exact: true }).click();
  assert.equal(await field().inputValue(), TRIED);
  await waitUntil(page, barOpen, "the bar opens again for the restored change");
  assert.equal(await reverted.count(), 0, "已改回 gone once restored");

  // A save the backend refuses at once goes back the same way.
  hold = false;
  refuse = true;
  await bar.getByRole("button", { name: "保存", exact: true }).click();
  await waitUntil(page, async () => (await field().inputValue()) === SAVED, "a refused save puts the field back");
  await waitUntil(page, async () => !(await barOpen()), "the bar closes after the refusal");
  await reverted.waitFor();
  // Editing again clears 已改回.
  await field().fill("https://dns.example/dns-query");
  assert.equal(await reverted.count(), 0, "已改回 gone after an edit");

  // The handshake was cut off: the failure's 开启分段传输并重试 checks with the
  // DNS the save tried, and both changes wait in the bar.
  refuse = false;
  hold = true;
  await bar.getByRole("button", { name: "保存", exact: true }).click();
  await waitUntil(page, async () => (await bar.locator("button.primary").innerText()).includes("保存中"), "保存中 for the third save");
  state.status.job = { id: "save-1", kind: "settings", running: false, message: "应用设置失败", error: "应用设置失败，原因是代理链路在 TLS 握手阶段中断。解决建议：开启分段传输后重试。", failure: handshake };
  await reverted.waitFor();
  assert.equal(await field().inputValue(), SAVED);
  await page.locator(".settings-content").getByRole("button", { name: "开启分段传输并重试", exact: true }).click();
  await waitUntil(page, () => probed.length === 1, "the check after 开启分段传输并重试");
  assert.deepEqual(probed, [["https://dns.example/dns-query", true]]);
  await waitUntil(page, barOpen, "the bar opens for what the save tried");
  assert.equal(await field().inputValue(), "https://dns.example/dns-query");
  assert.match(await bar.locator(".settings-submit-text").innerText(), /加密 DNS.*分段传输/);
  assert.equal(await reverted.count(), 0);

  // On a failed 检测出口, it checks again what that one checked: the settings
  // the failed save went back to.
  await bar.getByRole("button", { name: "保存", exact: true }).click();
  await waitUntil(page, async () => (await bar.locator("button.primary").innerText()).includes("保存中"), "保存中 for the fourth save");
  state.status.job = { ...state.status.job, running: false, message: "应用设置失败", error: "应用设置失败，原因是连不上本机代理核心。解决建议：重新应用节点。" };
  await reverted.waitFor();
  cutOff = true;
  // 检测出口 needs the environment running.
  Object.assign(state.status, { vm_running: true, ready: true });
  await page.getByRole("button", { name: "检测出口", exact: true }).click();
  const retry = page.locator(".settings-beside").getByRole("button", { name: "开启分段传输并重试", exact: true });
  await retry.click();
  await waitUntil(page, () => probed.length === 3, "the check after 开启分段传输并重试 on 检测出口");
  assert.deepEqual(probed.slice(1), [[SAVED, false], [SAVED, true]]);
  assert.deepEqual(errors, []);
  console.log("settings save revert: failed job and refused save put the fields back and close the bar, 已改回 and 恢复刚才的修改, 保存中 kept across leaving and coming back.");
} finally {
  await browser.close();
}
