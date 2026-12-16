import assert from "node:assert/strict";
import test from "node:test";
import { editableSourceNodes, isSourceFormDirty, nodeEditChanges, nodeEditOf } from "./proxy-source-form.mjs";

const emptyForm = { name: "", url: "", content: "", interval_hours: 24, host_download: false };
const emptyManual = { name: "", type: "socks5", server: "", port: "1080", username: "", password: "", sshAuth: "password", privateKey: "", passphrase: "", hostKey: "" };
const source = { id: "s1", name: "机场", interval_hours: 12, nodes: [{ id: "n1", server: "203.0.113.1", port: 443 }] };

test("an untouched add or edit form does not block setup", () => {
  assert.equal(isSourceFormDirty(null, "url", emptyManual), false);
  for (const mode of ["url", "file", "manual"]) {
    assert.equal(isSourceFormDirty({ ...emptyForm }, mode, emptyManual), false, mode);
  }
  const edit = { ...emptyForm, id: "s1", name: "机场", interval_hours: 12 };
  assert.equal(isSourceFormDirty(edit, "url", emptyManual, [source], { id: "n1", server: "203.0.113.1", port: "443" }), false);
});

test("typed values, a changed edit or an unknown source block setup", () => {
  assert.equal(isSourceFormDirty({ ...emptyForm, url: "https://example.com/sub" }, "url", emptyManual), true);
  assert.equal(isSourceFormDirty({ ...emptyForm, interval_hours: 6 }, "url", emptyManual), true);
  // host_download is set by the 「通过主机网络更新」 tool, not typed.
  assert.equal(isSourceFormDirty({ ...emptyForm, host_download: true }, "url", emptyManual), false);
  assert.equal(isSourceFormDirty({ ...emptyForm, content: "proxies: []" }, "file", emptyManual), true);
  assert.equal(isSourceFormDirty({ ...emptyForm }, "manual", { ...emptyManual, server: "198.51.100.2" }), true);
  assert.equal(isSourceFormDirty({ ...emptyForm }, "manual", { ...emptyManual, type: "ssh", port: "22" }), true);
  assert.equal(isSourceFormDirty({ ...emptyForm, name: "新来源" }, "url", emptyManual), true);
  const edit = { ...emptyForm, id: "s1", name: "机场", interval_hours: 12 };
  assert.equal(isSourceFormDirty({ ...edit, name: "改名" }, "url", emptyManual, [source]), true);
  assert.equal(isSourceFormDirty({ ...edit, content: "proxies: []" }, "url", emptyManual, [source]), true);
  assert.equal(isSourceFormDirty(edit, "url", emptyManual, [source], { id: "n1", server: "203.0.113.9", port: "443" }), true);
  assert.equal(isSourceFormDirty(edit, "url", emptyManual, []), true);
});

const reality = { id: "r1", name: "东京 REALITY", server: "203.0.113.10", port: 443, reality_mlkem: "source" };
const wireguard = { id: "w1", name: "WG", multiple_endpoints: true };

test("the node editor lists addressable nodes of a local source and only REALITY nodes of a subscription", () => {
  const local = { id: "s1", nodes: [source.nodes[0], reality, wireguard] };
  assert.deepEqual(editableSourceNodes(local).map((node) => node.id), ["n1", "r1"]);
  assert.deepEqual(editableSourceNodes({ ...local, remote: true }).map((node) => node.id), ["r1"]);
  assert.deepEqual(editableSourceNodes(undefined), []);
  assert.deepEqual(nodeEditOf(reality), { id: "r1", server: "203.0.113.10", port: "443", exchange: "source" });
});

test("saving the node editor sends only what changed", () => {
  const local = { id: "s1", nodes: [source.nodes[0], reality] };
  assert.deepEqual(nodeEditChanges(local, nodeEditOf(reality)), { changed: false, valid: true, input: { id: "s1", node_id: "r1" } });
  assert.deepEqual(nodeEditChanges(local, { ...nodeEditOf(reality), exchange: "on" }).input, { id: "s1", node_id: "r1", reality_mlkem: "on" });
  assert.deepEqual(nodeEditChanges(local, { ...nodeEditOf(reality), server: " 198.51.100.7 " }).input,
    { id: "s1", node_id: "r1", server: "198.51.100.7", server_port: 443 });
  assert.equal(nodeEditChanges(local, { ...nodeEditOf(reality), port: "70000" }).valid, false);
  assert.equal(nodeEditChanges(local, { ...nodeEditOf(reality), server: " " }).valid, false);
  // A plain node has no key exchange choice.
  assert.equal(nodeEditChanges(local, { ...nodeEditOf(source.nodes[0]), exchange: "on" }).changed, false);
  // A subscription keeps its addresses; only the choice is sent.
  const remote = { ...local, remote: true };
  const typed = { ...nodeEditOf(reality), server: "198.51.100.7", exchange: "off" };
  assert.deepEqual(nodeEditChanges(remote, typed).input, { id: "s1", node_id: "r1", reality_mlkem: "off" });
  const edit = { ...emptyForm, id: "s1", name: "", interval_hours: 0, remote: true };
  assert.equal(isSourceFormDirty(edit, "url", emptyManual, [{ ...remote, name: "", interval_hours: 0 }], typed), true);
  assert.equal(isSourceFormDirty(edit, "url", emptyManual, [{ ...remote, name: "", interval_hours: 0 }], nodeEditOf(reality)), false);
});
