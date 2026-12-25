import assert from "node:assert/strict";
import test from "node:test";
import { doneAfterAll } from "./tailscale-action.mjs";

const stopped = { installed: true, enabled: false, backend: "Stopped", keys: ["ssh-ed25519 A a"], forwards: [] };
const running = { ...stopped, enabled: true, backend: "Running" };
const key = { key: "ssh-ed25519 B b" }, service = { host: "100.88.2.4", port: 8080 };

test("a state shows that an action was done although it was not answered", () => {
  for (const [action, body, before, after, notYet] of [
    ["connect", {}, stopped, running, { ...stopped, enabled: true, backend: "Starting" }],
    ["connect", {}, stopped, { ...stopped, enabled: true, backend: "NeedsMachineAuth" }, { ...stopped, enabled: true, backend: "NeedsLogin" }],
    ["connect", {}, stopped, { ...stopped, enabled: true, backend: "NeedsLogin", auth_url: "https://login.tailscale.com/a/1" }, stopped],
    ["disconnect", {}, running, stopped, running],
    ["logout", {}, running, stopped, running],
    // Saved here, and the plugin still at the old server.
    ["control-server", { control_url: "https://head.example" }, running, { ...stopped, control_url: "https://head.example" }, { ...running, control_url: "https://head.example" }],
    ["control-server", { control_url: "" }, { ...stopped, control_url: "https://head.example" }, stopped, { ...stopped, control_url: "https://head.example" }],
    ["add-key", key, running, { ...running, keys: [...running.keys, key.key] }, running],
    ["remove-key", { key: running.keys[0] }, running, { ...running, keys: [] }, running],
    ["open-service", service, running, { ...running, forwards: [{ ...service, address: "127.0.0.1:3" }] }, { ...running, forwards: [{ ...service, port: 81 }] }],
    ["acknowledge-rename", {}, { ...running, renamed_from: "old" }, running, { ...running, renamed_from: "old" }],
    ["install", {}, { ...stopped, installed: false }, stopped, { ...stopped, installed: false }],
  ]) {
    const done = doneAfterAll(action, body, before);
    assert.equal(done(notYet), false, `${action}: not yet`);
    assert.equal(done(before), false, `${action}: the same state`);
    assert.equal(done(after), true, `${action}: done`);
  }
});

test("a state that showed it before says nothing", () => {
  const waiting = { ...running, backend: "NeedsLogin", auth_url: "https://login.tailscale.com/a/1" };
  const again = doneAfterAll("login", {}, waiting);
  assert.equal(again(waiting), false, "the sign-in address of before");
  assert.equal(again({ ...waiting, auth_url: "https://login.tailscale.com/a/2" }), true);
  assert.equal(doneAfterAll("open-service", service, { ...running, forwards: [service] })({ ...running, forwards: [service] }), false);
  assert.equal(doneAfterAll("open-page", {}, running)(running), false, "nothing in a state tells of it");
});

test("before any state was read, a state that shows it is enough", () => {
  assert.equal(doneAfterAll("control-server", { control_url: "https://head.example" }, null)({ ...stopped, control_url: "https://head.example" }), true);
  assert.equal(doneAfterAll("control-server", { control_url: "https://head.example" }, null)(stopped), false);
});
