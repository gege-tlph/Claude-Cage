// 设置 › 公司: only for a computer signed in to Ferry; the account, the exit,
// the computers with 注销, the report and 求助. An older Ferry has less of it,
// one that cannot be reached shows what was read last.
import assert from "node:assert/strict";
import { createWorkbench, openSettings } from "./workbench-fixture.mjs";

const at = Math.floor(Date.now() / 1000) - 600;
const full = { signed_in: true, stale: false, at, company: { user: "张三", department: "销售部", expire_at: 1893456000, quota: 107374182400, used: [1073741824, 5368709120], max_devices: 3, notice: { text: "周五 18:00 维护", at } },
  devices: [{ id: "d1", name: "ZHANG-PC", last_seen: at, online: true, this: true }, { id: "d2", name: "ZHANG-LAPTOP", last_seen: at - 86400 }],
  help: [{ id: "h1", at, note: "环境打不开", package: true, state: "done", reply: "已处理，请重启" }] };
let ferry = { signed_in: true, server: "https://ferry.example", user: "张三", source: "f", exits: [{ name: "JP 1", region: "JP" }], exit_ok: true, telemetry: true };
let company = full;
const sent = [];
const { browser, page, errors } = await createWorkbench({
  beforeNavigate: async (page, state) => {
    state.status.ready = state.status.vm_running = true;
    state.status.local_vm_storage = "C:\\CageData";
    await page.route("**/api/ferry**", async route => {
      const path = new URL(route.request().url()).pathname;
      if (route.request().method() === "POST") {
        sent.push([path.split("/api/")[1], route.request().postDataJSON()]);
        if (path.endsWith("/revoke")) company = { ...company, devices: company.devices.filter(device => device.id !== "d2") };
        return route.fulfill({ json: { ok: true, id: "h2" } });
      }
      if (path.endsWith("/company")) return route.fulfill({ json: company });
      if (path.endsWith("/telemetry")) return route.fulfill({ json: { on: true, domains: ["a.com"], accounts: [], titles: false, originals: true, unlisted: 0,
        events: [{ t: at, k: "refusal", id: "1", severe: true, app: "claude_code", email: "work@a.com", category: "cyber", original: "sent" }] } });
      return route.fulfill({ json: ferry });
    });
  },
});
const shot = async name => { if (process.env.CAGE_SHOT_DIR) await page.screenshot({ path: `${process.env.CAGE_SHOT_DIR}/${name}.png` }); };
page.setDefaultTimeout(8000);
const entry = page.locator(".settings-sidebar nav button").filter({ hasText: "公司" });
try {
  await openSettings(page);
  await entry.click();
  const body = page.locator(".ferry-company");
  await body.getByText("张三 · 销售部").waitFor();
  for (const text of ["周五 18:00 维护", "6.0 GB / 100 GB", "2030-01-01", "已处理 · 诊断包 · 回复：已处理，请重启"]) await body.getByText(text).waitFor();
  const devices = body.getByRole("region", { name: "我的电脑" });
  assert.match(await devices.locator("h4").textContent(), /2 \/ 3/);
  assert.equal(await devices.locator("li").filter({ hasText: "ZHANG-PC" }).getByRole("button").count(), 0, "this computer offers 注销");
  await shot("company");
  await devices.getByRole("button", { name: "注销" }).click();
  await page.getByRole("dialog").getByText("那台电脑会退出 Ferry，公司出口随之停用。").waitFor();
  await page.getByRole("dialog").getByRole("button", { name: "注销" }).click();
  await page.waitForFunction(() => !document.querySelector(".ferry-company").textContent.includes("ZHANG-LAPTOP"));
  assert.deepEqual(sent.pop(), ["ferry/company/revoke", { id: "d2" }]);

  const help = body.getByRole("region", { name: "求助" });
  await help.getByRole("textbox", { name: "说明" }).fill("登录不了");
  await help.getByRole("button", { name: "提交" }).click();
  await help.getByText("已提交").waitFor();
  assert.deepEqual(sent.pop(), ["ferry/company/help", { note: "登录不了", package: true }]);
  await help.getByRole("checkbox").uncheck();
  assert.equal(await help.getByRole("button", { name: "提交" }).isDisabled(), true, "nothing to send");
  await shot("company-help");

  await body.getByRole("button", { name: "查看记录" }).click();
  const report = page.getByRole("dialog");
  await report.getByText("已上传原文").waitFor();
  await report.getByText("仅被严重拦截的那一次提问和回答 · 加密").waitFor();
  await page.waitForTimeout(400);
  await shot("company-report");
  await report.getByRole("button", { name: "关闭" }).last().click();

  // An older Ferry has none of it.
  company = { signed_in: true, stale: false, at, company: null, devices: null, help: null };
  await body.getByRole("button", { name: "刷新" }).click();
  await help.getByRole("button", { name: "导出诊断包" }).waitFor();
  assert.equal(await devices.count(), 0);
  assert.equal(await body.getByText("本月流量").count(), 0);
  // Out of reach: what was read last, and when.
  company = { ...full, stale: true };
  await body.getByRole("button", { name: "刷新" }).click();
  await body.getByText(/无法连接 Ferry · 更新于/).waitFor();
  await body.getByText("张三 · 销售部").waitFor();
  await shot("company-offline");

  // Not signed in: no entry.
  ferry = { signed_in: false };
  await page.locator(".settings-sidebar nav button").filter({ hasText: "外观" }).click();
  await entry.waitFor({ state: "detached" });
  assert.deepEqual(errors, []);
  console.log("ferry company: account, exit, computers, report and help; less with an older Ferry, the last content out of reach, no entry signed out");
} finally {
  await browser.close();
}
