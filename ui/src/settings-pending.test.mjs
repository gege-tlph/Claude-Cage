import test from "node:test";
import assert from "node:assert/strict";
import { followSaved, pendingSummary, resourceOutOfRange, resourceRanges, resourceRestart, restartTimeChanges, settingChanged, settingsChanged } from "./settings-pending.mjs";

test("the submit bar names what is pending", () => {
  const current = { dns_url: "https://1.1.1.1/dns-query", timezone: "Asia/Tokyo", auto_timezone: false, keyboard: "mac" };
  assert.equal(pendingSummary({ ...current }, current, null), "");
  assert.equal(pendingSummary({ ...current, dns_url: "https://dns.example/dns-query" }, current, null), "加密 DNS");
  assert.equal(pendingSummary({ ...current, timezone: "Europe/Paris" }, current, { summary: "出口 日本 01" }), "出口 日本 01 · 时区 Europe/Paris");
  assert.equal(pendingSummary({ ...current, dns_url: "x", timezone: "Europe/Paris", keyboard: "windows", clock_12_hour: true }, current, { summary: "出口 日本 01" }),
    "出口 日本 01 · 加密 DNS · 时区 Europe/Paris · 等 2 项");
});

test("settings the backend changed reach the draft unless the user changed them", () => {
  const unbound = { mode: "dynamic", scope: "country" };
  const bound = { mode: "dynamic", scope: "country", country_code: "PH" };
  const saved = { exit_policy: unbound, timezone: "Asia/Tokyo", dns_url: "https://1.1.1.1/dns-query" };
  // The start bound the new node's rule and moved the zone: nothing is pending.
  const backend = { ...saved, exit_policy: bound, timezone: "Asia/Manila" };
  const draft = { ...saved };
  const followed = followSaved(draft, saved, backend);
  assert.deepEqual(followed, backend);
  assert.equal(pendingSummary(followed, backend, null), "");
  // An edit stays the user's, and stays pending.
  const edited = { ...saved, exit_policy: { mode: "dynamic", scope: "any" }, dns_url: "https://dns.example/dns-query" };
  const kept = followSaved(edited, saved, backend);
  assert.deepEqual(kept.exit_policy, { mode: "dynamic", scope: "any" });
  assert.equal(kept.dns_url, "https://dns.example/dns-query");
  assert.equal(kept.timezone, "Asia/Manila");
  // Spellings of the same rule are not a change; nothing new, the same draft.
  assert.equal(followSaved(draft, saved, { ...saved, exit_policy: { mode: "dynamic", scope: "country", country_code: "" } }), draft);
  assert.equal(followSaved(draft, saved, saved), draft);
  // A setting the backend added appears in the draft.
  assert.equal(followSaved(draft, saved, { ...saved, auto_timezone: true }).auto_timezone, true);
});

test("an emptied line in a list is not a change", () => {
  const current = { dns_url: "https://1.1.1.1/dns-query", dns_fallback_urls: [], dns_bootstrap_urls: ["https://223.5.5.5/dns-query"] };
  // Clearing the field leaves [""]; the backend saves [] (cage.cleanList).
  for (const draft of [
    { ...current, dns_fallback_urls: [""] },
    { ...current, dns_fallback_urls: ["", "  "] },
    { ...current, dns_bootstrap_urls: ["https://223.5.5.5/dns-query", ""] },
    { ...current, dns_bootstrap_urls: [" https://223.5.5.5/dns-query "] },
  ]) {
    assert.equal(pendingSummary(draft, current, null), "");
    assert.equal(settingsChanged(draft, current), false);
  }
  // A list the backend left out is the empty list.
  assert.equal(settingChanged("dns_fallback_urls", { dns_fallback_urls: [""] }, {}), false);
  // A real entry still is a change.
  const added = { ...current, dns_fallback_urls: ["https://9.9.9.9/dns-query", ""] };
  assert.equal(pendingSummary(added, current, null), "备用加密 DNS");
  assert.equal(settingsChanged(added, current), true);
  assert.equal(settingsChanged({ ...current, dns_bootstrap_urls: [] }, current), true);
  // 网页主页 is saved from the browser's settings, not this bar.
  assert.equal(settingsChanged({ ...current, browser_home_url: "https://example.com/" }, current), false);
  // 本机 Claude 退出后关闭标签 is saved from the sidebar's terminals menu.
  assert.equal(settingsChanged({ ...current, auto_dismiss_host_terminals: true }, current), false);
  assert.equal(settingsChanged(current, { ...current, auto_dismiss_host_terminals: true }), false);
});

