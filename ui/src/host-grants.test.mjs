import assert from "node:assert/strict";
import test from "node:test";
import { alwaysAsks, grantList, grantRevoke, grantScope, hostModeActive, hostModeAlways, pluginGrants } from "./host-grants.mjs";

const grants = [
  { key: "plugin:commands", kind: "host-mode", name: "commands", permissions: ["commands", "files"] },
  { key: "plugin:clock", kind: "plugin", name: "clock", permissions: ["network"] },
  { key: "plugin:screen", kind: "plugin", name: "screen", permissions: ["screen"], state: "stale" },
  { key: "remote-plugin:clock", kind: "remote-plugin", name: "clock", permissions: ["network"] },
  { key: "project:/p/app", kind: "project", name: "/p/app", permissions: ["commands"], state: "legacy" },
];

test("host mode is in effect only while the host tools and host mode are both on", () => {
  const commands = { name: "commands", built_in: true, enabled: true };
  assert.equal(hostModeActive({ enabled: true, plugins: [commands] }), true);
  assert.equal(hostModeActive({ enabled: false, plugins: [commands] }), false);
  assert.equal(hostModeActive({ enabled: true, plugins: [{ ...commands, enabled: false }] }), false);
  assert.equal(hostModeActive({ enabled: true, plugins: [{ name: "commands", enabled: true }] }), false);
  assert.equal(hostModeActive({ enabled: true, plugins: [] }), false);
  assert.equal(hostModeActive(null), false);
});

test("host mode is allowed for good only by a grant in force", () => {
  const commands = { name: "commands", built_in: true, enabled: true };
  assert.equal(hostModeAlways({ enabled: true, plugins: [commands], grants: [{ key: "plugin:commands", kind: "host-mode", name: "commands" }] }), true);
  assert.equal(hostModeAlways({ enabled: true, plugins: [commands], grants: [{ key: "plugin:clock", kind: "plugin", name: "clock" }] }), false);
  assert.equal(hostModeAlways({ enabled: true, plugins: [commands], grants: [{ key: "project:/p", kind: "project", name: "/p", state: "legacy" }] }), false);
  assert.equal(hostModeAlways({ enabled: true, plugins: [commands], grants: [] }), false);
  // A host from before the list of grants: its plugin says so.
  assert.equal(hostModeAlways({ enabled: true, plugins: [{ ...commands, always: true }] }), true);
  assert.equal(hostModeAlways({ enabled: true, plugins: [commands] }), false);
});

test("every operation is asked about only while nothing is allowed for good", () => {
  assert.equal(alwaysAsks({ plugins: [], grants: [] }), true);
  for (const grant of grants) assert.equal(alwaysAsks({ plugins: [], grants: [grant] }), false, grant.key);
  assert.equal(alwaysAsks({ plugins: [{ name: "clock", always: true }] }), false, "a host from before the list of grants");
  assert.equal(alwaysAsks({ plugins: [{ name: "clock" }] }), true);
  assert.equal(alwaysAsks(null), false, "the plugins are not read yet");
  // While a remote host is selected, this computer has a list of its own.
  const view = { plugins: [], grants: [] };
  assert.equal(alwaysAsks(view, { remote: true, client: { grants: [], error: "" } }), true);
  assert.equal(alwaysAsks(view, { remote: true, client: { grants: [grants[3]], error: "" } }), false);
  assert.equal(alwaysAsks(view, { remote: true, client: { grants: [], error: "HTTP 500" } }), false);
  assert.equal(alwaysAsks(view, { remote: true }), false);
});

test("the grants come from the host, or from an older host's plugin list", () => {
  assert.strictEqual(grantList({ grants }), grants);
  assert.deepEqual(grantList({ grants: [] }), []);
  assert.deepEqual(grantList({ plugins: [
    { name: "commands", built_in: true, always: true, always_projects: ["/p/old"], permissions: ["commands", "files"] },
    { name: "clock", always: false, permissions: ["network"] },
    { name: "notes", always: true },
  ] }), [
    { kind: "host-mode", name: "commands", permissions: ["commands", "files"] },
    { kind: "project", name: "/p/old", permissions: [], state: "legacy" },
    { kind: "plugin", name: "notes", permissions: [] },
  ]);
  assert.deepEqual(grantList(null), []);
});

test("a grant is taken back by its key, or the way an older host knows", () => {
  assert.deepEqual(grantRevoke(grants[3]), { revoke_grant: "remote-plugin:clock" });
  assert.deepEqual(grantRevoke({ kind: "project", name: "/p/old" }), { plugin: "commands", always: false, project: "/p/old" });
  assert.deepEqual(grantRevoke({ kind: "plugin", name: "notes" }), { plugin: "notes", always: false });
});

test("a plugin page shows the same grants as the plugin settings", () => {
  const hostMode = pluginGrants(grants, { name: "commands", built_in: true });
  assert.deepEqual(hostMode.own.map(grant => grant.key), ["plugin:commands", "project:/p/app"]);
  assert.equal(hostMode.inForce, true);
  const clock = pluginGrants(grants, { name: "clock" });
  assert.deepEqual(clock.own.map(grant => grant.key), ["plugin:clock", "remote-plugin:clock"]);
  assert.equal(clock.inForce, true);
  assert.equal(pluginGrants(grants, { name: "screen" }).inForce, false);
  assert.equal(pluginGrants(grants.slice(3), { name: "clock" }).inForce, false);
  assert.equal(pluginGrants([], { name: "commands", built_in: true }).inForce, false);
});

test("a grant's scope is what the backend allows", () => {
  assert.deepEqual(grantScope(grants[0]), { parts: ["这台电脑"], permissions: true });
  assert.deepEqual(grantScope(grants[0], "远程主机"), { parts: ["远程主机"], permissions: true });
  assert.deepEqual(grantScope(grants[1]), { parts: ["全部工具"], permissions: true });
  assert.deepEqual(grantScope(grants[2]), { parts: ["已失效", "权限有变"], permissions: false });
  assert.deepEqual(grantScope(grants[3]), { parts: ["远程主机调用", "全部工具"], permissions: true });
  assert.deepEqual(grantScope(grants[4]), { parts: ["已失效"], permissions: false });
  assert.deepEqual(grantScope({ kind: "plugin", name: "gone", state: "missing" }), { parts: ["已失效", "未安装"], permissions: false });
});
