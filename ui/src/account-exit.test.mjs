import assert from "node:assert/strict";
import test from "node:test";
import { DRAFT_CLOSE_RECOVERY, changeAccountRoute, ferryNode, nodeName, startLoginOnRoute, undoAccountDraft, viaChoices, viaForExit, viaUsable } from "./account-exit.mjs";

const sources = [
  { id: "airport", name: "iKuuu", nodes: [{ id: "hk", name: "香港 01" }, { id: "old", name: "台湾", blocked_reason: "legacy" }] },
  { id: "own", name: "自建", nodes: [{ id: "vps", name: "VPS 日本" }] },
  { id: "ferry", name: "Ferry", ferry: true, nodes: [{ id: "us", name: "洛杉矶" }] },
];

test("Ferry exits are known by their source", () => {
  assert.equal(ferryNode(sources, "us"), true);
  assert.equal(ferryNode(sources, "vps"), false);
  assert.equal(ferryNode(sources, ""), false);
});

test("a 前置 is any node but the exit itself, Ferry's and blocked ones", () => {
  const choices = viaChoices(sources, "vps");
  assert.deepEqual(choices.map((s) => s.id), ["airport"]);
  assert.deepEqual(choices[0].nodes.map((n) => n.id), ["hk"]);
  assert.deepEqual(viaChoices(sources, "hk").map((s) => s.id), ["own"]);
});

test("the draft keeps its 前置 when the exit changes, and asks again when it cannot", () => {
  assert.equal(viaForExit(sources, "vps", "hk"), "hk");
  assert.equal(viaForExit(sources, "hk", "hk"), ""); // the exit itself
  assert.equal(viaForExit(sources, "vps", "old"), ""); // blocked since
  assert.equal(viaForExit(sources, "vps", "gone"), "");
  assert.equal(viaForExit(sources, "us", "hk"), null); // Ferry's
  assert.equal(viaForExit(sources, "", "hk"), null); // the environment's
  assert.equal(viaForExit(sources, "vps", null), null); // off
  assert.equal(viaUsable(sources, "vps", "hk"), true);
  assert.equal(viaUsable(sources, "vps", "old"), false);
  assert.equal(viaUsable(sources, "vps", ""), false);
});

const asks = () => Object.assign(new Error("confirm"), { recovery: "account-route-confirm" });

test("a route that restarts the core is sent again only after the user agreed, then waited for", async () => {
  const sent = [];
  const waited = [];
  const flow = (agree, result = { apply_job: "job-1" }, job = {}) => ({
    send: async (input) => { sent.push(input); if (!input.confirm_apply) throw asks(); return result; },
    confirm: async () => agree,
    waitJob: async (id) => { waited.push(id); return job; },
  });
  assert.equal(await changeAccountRoute(flow(false), { id: "a" }), false);
  assert.deepEqual(sent, [{ id: "a" }]);
  assert.deepEqual(waited, []);
  assert.equal(await changeAccountRoute(flow(true), { id: "a" }), true);
  assert.deepEqual(sent.slice(1), [{ id: "a" }, { id: "a", confirm_apply: true }]);
  assert.deepEqual(waited, ["job-1"]);
  // Nothing to apply: no question, no wait.
  let asked = 0;
  assert.equal(await changeAccountRoute({ send: async () => ({}), confirm: async () => { asked += 1; return true; }, waitJob: async () => assert.fail("waited") }, {}), true);
  assert.equal(asked, 0);
  // A failed job and any other refusal are failures.
  await assert.rejects(changeAccountRoute(flow(true, { apply_job: "job-2" }, { error: "应用失败" }), {}), /应用失败/);
  await assert.rejects(changeAccountRoute({ send: async () => { throw new Error("请先关闭该账号的终端"); }, confirm: async () => assert.fail("asked") }, {}), /请先关闭/);
});