test("pendingSummary names changes held elsewhere on the page", () => {
  const current = { timezone: "Asia/Shanghai" };
  assert.equal(pendingSummary({ ...current }, current, null, undefined, ["内存上限", "CPU 上限"]), "内存上限 · CPU 上限");
  assert.equal(pendingSummary({ ...current, timezone: "Europe/Paris" }, current, { summary: "出口 日本 01" }, undefined, ["内存上限", "CPU 上限"]),
    "出口 日本 01 · 内存上限 · CPU 上限 · 等 1 项");
});

test("an empty string the backend leaves out is not a change", () => {
  // 出口网卡 back to 自动: the draft keeps "", the saved settings omit the key.
  assert.equal(settingChanged("outbound_interface", { outbound_interface: "" }, {}), false);
  assert.equal(settingsChanged({ dns_url: "x", outbound_interface: "" }, { dns_url: "x" }), false);
  assert.equal(settingChanged("outbound_interface", { outbound_interface: "" }, { outbound_interface: "eth0" }), true);
  assert.equal(settingChanged("outbound_interface", { outbound_interface: "eth0" }, {}), true);
  assert.equal(pendingSummary({ outbound_interface: "" }, {}, null), "");
});

test("a switch the backend leaves out while off is not a change when off", () => {
  // GPU 加速 turned off and applied: the draft keeps false, the saved settings omit the key.
  assert.equal(settingChanged("gpu_display", { gpu_display: false }, {}), false);
  assert.equal(settingsChanged({ gpu_display: false }, {}), false);
  assert.equal(settingChanged("gpu_display", {}, { gpu_display: false }), false);
  assert.equal(settingChanged("gpu_display", { gpu_display: true }, {}), true);
  assert.equal(settingChanged("gpu_display", { gpu_display: false }, { gpu_display: true }), true);
  assert.equal(settingChanged("gpu_display", { gpu_display: true }, { gpu_display: true }), false);
  // Other switches are always sent: a missing one is not taken for off.
  assert.equal(settingChanged("balanced_display", { balanced_display: false }, {}), true);
});

test("a restart-time setting set back to what the environment runs with needs no restart", () => {
  const current = { balanced_display: true, project_file_cache: false };
  // Saved on, not used yet: the environment runs with it off.
  assert.deepEqual(restartTimeChanges({ ...current, balanced_display: false }, current, ["balanced_display"]), []);
  assert.deepEqual(restartTimeChanges({ ...current, balanced_display: false }, current, []), ["balanced_display"]);
  assert.deepEqual(restartTimeChanges({ ...current, project_file_cache: true }, current, ["balanced_display"]), ["project_file_cache"]);
  assert.deepEqual(restartTimeChanges(current, current, ["balanced_display"]), []);
});

