import assert from "node:assert/strict";
import fs from "node:fs/promises";
import { fileURLToPath } from "node:url";
import { createWorkbench } from "./workbench-fixture.mjs";

// SMOKE_LANG=en runs it in English.
const lang = process.env.SMOKE_LANG || "zh-CN";
const text = lang === "en" ? {
  settings: "Settings", sections: "Settings sections", remote: "Remote connection",
  paired: "Paired devices", phone: "Paired phone", awake: "Keeping host awake",
  sleepOff: "Host sleep prevention isn't active: ", noModel: "Model unknown. Update Cage lite on your phone and reconnect.",
  remove: "Remove", removeTitle: "Remove the paired phone?",
  removeBody: (model) => `After removing ${model}, this phone must scan again to access the workbench.`,
  removePhone: "Remove phone", cancel: "Cancel", unpaired: "Connect to Cage lite with your phone",
  pairNew: "Pair new device", relayTitle: "Connect to the Cage official relay?", connect: "Connect to relay",
} : {
  settings: "设置", sections: "设置分组", remote: "远程连接",
  paired: "已配对设备", phone: "已配对手机", awake: "主机保持唤醒中",
  sleepOff: "主机防休眠未生效：", noModel: "型号待获取，请更新手机端 Cage lite 后重新连接。",
  remove: "移除", removeTitle: "移除配对手机？",
  removeBody: (model) => `移除 ${model} 后，这部手机需要重新扫码才能访问工作台。`,
  removePhone: "移除手机", cancel: "取消", unpaired: "用手机连接 Cage lite",
  pairNew: "配对新设备", relayTitle: "连接 Cage 官方中继？", connect: "连接中继",
};
const escape = (value) => value.replace(/[.*+?^${}()|[\]\\]/g, "\\$&");

const output = fileURLToPath(new URL("../../docs/test-reports/2026-11-07-paired-phone-model/", import.meta.url));
await fs.mkdir(output, { recursive: true });
let paired = true, device = null, rejectRemove = false, removals = 0, posts = 0;
const official = "43.142.88.90";
let power = {active:true};
let holdNextStatus = false, releaseStatus;
let signalStatus, signalDelivered;
const statusHeld = new Promise(resolve => { signalStatus = resolve; });
const statusDelivered = new Promise(resolve => { signalDelivered = resolve; });
const { browser, page, errors } = await createWorkbench({
  beforeNavigate: async page => {
   if (lang !== "zh-CN") await page.route("**/api/client/language", route => route.fulfill({ json: { language: lang, active: lang, system: lang } }));
   await page.route("**/api/mobile-pair", async route => {
    if (route.request().method() === "POST") posts++;
    if (route.request().method() === "GET" && holdNextStatus) {
      holdNextStatus = false;
      const snapshot = { paired, status: "", device, official_relay: official };
      await new Promise(resolve => { releaseStatus = resolve; signalStatus(); });
      await route.fulfill({ json: snapshot });
      signalDelivered();
      return;
    }
    if (route.request().method() === "DELETE") {
      if (rejectRemove) return route.fulfill({ status: 500, contentType:"text/plain; charset=utf-8", body: "移除失败，请重试" });
      paired = false; device = null; removals++;
    }
    return route.fulfill({ json: { paired, status: "", device, keep_awake:power, official_relay: official } });
   });
  },
});
const pairedHeading = () => page.getByRole("heading", { name: new RegExp(`^${escape(text.paired)}\\s*1/8$`) });
const phone = () => page.getByLabel(text.phone, { exact: true });
async function open() {
  await page.getByRole("button", { name: text.settings, exact: true }).click();
  await page.getByRole("navigation", { name: text.sections }).getByRole("button", { name: text.remote, exact: true }).click();
  await pairedHeading().waitFor();
}
// The 移除 button on the phone's row (one paired phone here).
async function confirmRemoval() {
  await page.locator(".remote-pair-item").getByRole("button", { name: text.remove, exact: true }).click();
  await page.getByRole("heading", { name: text.removeTitle, exact: true }).waitFor();
}
try {
  await open();
  await page.getByText(text.awake, { exact: true }).waitFor();
  power = {active:false,error:"测试：系统未允许防休眠"};
  await page.getByRole("alert").filter({hasText:`${text.sleepOff}测试：系统未允许防休眠`}).waitFor();
  power = {active:true};
  await page.getByRole("alert").filter({hasText:text.sleepOff.trim()}).waitFor({state:"hidden"});
  await page.getByText(text.noModel, { exact: true }).waitFor();
  device = { platform: "android", model: "Google Pixel 9 Pro" };
  await phone().getByText(device.model, { exact: true }).waitFor();
  assert.equal(await phone().innerText(), "Google Pixel 9 Pro\nAndroid");
  if (lang === "zh-CN") await page.screenshot({ path: output + "android-model.png", fullPage: true });
  // 配对新设备 asks before reaching the official relay; 取消 sends nothing.
  await page.getByRole("button", { name: text.pairNew, exact: true }).click();
  await page.getByRole("heading", { name: text.relayTitle, exact: true }).waitFor();
  await page.getByRole("button", { name: text.connect, exact: true }).waitFor();
  await page.getByRole("button", { name: text.cancel, exact: true }).click();
  await page.getByRole("heading", { name: text.relayTitle, exact: true }).waitFor({ state: "hidden" });
  assert.equal(posts, 0);
  await page.reload(); await open();
  await phone().getByText(device.model, { exact: true }).waitFor();
  await confirmRemoval();
  await page.getByText(text.removeBody("Google Pixel 9 Pro"), { exact: true }).waitFor();
  await page.getByRole("button", { name: text.cancel, exact: true }).click();
  assert.equal(removals, 0);

  device = { platform: "ios", model: "iPhone 16 Pro" };
  await phone().getByText(device.model, { exact: true }).waitFor();
  await phone().getByText("iOS", { exact: true }).waitFor();
  if (lang === "zh-CN") await page.screenshot({ path: output + "iphone-model.png", fullPage: true });
  rejectRemove = true;
  await confirmRemoval();
  await page.getByRole("button", { name: text.removePhone, exact: true }).click();
  await page.getByRole("status").filter({ hasText: "移除失败，请重试" }).waitFor();
  await phone().getByText(device.model, { exact: true }).waitFor();
  rejectRemove = false;
  holdNextStatus = true;
  await statusHeld;
  await confirmRemoval();
  await page.getByRole("button", { name: text.removePhone, exact: true }).click();
  await page.getByRole("heading", { name: text.unpaired, exact: true }).waitFor();
  releaseStatus();
  await statusDelivered;
  await page.getByRole("heading", { name: text.unpaired, exact: true }).waitFor();
  assert.equal(await phone().count(), 0);
  assert.equal(removals, 1);
  assert.deepEqual(errors, []);
  console.log(`[${lang}] Paired phone model: legacy fallback, live Android/iOS metadata, relay ask on 配对新设备, reload, cancel, failed removal, successful removal and stale polling response passed.`);
} finally { await browser.close(); }
