import assert from "node:assert/strict";
import test from "node:test";
import { localRelays, nodeLinks, relayLabels, sameLocal } from "./ferry-relay.mjs";

const config = (id, client, name, more = {}) => ({ id, client, name, nodes: 3, current: false, refreshable: false, ...more });

test("this computer's proxy software: what can be imported, the one in use first", () => {
  const list = localRelays([
    config("old", "Clash", "config.yaml"),
    config("run", "Clash Verge Rev", "当前生效配置", { current: true }),
    config("b", "Clash Verge Rev", "机场 B", { refreshable: true }),
    config("a", "Clash Verge Rev", "机场 A", { current: true, refreshable: true }),
    config("fl", "FlClash", "当前生效配置", { current: true }),
    config("bad", "SakuraCat", "私有配置", { error: "私有格式" }),
    config("none", "Mihomo", "config.yaml", { nodes: 0 }),
    config("guide", "Vortex", "本机配置", { migration_guide: true }),
  ]);
  assert.deepEqual(list.map(({ id }) => id), ["a", "fl", "b", "old"]);
  assert.deepEqual(localRelays(null), []);
  // Without a profile that has a link, the running configuration stays.
  assert.deepEqual(localRelays([config("run", "Clash Verge Rev", "当前生效配置", { current: true }), config("b", "Clash Verge Rev", "机场 B", { refreshable: true })]).map(({ id }) => id), ["run", "b"]);
});

test("a configuration its software rewrote meanwhile is found by its file", () => {
  const picked = config("1", "Clash Party", "机场", { file: "f1" });
  const other = config("8", "Clash Party", "机场", { file: "f2" });
  assert.equal(sameLocal([other, config("2", "Clash Party", "改名", { file: "f1" })], picked).id, "2");
  assert.equal(sameLocal([other, { ...picked }], picked).id, "1");
  assert.equal(sameLocal([other], picked), null, "another one of the same name was taken");
  assert.equal(sameLocal([config("2", "Clash", "x")], config("1", "Clash", "x")), null);
});

test("each configuration has a name of its own in the field", () => {
  const tr = (text, ...args) => text.replace(/\{(\d)\}/g, (_, at) => args[at]);
  assert.deepEqual(relayLabels([config("a", "Clash", "config.yaml"), config("b", "Clash", "config.yaml"), config("c", "FlClash", "机场")], tr).map(({ label }) => label),
    ["Clash · config.yaml · 3 个节点", "Clash · config.yaml · 3 个节点 (2)", "FlClash · 机场 · 3 个节点"]);
});

test("node links are told from a subscription link", () => {
  assert.equal(nodeLinks(" ss://YQ@a.example:1#A "), "ss://YQ@a.example:1#A");
  assert.equal(nodeLinks("ss://YQ@a.example:1#香港 01 vmess://e30=\r\ntrojan://p@b.example:443"), "ss://YQ@a.example:1#香港 01\nvmess://e30=\ntrojan://p@b.example:443");
  for (const other of ["", null, "https://airport.example/sub", "HTTP://airport.example", "airport.example/sub", "Clash · 机场 · 3 个节点", "ss://"]) assert.equal(nodeLinks(other), "", String(other));
});