test("a resource draft needs a restart only where it differs from what the environment started with", () => {
  const GiB = 1073741824;
  const data = { configured_memory_bytes: 8 * GiB, configured_cpus: 4, configured_disk_bytes: 24 * GiB, preallocate_available: true, preallocate: true, observation: { preallocated: false } };
  const draft = { automatic: false, memory_gib: 8, cpus: 4, disk_gib: 24 };
  assert.equal(resourceRestart(draft, data, false), false);
  assert.equal(resourceRestart({ ...draft, memory_gib: 12 }, data, false), true);
  assert.equal(resourceRestart({ ...draft, cpus: 2 }, data, false), true);
  assert.equal(resourceRestart({ ...draft, disk_gib: 40 }, data, false), true);
  // Saved on, but it started without: on needs a restart, off does not.
  assert.equal(resourceRestart(draft, data, true), true);
  assert.equal(resourceRestart(draft, { ...data, observation: null }, true), false);
  // Automatic leaves the disk as it is.
  assert.equal(resourceRestart({ ...draft, automatic: true, disk_gib: 30 }, data, false), false);
  assert.equal(resourceRestart(draft, { ...data, preallocate_available: false }, true), false);
});

test("a resource draft is out of range when a field is empty, not whole or outside what the help text names", () => {
  const data = { min_cpus: 1, max_cpus: 8, min_memory_gib: 2, max_memory_gib: 16, min_preallocated_gib: 4, min_disk_gib: 24, max_disk_gib: 200 };
  const draft = { automatic: false, cpus: 4, memory_gib: 8, disk_gib: 40 };
  assert.deepEqual(resourceRanges(data, false), { cpus: [1, 8], memory_gib: [2, 16], disk_gib: [24, 200] });
  assert.deepEqual(resourceOutOfRange(draft, data, false), []);
  assert.deepEqual(resourceOutOfRange({ ...draft, cpus: 9 }, data, false), ["cpus"]);
  assert.deepEqual(resourceOutOfRange({ ...draft, memory_gib: "" }, data, false), ["memory_gib"]);
  assert.deepEqual(resourceOutOfRange({ ...draft, memory_gib: 2.5 }, data, false), ["memory_gib"]);
  assert.deepEqual(resourceOutOfRange({ ...draft, disk_gib: 16 }, data, false), ["disk_gib"]);
  assert.deepEqual(resourceOutOfRange({ ...draft, disk_gib: null }, data, false), ["disk_gib"]);
  // 启动时分配全部内存 raises the least memory.
  assert.deepEqual(resourceOutOfRange({ ...draft, memory_gib: 3 }, data, true), ["memory_gib"]);
  // No upper bound from the backend: none here either; the disk has its defaults.
  assert.deepEqual(resourceOutOfRange({ ...draft, cpus: 64, disk_gib: 256 }, { min_memory_gib: 2, max_memory_gib: 16 }, false), []);
  assert.deepEqual(resourceOutOfRange({ ...draft, disk_gib: 257 }, { min_memory_gib: 2, max_memory_gib: 16 }, false), ["disk_gib"]);
});

test("GPU display on turns balanced display off; off brings back the saved choice", async () => {
  const { withGpuDisplay } = await import("./settings-pending.mjs");
  const saved = { balanced_display: true, gpu_display: false, other: 1 };
  const on = withGpuDisplay(saved, saved, true);
  assert.deepEqual(on, { balanced_display: false, gpu_display: true, other: 1 });
  assert.deepEqual(withGpuDisplay(on, saved, false), saved);
  // Saved with GPU display on: balanced display was off there, and stays off.
  const gpuSaved = { balanced_display: false, gpu_display: true };
  assert.deepEqual(withGpuDisplay(gpuSaved, gpuSaved, false), { balanced_display: false, gpu_display: false });
  // A profile from before the two excluded each other.
  assert.equal(withGpuDisplay({}, { balanced_display: true, gpu_display: true }, false).balanced_display, false);
});


test("GPU display shows on only where the host can give it", async () => {
  const { gpuDisplayOn } = await import("./settings-pending.mjs");
  assert.equal(gpuDisplayOn({ gpu_display: true }, { gpu_display_host: "ready" }), true);
  assert.equal(gpuDisplayOn({ gpu_display: false }, { gpu_display_host: "ready" }), false);
  assert.equal(gpuDisplayOn({ gpu_display: true }, { gpu_display_host: "unavailable" }), false);
  assert.equal(gpuDisplayOn({ gpu_display: true }, {}), false);
});
