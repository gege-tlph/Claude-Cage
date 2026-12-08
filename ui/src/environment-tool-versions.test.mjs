import test from "node:test";
import assert from "node:assert/strict";
import { comparable, toolRowsFrom, versionOf } from "./environment-tool-versions.mjs";

test("versionOf takes the number out of a --version line", () => {
  assert.equal(versionOf("git version 2.47.3"), "2.47.3");
  assert.equal(versionOf("2.0.61 (Claude Code)"), "2.0.61");
  assert.equal(versionOf("Chromium 143.0.7499.40 built on Debian"), "143.0.7499.40");
  assert.equal(versionOf("gh version 2.83.1 (2025-11-13)"), "2.83.1");
  assert.equal(versionOf("v1.19.34"), "1.19.34");
  assert.equal(versionOf(""), "");
});

test("only a version number is comparable", () => {
  assert.equal(comparable("4.106.3"), true);
  assert.equal(comparable("v1.19.34"), true);
  assert.equal(comparable("Debian security repository"), false);
  assert.equal(comparable("官方最新版（下载时解析）"), false);
  assert.equal(comparable(""), false);
});

test("rows: outdated, current and the ones that follow a source", () => {
  const tools = {
    chromium: { current: "Chromium 143.0.7499.40 built on Debian", required: "Debian security repository" },
    code_server: { current: "4.106.2 abc123 with Code 1.106.2", required: "4.106.3" },
    claude: { current: "2.0.61 (Claude Code)", required: "官方最新版（下载时解析）" },
    gh: { current: "gh version 2.83.1 (2025-11-13)", required: "2.83.1" },
    git: { current: "git version 2.47.3", required: "" },
    proxy: { current: "v1.19.33", required: "v1.19.34" },
    unknown_tool: { current: "1.0", required: "1.0" },
  };
  const rows = toolRowsFrom(tools, true);
  assert.deepEqual(rows.map((row) => row.key), ["chromium", "code_server", "claude", "git", "gh", "proxy"]);
  const by = Object.fromEntries(rows.map((row) => [row.key, row]));
  assert.equal(by.code_server.outdated, true);
  assert.equal(by.code_server.current, "4.106.2");
  assert.equal(by.code_server.required, "4.106.3");
  assert.equal(by.proxy.outdated, true);
  assert.equal(by.proxy.required, "1.19.34");
  assert.equal(by.gh.outdated, false);
  assert.equal(by.gh.comparable, true);
  assert.equal(by.chromium.comparable, false);
  assert.equal(by.chromium.outdated, false);
  assert.equal(by.claude.required, "官方最新版");
  assert.equal(by.chromium.required, "Debian 安全更新");
  assert.equal(by.git.required, "");
});

test("stopped environment: nothing is outdated or confirmed current", () => {
  const rows = toolRowsFrom({ code_server: { current: "", required: "4.106.3" } }, false);
  assert.equal(rows[0].outdated, false);
  assert.equal(rows[0].comparable, false);
  assert.equal(rows[0].current, "");
  assert.deepEqual(toolRowsFrom(null, true), []);
});

test("running with a tool missing: it can be updated", () => {
  const [row] = toolRowsFrom({ mise: { current: "", required: "2025.11.8" } }, true);
  assert.equal(row.outdated, true);
});

test("a stopped proxy core is not an update", () => {
  const rows = toolRowsFrom({ proxy: { current: "", required: "v1.19.34" } }, true);
  assert.equal(rows[0].outdated, false);
  assert.equal(rows[0].comparable, false);
});