// An account whose Desktop runs, with its browser or without:
// the one question names the closing windows, and the
// reply agrees to what it named, nothing more.
test("a route that closes the account's windows is agreed to as asked", async () => {
  for (const [recovery, consent] of [
    ["account-route-confirm-close", { confirm_close: true }],
    ["account-route-confirm-restart-close", { confirm_apply: true, confirm_close: true }],
    ["account-route-confirm-close-desktop", { confirm_close: true }],
    ["account-route-confirm-restart-close-desktop", { confirm_apply: true, confirm_close: true }],
    // The restored default Desktop closes too (review S4).
    ["account-route-confirm-close-default", { confirm_close: true }],
    ["account-route-confirm-restart-close-default", { confirm_apply: true, confirm_close: true }],
    ["account-route-confirm-close-desktop-default", { confirm_close: true }],
    ["account-route-confirm-restart-close-desktop-default", { confirm_apply: true, confirm_close: true }],
    // An account on the default Desktop: that Desktop, with its browser or alone.
    ["account-route-confirm-close-browser-default", { confirm_close: true }],
    ["account-route-confirm-restart-close-browser-default", { confirm_apply: true, confirm_close: true }],
    ["account-route-confirm-close-default-only", { confirm_close: true }],
    ["account-route-confirm-restart-close-default-only", { confirm_apply: true, confirm_close: true }],
  ]) {
    const sent = [];
    const asked = [];
    const ok = await changeAccountRoute({
      send: async (input) => { sent.push(input); if (!input.confirm_close) throw Object.assign(new Error("confirm"), { recovery }); return {}; },
      confirm: async (what) => { asked.push(what); return true; },
      waitJob: async () => assert.fail("waited"),
    }, { id: "a" });
    assert.equal(ok, true);
    assert.deepEqual(asked, [recovery]);
    assert.deepEqual(sent, [{ id: "a" }, { id: "a", ...consent }]);
  }
  // The windows opened after the user agreed to the restart only: asked again.
  const asked = [];
  const sent = [];
  await changeAccountRoute({
    send: async (input) => {
      sent.push(input);
      if (!input.confirm_apply) throw asks();
      if (!input.confirm_close) throw Object.assign(new Error("confirm"), { recovery: "account-route-confirm-restart-close" });
      return {};
    },
    confirm: async (what) => { asked.push(what); return true; },
    waitJob: async () => ({}),
  }, { id: "a" });
  assert.deepEqual(asked, ["account-route-confirm", "account-route-confirm-restart-close"]);
  assert.deepEqual(sent.at(-1), { id: "a", confirm_apply: true, confirm_close: true });
  // The same question after the user agreed is a failure, not a loop.
  await assert.rejects(changeAccountRoute({
    send: async () => { throw asks(); },
    confirm: async () => true,
    waitJob: async () => ({}),
  }, {}), /confirm/);
});

test("a sign-in waits for its route to be applied, and starts only once the user agreed", async () => {
  const steps = [];
  let applied = false;
  const flow = (agree) => ({
    start: async () => { steps.push("start"); if (!applied) throw asks(); return { id: "t" }; },
    send: async (input) => { steps.push(input.confirm_apply ? "apply" : "ask"); if (!input.confirm_apply) throw asks(); return { apply_job: "j" }; },
    confirm: async () => { steps.push("confirm"); return agree; },
    waitJob: async () => { steps.push("wait"); applied = true; return {}; },
  });
  assert.equal(await startLoginOnRoute(flow(false)), null);
  assert.deepEqual(steps.splice(0), ["start", "confirm"]);
  // One question, though the backend refuses twice.
  assert.deepEqual(await startLoginOnRoute(flow(true)), { id: "t" });
  assert.deepEqual(steps.splice(0), ["start", "confirm", "ask", "apply", "wait", "start"]);
  assert.deepEqual(await startLoginOnRoute(flow(true)), { id: "t" });
  assert.deepEqual(steps, ["start"]);
});

test("nodes are named across sources", () => {
  assert.equal(nodeName(sources, "us"), "洛杉矶");
  assert.equal(nodeName(sources, "gone"), "");
});

test("撤销添加 asks once, naming what closes, and the reply agrees to close it (live test 12-13)", async () => {
  const run = async (closes, unknown, replies, backend) => {
    const asked = [], sent = [];
    const done = await undoAccountDraft({
      ask: async (what) => { asked.push(what); return replies.shift(); },
      send: async (input) => { sent.push(input); return backend(input); },
    }, closes, unknown);
    return { done, asked, sent };
  };
  const opens = (input) => {
    if (!input.confirm_close) throw Object.assign(new Error("仍在运行"), { recovery: DRAFT_CLOSE_RECOVERY });
  };
  // The page knows the browser runs: one question names it.
  assert.deepEqual(await run("browser", "browser", [true], opens), { done: true, asked: ["browser"], sent: [{ confirm_close: true }] });
  // Nothing runs: no consent is sent.
  assert.deepEqual(await run("", "browser", [true], () => {}), { done: true, asked: [""], sent: [{}] });
  // No: nothing is sent.
  assert.deepEqual(await run("desktop", "desktop", [false], opens), { done: false, asked: ["desktop"], sent: [] });
  // Open when the page thought not: asked once more, naming it.
  assert.deepEqual(await run("", "desktop", [true, true], opens), { done: true, asked: ["", "desktop"], sent: [{}, { confirm_close: true }] });
  assert.deepEqual(await run("", "browser", [true, false], opens), { done: false, asked: ["", "browser"], sent: [{}] });
  // Agreed already: the failure is not a question.
  const stays = () => { throw Object.assign(new Error("仍在运行"), { recovery: DRAFT_CLOSE_RECOVERY }); };
  await assert.rejects(run("browser", "browser", [true, true], stays), /仍在运行/);
  await assert.rejects(run("", "browser", [true, true], stays), /仍在运行/);
  await assert.rejects(run("", "browser", [true], () => { throw new Error("其他"); }), /其他/);
});
