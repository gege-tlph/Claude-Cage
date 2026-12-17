import assert from "node:assert/strict";
import test from "node:test";
import {
  fileInputActionPayload,
  runNativeDesktopChooser,
} from "./desktop-file-routing.mjs";

const codex = "0123456789abcdef01234567";
const chooser = (desktop, extra = {}) => ({ id: `req-${desktop || "none"}`, desktop, multiple: false, ...extra });

test("fileInputActionPayload preserves desktop instance ID for desktop and plugin upload requests", () => {
  assert.deepEqual(fileInputActionPayload({ id: "req-1" }), { id: "req-1" });
  assert.deepEqual(fileInputActionPayload({ id: "req-2", target: "browser", desktop: codex }), { id: "req-2" });
  assert.deepEqual(fileInputActionPayload({ id: "req-3", target: "desktop" }), { id: "req-3", target: "desktop" });
  assert.deepEqual(
    fileInputActionPayload({ id: "req-4", target: "desktop", desktop: codex }),
    { id: "req-4", target: "desktop", desktop: codex },
  );
});

test("a failed upload preserves the original error and only retries an unconfirmed cancellation", async () => {
  const calls = [], statuses = [];
  const options = {
    request: chooser(codex), connection: "local", assertConnection() {},
    native: async (action) => {
      calls.push(action);
      if (action === "chooseUploadFiles") return { fileSelection: "sel-1" };
      throw new Error("unsupported metadata");
    },
    api: async (path, body) => {
      calls.push([path, body]);
      if (calls.length === 3) throw new Error("service unavailable");
    },
    onStatus: message => statuses.push(message),
  };
  const state = await runNativeDesktopChooser(options);
  assert.equal(await runNativeDesktopChooser({ ...options, state }), "done");
  const cancel = ["/input/files/cancel", { id: "req-" + codex, target: "desktop", desktop: codex }];
  assert.deepEqual(calls, ["chooseUploadFiles", "uploadHostFiles", cancel, cancel]);
  assert.deepEqual(statuses, ["unsupported metadata"]);
});

test("switching connections during file selection or upload never acts on the new connection", async () => {
  for (const changeAt of ["chooseUploadFiles", "uploadHostFiles"]) {
    const calls = [];
    let connection = "local";
    await assert.rejects(runNativeDesktopChooser({
      request: chooser(codex), connection,
      assertConnection(expected) {
        if (connection !== expected) throw new Error("connection changed");
      },
      native: async action => {
        calls.push(action);
        if (action === changeAt) connection = "other";
        return { fileSelection: "sel-1" };
      },
      api: async path => calls.push(path),
      onStatus: message => calls.push(message),
    }), /connection changed/);
    assert.deepEqual(calls, changeAt === "chooseUploadFiles" ? [changeAt] : ["chooseUploadFiles", changeAt]);
  }
});

test("a finished upload names where the files went", async () => {
  const statuses = [];
  const state = await runNativeDesktopChooser({
    request: chooser(""), connection: "local", assertConnection() {},
    native: async action => action === "chooseUploadFiles" ? { fileSelection: "sel-1" } : undefined,
    api: async () => {},
    onStatus: message => statuses.push(message),
    handed: () => "所选文件已交给 Codex",
  });
  assert.equal(state, "done");
  assert.deepEqual(statuses, ["所选文件已交给 Codex"]);
});
