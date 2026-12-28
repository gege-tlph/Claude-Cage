import assert from "node:assert/strict";
import { spawn, spawnSync } from "node:child_process";
import { existsSync } from "node:fs";
import { chmod, copyFile, mkdir, mkdtemp, readFile, readdir, realpath, rename, rm, stat, symlink, writeFile } from "node:fs/promises";
import os from "node:os";
import path from "node:path";
import test from "node:test";
import { fileURLToPath } from "node:url";

const repoRoot = path.resolve(path.dirname(fileURLToPath(import.meta.url)), "..");
const envScript = path.join(repoRoot, "scripts", "macos-build-env.sh");
const bashPath = process.platform === "darwin" ? "/bin/bash" : "bash";

test("Intel CI keeps installed formulae and uses setup-python for Meson", {
  skip: process.platform === "win32" && spawnSync(bashPath, ["--version"]).status !== 0,
}, () => {
  // The Intel image already has the other formulae, some marked outdated.
  const result = spawnSync(bashPath, ["-c", `
    brew() {
      case "$*" in
        'list --versions libffi') return 1 ;;
        'list --versions '*) echo "$3 1.0" ;;
        'install libffi') echo "installed libffi" ;;
        *) echo "Unexpected Homebrew dependency change: $*" >&2; return 77 ;;
      esac
    }
    python3() { echo "setup-python: $*"; }
    source scripts/ci-intel-macos-deps.sh
  `], { cwd: repoRoot, encoding: "utf8" });
  assert.equal(result.status, 0, result.stderr);
  assert.match(result.stdout, /^installed libffi\nsetup-python: -m pip install .*\/meson-[\d.]+-py3-none-any\.whl#sha256=[0-9a-f]{64}\n$/);
});

async function createFixture(t, { sdks = [], xcrunScript }) {
  const root = await mkdtemp(path.join(await realpath(os.tmpdir()), "cage-macos-build-env-"));
  t.after(() => rm(root, { recursive: true, force: true }));
  const binDir = path.join(root, "bin");
  const sdkDir = path.join(root, "SDKs");
  const workDir = path.join(root, "work");
  await mkdir(binDir, { recursive: true });
  await mkdir(sdkDir, { recursive: true });
  await mkdir(workDir, { recursive: true });
  for (const name of sdks) {
    await mkdir(path.join(sdkDir, name), { recursive: true });
  }
  const xcrunPath = path.join(binDir, "xcrun");
  await writeFile(xcrunPath, `#!/bin/sh\n${xcrunScript}\n`);
  await chmod(xcrunPath, 0o755);
  return { root, binDir, sdkDir, workDir };
}

function runCheck(fixture, options) {
  return spawnSync(...checkCommand(fixture, options));
}

function runCheckAsync(fixture, options) {
  const [file, args, spawnOptions] = checkCommand(fixture, options);
  return new Promise((resolve, reject) => {
    const child = spawn(file, args, spawnOptions);
    let stdout = "";
    let stderr = "";
    child.stdout.setEncoding("utf8").on("data", (d) => (stdout += d));
    child.stderr.setEncoding("utf8").on("data", (d) => (stderr += d));
    child.on("error", reject);
    child.on("close", (status) => resolve({ status, stdout, stderr }));
  });
}

function checkCommand({ binDir, sdkDir, workDir }, { env = {}, extraRoots = [] } = {}) {
  const roots = [sdkDir, ...extraRoots].map((r) => JSON.stringify(r)).join(" ");
  const command = [
    "set -euo pipefail",
    `source ${JSON.stringify(envScript)}`,
    `macos_sdk_roots() { printf '%s\\n' ${roots}; }`,
    "macos_check_toolchain",
    'printf "SELECTED_SDKROOT=%s\\n" "${SDKROOT:-}"',
    'for flag in ${swift_flags[@]+"${swift_flags[@]}"}; do printf "SWIFT_FLAG=%s\\n" "$flag"; done',
  ].join("\n");
  const childEnv = {
    ...process.env,
    PATH: `${binDir}:${process.env.PATH || "/usr/bin:/bin"}`,
    ...env,
  };
  if (!("SDKROOT" in env)) delete childEnv.SDKROOT;
  return [bashPath, ["-c", command], { cwd: workDir, env: childEnv, encoding: "utf8" }];
}

test(
  "falls back to newest installed SDK when default SDK is newer than swiftc (#783)",
  { skip: process.platform === "win32" },
  async (t) => {
    const fixture = await createFixture(t, {
      sdks: ["MacOSX14.5.sdk", "MacOSX15.5.sdk", "MacOSX26.2.sdk"],
      xcrunScript: `
tool="$1"; shift
if [ "$tool" = "clang" ]; then
  exit 0
fi
if [ "$tool" = "swiftc" ]; then
  case "\${SDKROOT:-}" in
    */MacOSX15.5.sdk|*/MacOSX14.5.sdk) exit 0 ;;
    *)
      echo "/SDK/Swift.swiftinterface:1:1: error: failed to build module 'Swift'; this SDK is not supported by the compiler (the SDK is built with 'Apple Swift version 6.2', while this compiler is 'Apple Swift version 6.1.2')." >&2
      exit 1
      ;;
  esac
fi
exit 1
`,
    });
    const res = runCheck(fixture);
    assert.equal(res.status, 0, res.stderr);
    const expected = path.join(fixture.sdkDir, "MacOSX15.5.sdk");
    assert.match(res.stdout, new RegExp(`SELECTED_SDKROOT=${expected.replace(/[.*+?^${}()|[\]\\]/g, "\\$&")}`));
    assert.match(res.stderr, /The default macOS SDK is newer than this swiftc; using .*MacOSX15\.5\.sdk/);
    const leftovers = await readdir(path.join(fixture.workDir, "_output"));
    assert.deepEqual(leftovers, []);
  },
);

test(
  "clang fallback skips an SDK that links C but fails swiftc and picks one passing both",
  { skip: process.platform === "win32" },
  async (t) => {
    const fixture = await createFixture(t, {
      sdks: ["MacOSX15.4.sdk", "MacOSX26.2.sdk", "MacOSX26.5.sdk"],
      xcrunScript: `
tool="$1"; shift
if [ "$tool" = "clang" ]; then
  case "\${SDKROOT:-}" in
    ""|*/MacOSX26.5.sdk)
      echo "ld: tapi: unknown architecture arm64e.x1" >&2
      exit 1
      ;;
    *) exit 0 ;;
  esac
fi
if [ "$tool" = "swiftc" ]; then
  case "\${SDKROOT:-}" in
    */MacOSX15.4.sdk) exit 0 ;;
    *)
      echo "error: failed to build module 'Swift'; this SDK is not supported by the compiler" >&2
      exit 1
      ;;
  esac
fi
exit 1
`,
    });
    const res = runCheck(fixture);
    assert.equal(res.status, 0, res.stderr);
    const expected = path.join(fixture.sdkDir, "MacOSX15.4.sdk");
    assert.match(res.stdout, new RegExp(`SELECTED_SDKROOT=${expected.replace(/[.*+?^${}()|[\]\\]/g, "\\$&")}`));
    assert.match(res.stderr, /The default macOS SDK is newer than this clang; using .*MacOSX15\.4\.sdk/);
  },
);

test(
  "preserves original default SDK Swift error and prints actionable SDKROOT hint when no installed SDK matches",
  { skip: process.platform === "win32" },
  async (t) => {
    const fixture = await createFixture(t, {
      sdks: ["MacOSX26.2.sdk"],
      xcrunScript: `
tool="$1"; shift
if [ "$tool" = "clang" ]; then
  exit 0
fi
if [ "$tool" = "swiftc" ]; then
  if [ -z "\${SDKROOT:-}" ]; then
    echo "DEFAULT_SDK_MARKER: this SDK is not supported by the compiler" >&2
  else
    echo "CANDIDATE_SDK_MARKER: this SDK is not supported by the compiler" >&2
  fi
  exit 1
fi
exit 1
`,
    });
    const res = runCheck(fixture);
    assert.equal(res.status, 1);
    assert.match(res.stderr, /DEFAULT_SDK_MARKER/);
    assert.doesNotMatch(res.stderr, /CANDIDATE_SDK_MARKER/);
    assert.match(res.stderr, /set SDKROOT to an older installed SDK/);
    const leftovers = await readdir(path.join(fixture.workDir, "_output"));
    assert.deepEqual(leftovers, []);
  },
);

test(
  "does not silently override an explicitly set SDKROOT when swiftc rejects it",
  { skip: process.platform === "win32" },
  async (t) => {
    const fixture = await createFixture(t, {
      sdks: ["MacOSX15.5.sdk", "MacOSX26.2.sdk"],
      xcrunScript: `
tool="$1"; shift
if [ "$tool" = "clang" ]; then
  exit 0
fi
if [ "$tool" = "swiftc" ]; then
  case "\${SDKROOT:-}" in
    */MacOSX15.5.sdk) exit 0 ;;
    *)
      echo "error: failed to build module 'Swift'; this SDK is not supported by the compiler" >&2
      exit 1
      ;;
  esac
fi
exit 1
`,
    });
    const explicit = path.join(fixture.sdkDir, "MacOSX26.2.sdk");
    const res = runCheck(fixture, { env: { SDKROOT: explicit } });
    assert.equal(res.status, 1);
    assert.match(res.stderr, /set SDKROOT to an older installed SDK/);
  },
);

test(
  "keeps SwiftBridging diagnostic without triggering SDK fallback",
  { skip: process.platform === "win32" },
  async (t) => {
    const fixture = await createFixture(t, {
      sdks: ["MacOSX15.5.sdk"],
      xcrunScript: `
tool="$1"; shift
if [ "$tool" = "clang" ]; then
  exit 0
fi
if [ "$tool" = "swiftc" ]; then
  if [ -n "\${SDKROOT:-}" ]; then
    echo "UNEXPECTED_FALLBACK" >&2
    exit 0
  fi
  echo "error: redefinition of module 'SwiftBridging'" >&2
  exit 1
fi
exit 1
`,
    });
    const res = runCheck(fixture);
    assert.equal(res.status, 1);
    assert.match(res.stderr, /leftover module maps/);
    assert.doesNotMatch(res.stderr, /UNEXPECTED_FALLBACK/);
  },
);

// Command Line Tools stub for #1095: swiftc reports the duplicate SwiftBridging
// module unless it receives an existing -ivfsoverlay file.
const bridgingXcrun = `
tool="$1"; shift
case "$tool" in
  clang) exit 0 ;;
  --find) [ "$1" = swiftc ] && printf '%s\\n' "$FAKE_SWIFTC" && exit 0; exit 1 ;;
  swiftc) ;;
  *) exit 1 ;;
esac
[ -z "\${SDKROOT:-}" ] || { echo UNEXPECTED_FALLBACK >&2; exit 1; }
overlay=""; next=0
for arg in "$@"; do
  if [ "$next" = 1 ] && [ "$arg" != -Xcc ]; then overlay="$arg"; next=0; fi
  [ "$arg" = -ivfsoverlay ] && next=1
done
if [ -n "$overlay" ] && [ -f "$overlay" ] && [ -z "\${FAKE_OVERLAY_FAILS:-}" ]; then
  printf '%s\\n' "$overlay" >> "$FAKE_OVERLAY_LOG"
  exit 0
fi
include="\${FAKE_SWIFTC%/bin/swiftc}/include/swift"
echo "$include/\${FAKE_DIAG_OLD:-module.modulemap}:1:8: error: redefinition of module 'SwiftBridging'" >&2
echo "$include/bridging.modulemap:1:8: note: previously defined here" >&2
exit 1
`;
const bridgingModule = 'module SwiftBridging {\n  header "bridging"\n  export *\n}\n';
const otherModule = 'module SwiftOther {\n  header "other.h"\n  export *\n}\n';

// Paths contain quotes, a backslash, spaces and $ to check shell and JSON quoting.
async function bridgingFixture(t, { oldMap, newMap = bridgingModule }) {
  const fixture = await createFixture(t, { sdks: ["MacOSX15.5.sdk"], xcrunScript: bridgingXcrun });
  const toolchain = path.join(fixture.root, 'Command Line "Tools" \\ $x', "usr");
  const include = path.join(toolchain, "include", "swift");
  await mkdir(include, { recursive: true });
  await writeFile(path.join(include, "module.modulemap"), oldMap);
  if (newMap !== null) await writeFile(path.join(include, "bridging.modulemap"), newMap);
  const workDir = path.join(fixture.root, 'work "q" \\ $x');
  await mkdir(workDir);
  const overlayLog = path.join(fixture.root, "overlay.log");
  const cache = path.join(workDir, "_output", "cache", "swift-bridging");
  const options = (extra = {}) => ({
    env: { FAKE_SWIFTC: path.join(toolchain, "bin", "swiftc"), FAKE_OVERLAY_LOG: overlayLog, ...extra },
  });
  const finish = async (res) => {
    assert.equal(await readFile(path.join(include, "module.modulemap"), "utf8"), oldMap, "system file changed");
    const flags = res.stdout.split("\n").filter((l) => l.startsWith("SWIFT_FLAG=")).map((l) => l.slice(11));
    return { res, flags };
  };
  return {
    include,
    workDir,
    cache,
    overlayLog,
    run: (extra, directory = workDir) => finish(runCheck({ ...fixture, workDir: directory }, options(extra))),
    runAsync: async (extra) => finish(await runCheckAsync({ ...fixture, workDir }, options(extra))),
  };
}

test(
  "maps a leftover SwiftBridging module map to a published private copy (#1095)",
  { skip: process.platform === "win32" },
  async (t) => {
    const fx = await bridgingFixture(t, {
      oldMap: `// old toolchain\n${bridgingModule.replace(/}\n$/, "} // end\n")}\n${otherModule}`,
    });
    const { res, flags } = await fx.run();
    assert.equal(res.status, 0, res.stderr);
    assert.match(res.stderr, /leftover .*module\.modulemap that duplicates SwiftBridging/);
    assert.doesNotMatch(res.stderr, /redefinition of module|could not safely/);
    const files = (await readdir(fx.cache)).sort();
    assert.equal(files.length, 2, files.join());
    const [copyName, overlayName] = files;
    const key = copyName.match(/^([0-9a-f]{64})\.modulemap$/)?.[1];
    assert.ok(key, copyName);
    assert.equal(overlayName, `${key}.yaml`);
    const overlay = path.join(fx.cache, overlayName);
    assert.deepEqual(flags, ["-Xcc", "-ivfsoverlay", "-Xcc", overlay]);
    // The probe ran once with a candidate inside the private probe directory.
    const probed = (await readFile(fx.overlayLog, "utf8")).trim().split("\n");
    assert.equal(probed.length, 1);
    assert.match(probed[0], /_output\/toolchain-check\.[^/]+\/bridging\.yaml$/);
    const mapping = JSON.parse(await readFile(overlay, "utf8"));
    assert.equal(mapping["overlay-relative"], true);
    const { roots } = mapping;
    assert.equal(roots[0].name, fx.include);
    assert.deepEqual(roots[0].contents, [
      { name: "module.modulemap", type: "file", "external-contents": copyName },
    ]);
    const copy = await readFile(path.join(fx.cache, copyName), "utf8");
    assert.equal(copy, `// old toolchain\n\n${otherModule}`);
    assert.deepEqual(await readdir(path.join(fx.workDir, "_output")), ["cache"]);
  },
);

test(
  "reuses the published module map after moving a checkout (#1095)",
  { skip: process.platform === "win32" },
  async (t) => {
    const fx = await bridgingFixture(t, { oldMap: bridgingModule + otherModule });
    const first = await fx.run();
    assert.equal(first.res.status, 0, first.res.stderr);
    const original = await stat(first.flags[3]);
    const moved = fx.workDir + "-moved";
    await rename(fx.workDir, moved);
    const next = await fx.run({}, moved);
    assert.equal(next.res.status, 0, next.res.stderr);
    const overlay = next.flags[3];
    assert.equal((await stat(overlay)).ino, original.ino);
    const mapping = JSON.parse(await readFile(overlay, "utf8"));
    const replacement = mapping.roots[0].contents[0]["external-contents"];
    assert.equal(await readFile(path.resolve(path.dirname(overlay), replacement), "utf8"), otherModule);
  },
);

test(
  "repeated and concurrent builds share the published overlay without rewriting or deleting it (#1095)",
  { skip: process.platform === "win32" },
  async (t) => {
    const fx = await bridgingFixture(t, { oldMap: bridgingModule });
    const first = await fx.run();
    assert.equal(first.res.status, 0, first.res.stderr);
    const overlay = first.flags[3];
    const before = await stat(overlay);
    // Another build's entry (for example from a different toolchain) must survive.
    const unrelated = path.join(fx.cache, `${"0".repeat(64)}.yaml`);
    await writeFile(unrelated, "in use by another build\n");
    const runs = await Promise.all([fx.runAsync(), fx.runAsync(), fx.runAsync(), fx.run()]);
    for (const { res, flags } of runs) {
      assert.equal(res.status, 0, res.stderr);
      assert.deepEqual(flags, first.flags);
    }
    const after = await stat(overlay);
    assert.equal(after.ino, before.ino);
    assert.equal(after.mtimeMs, before.mtimeMs);
    assert.equal(await readFile(unrelated, "utf8"), "in use by another build\n");
    assert.equal((await readdir(fx.cache)).length, 3);
    assert.deepEqual(await readdir(path.join(fx.workDir, "_output")), ["cache"]);

    // Different content under the published name is never replaced.
    await writeFile(overlay, "conflicting content\n");
    const conflict = await fx.run();
    assert.equal(conflict.res.status, 1);
    assert.match(conflict.res.stderr, /redefinition of module 'SwiftBridging'/);
    assert.deepEqual(conflict.flags, []);
    assert.equal(await readFile(overlay, "utf8"), "conflicting content\n");
  },
);

test(
  "keeps the SwiftBridging diagnostic when the overlay is not provably safe (#1095)",
  { skip: process.platform === "win32" },
  async (t) => {
    const cases = {
      "declaration after the closing brace": {
        oldMap: 'module SwiftBridging {\n  header "bridging"\n} module SwiftOther {\n  header "other.h"\n}\n',
      },
      "submodule inside the old block": {
        oldMap: 'module SwiftBridging {\n  header "bridging"\n  module Extra { header "extra.h" }\n}\n',
      },
      "attributed old block": { oldMap: 'module SwiftBridging [system] {\n  header "bridging"\n}\n' },
      "bridging.modulemap is missing": { oldMap: bridgingModule, newMap: null },
      "diagnostic names a different module map": { oldMap: bridgingModule, env: { FAKE_DIAG_OLD: "other.modulemap" } },
      "swiftc still fails with the overlay": { oldMap: bridgingModule, env: { FAKE_OVERLAY_FAILS: "1" } },
    };
    for (const [name, { env, ...options }] of Object.entries(cases)) {
      const fx = await bridgingFixture(t, options);
      const { res, flags } = await fx.run(env);
      assert.equal(res.status, 1, name);
      assert.match(res.stderr, /redefinition of module 'SwiftBridging'/, name);
      assert.match(res.stderr, /could not safely work around/, name);
      assert.doesNotMatch(res.stderr, /UNEXPECTED_FALLBACK/, name);
      assert.deepEqual(flags, [], name);
      assert.ok(!existsSync(fx.cache), name);
      assert.deepEqual(await readdir(path.join(fx.workDir, "_output")), [], name);
    }
  },
);

test("every Swift compile in the build and test entry points passes swift_flags (#1095)", async () => {
  const names = (await readdir(path.join(repoRoot, "scripts"))).filter((name) => name.endsWith(".sh") && name !== "macos-build-env.sh");
  let compiling = 0;
  for (const name of names) {
    const script = await readFile(path.join(repoRoot, "scripts", name), "utf8");
    if (!/^\s*xcrun swiftc\b/m.test(script)) continue;
    compiling++;
    assert.match(script, /^\s*source scripts\/macos-build-env\.sh$/m, name);
    assert.match(script, /^\s*macos_check_toolchain$/m, name);
    const calls = script.match(/xcrun swiftc?\b[^\n]*/g) ?? [];
    assert.ok(calls.length > 0, name);
    for (const call of calls) {
      assert.ok(call.startsWith('xcrun swiftc ${swift_flags[@]+"${swift_flags[@]}"} '), `${name}: ${call}`);
    }
  }
  assert.ok(compiling >= 7, `found only ${compiling} scripts that compile Swift`);
});

test(
  "macos_list_installed_sdks sorts versions descending and deduplicates overlapping roots",
  { skip: process.platform === "win32" },
  async (t) => {
    const fixture = await createFixture(t, {
      sdks: ["MacOSX14.5.sdk", "MacOSX15.2.sdk", "MacOSX15.10.sdk", "MacOSX26.2.sdk"],
      xcrunScript: "exit 0",
    });
    const command = [
      "set -euo pipefail",
      `source ${JSON.stringify(envScript)}`,
      `macos_sdk_roots() { printf '%s\\n' ${JSON.stringify(fixture.sdkDir)} ${JSON.stringify(fixture.sdkDir)}; }`,
      "macos_list_installed_sdks",
    ].join("\n");
    const res = spawnSync(bashPath, ["-c", command], {
      cwd: fixture.workDir,
      encoding: "utf8",
    });
    assert.equal(res.status, 0, res.stderr);
    assert.deepEqual(
      res.stdout.trim().split("\n"),
      ["MacOSX26.2.sdk", "MacOSX15.10.sdk", "MacOSX15.2.sdk", "MacOSX14.5.sdk"].map((name) =>
        path.join(fixture.sdkDir, name),
      ),
    );
  },
);

test(
  "healthy default SDK leaves SDKROOT unset without running fallback probes",
  { skip: process.platform === "win32" },
  async (t) => {
    const fixture = await createFixture(t, {
      sdks: ["MacOSX15.5.sdk"],
      xcrunScript: `
if [ -n "\${SDKROOT:-}" ]; then
  echo "UNEXPECTED_SDKROOT=$SDKROOT" >&2
  exit 1
fi
exit 0
`,
    });
    const res = runCheck(fixture);
    assert.equal(res.status, 0, res.stderr);
    assert.equal(res.stdout.trim(), "SELECTED_SDKROOT=");
    assert.equal(res.stderr.trim(), "");
  },
);

async function writeStub(binDir, name, body) {
  const file = path.join(binDir, name);
  await writeFile(file, `#!/bin/sh\n${body}\n`);
  await chmod(file, 0o755);
}

test("Node.js range matches engines.node in ui/package.json (#1103)", async () => {
  const pkg = JSON.parse(await readFile(path.join(repoRoot, "ui", "package.json"), "utf8"));
  const lock = JSON.parse(await readFile(path.join(repoRoot, "ui", "package-lock.json"), "utf8"));
  const script = await readFile(envScript, "utf8");
  const declared = script.match(/^macos_node_range='([^']+)'$/m)?.[1];
  assert.equal(declared, pkg.engines?.node);
  assert.equal(lock.packages[""].engines?.node, pkg.engines.node);
  assert.equal(lock.packages["node_modules/vite"].engines?.node, pkg.engines.node);
});

test(
  "macos_check_node accepts Vite 8 Node.js versions and rejects older ones (#1103)",
  { skip: process.platform === "win32" },
  async (t) => {
    const root = await mkdtemp(path.join(os.tmpdir(), "cage-macos-node-"));
    t.after(() => rm(root, { recursive: true, force: true }));
    const binDir = path.join(root, "bin");
    await mkdir(binDir, { recursive: true });
    const cases = {
      "v20.17.0": false,
      "v20.18.3": false,
      "v20.19.0": true,
      "v21.7.3": false,
      "v22.11.0": false,
      "v22.12.0": true,
      "v22.23.5": true,
      "v24.1.0": true,
      garbage: false,
    };
    const command = `set -euo pipefail\nsource ${JSON.stringify(envScript)}\nmacos_check_node`;
    await writeStub(binDir, "npm", "echo 10.9.2");
    for (const [version, ok] of Object.entries(cases)) {
      await writeStub(binDir, "node", `echo ${version}`);
      const res = spawnSync(bashPath, ["-c", command], {
        cwd: root,
        env: { ...process.env, PATH: `${binDir}:/usr/bin:/bin` },
        encoding: "utf8",
      });
      assert.equal(res.status === 0, ok, `${version}: ${res.stderr}`);
      if (!ok) {
        assert.match(res.stderr, /requires Node\.js \^20\.19\.0 \|\| >=22\.12\.0; found /);
        assert.ok(res.stderr.includes(version), res.stderr);
      }
    }
  },
);

test("npm minimum matches the ui lockfile format (#1443)", async () => {
  const lock = JSON.parse(await readFile(path.join(repoRoot, "ui", "package-lock.json"), "utf8"));
  const script = await readFile(envScript, "utf8");
  // npm documents lockfileVersion 3 as backwards compatible to npm v7.
  assert.equal(lock.lockfileVersion, 3);
  assert.equal(script.match(/^macos_npm_minimum=(\d+)$/m)?.[1], "7");
});

test(
  "macos_check_node rejects a missing or old npm and reports versions and paths (#1443)",
  { skip: process.platform === "win32" },
  async (t) => {
    const root = await realpath(await mkdtemp(path.join(os.tmpdir(), "cage-macos-npm-")));
    t.after(() => rm(root, { recursive: true, force: true }));
    const binDir = path.join(root, "bin");
    const oldDir = path.join(root, "old-npm", "bin");
    await mkdir(binDir, { recursive: true });
    await mkdir(oldDir, { recursive: true });
    await writeStub(binDir, "node", "echo v24.11.1");
    const run = (pathValue) =>
      spawnSync(
        bashPath,
        ["-c", `PATH=${JSON.stringify(pathValue)}\nset -euo pipefail\nsource ${JSON.stringify(envScript)}\nmacos_check_node\necho CHECK_PASSED`],
        { cwd: root, env: { ...process.env }, encoding: "utf8" },
      );
    const hostPath = `${binDir}:/usr/bin:/bin`;
    const npmPath = path.join(binDir, "npm");

    // Missing npm: PATH holds only the node stub.
    let res = run(binDir);
    assert.equal(res.status, 1, res.stderr);
    assert.match(res.stderr, /requires npm 7 or later .*lockfileVersion 3.*npm is not on PATH/);
    assert.ok(res.stderr.includes(`Node.js v24.11.1 is at ${path.join(binDir, "node")}`), res.stderr);
    assert.match(res.stderr, /does not install npm/);
    assert.doesNotMatch(res.stdout, /CHECK_PASSED/);

    const bad = {
      "npm 6 from the issue": "echo 6.14.13",
      "npm 6 that warns on stderr": "echo 'npm WARN npm does not support Node.js v24.11.1' >&2; echo 6.14.13",
      "garbage version": "echo garbage",
      "malformed numeric version": "echo 7.0.0broken",
      "failed version command with output": "echo 11.0.0; exit 1",
      "empty output": "exit 0",
      "npm that crashes": "echo 'TypeError: crash' >&2; exit 1",
    };
    for (const [name, body] of Object.entries(bad)) {
      await writeStub(binDir, "npm", body);
      res = run(hostPath);
      assert.equal(res.status, 1, `${name}: ${res.stderr}`);
      assert.match(res.stderr, /requires npm 7 or later to read ui\/package-lock\.json \(lockfileVersion 3\); found npm /, name);
      assert.ok(res.stderr.includes(`at ${npmPath} (${npmPath})`), `${name}: ${res.stderr}`);
      assert.match(res.stderr, /type -a npm/, name);
      assert.match(res.stderr, /does not install or upgrade npm/, name);
      assert.doesNotMatch(res.stdout, /CHECK_PASSED/, name);
    }
    await writeStub(binDir, "npm", "echo 6.14.13");
    assert.match(run(hostPath).stderr, /found npm 6\.14\.13 at /);

    // A symlinked old npm is reported with its resolved target.
    await rm(npmPath);
    await writeStub(oldDir, "npm", "echo 6.14.13");
    await symlink("../old-npm/bin/npm", npmPath);
    res = run(hostPath);
    assert.equal(res.status, 1, res.stderr);
    assert.ok(res.stderr.includes(`found npm 6.14.13 at ${npmPath} (${path.join(oldDir, "npm")})`), res.stderr);
    await rm(npmPath);

    for (const version of ["7.0.0", "9.9.4", "10.9.2", "11.6.2"]) {
      await writeStub(binDir, "npm", `echo ${version}`);
      res = run(hostPath);
      assert.equal(res.status, 0, `${version}: ${res.stderr}`);
      assert.match(res.stdout, /CHECK_PASSED/);
      assert.ok(
        res.stderr.includes(`Using Node.js v24.11.1 at ${path.join(binDir, "node")}`) &&
          res.stderr.includes(`and npm ${version} at ${npmPath} (${npmPath})`),
        res.stderr,
      );
    }
  },
);

// Runs a copy of build-app.sh with stubbed host tools; make and the mihomo
// download only record their calls.
async function runBuildApp(t, { nodeVersion, npmVersion = "10.9.2", failTarget = "", machine = "arm64", env = {}, args = [], setup, intelCheck = "" }) {
  const root = await mkdtemp(path.join(os.tmpdir(), "cage-build-app-"));
  t.after(() => rm(root, { recursive: true, force: true }));
  const binDir = path.join(root, "bin");
  const scriptsDir = path.join(root, "scripts");
  await mkdir(binDir, { recursive: true });
  await mkdir(scriptsDir, { recursive: true });
  await copyFile(path.join(repoRoot, "scripts", "build-app.sh"), path.join(scriptsDir, "build-app.sh"));
  await copyFile(envScript, path.join(scriptsDir, "macos-build-env.sh"));
  await writeFile(path.join(root, "VERSION"), "0.2.2\n");
  const log = path.join(root, "calls.log");
  await writeFile(path.join(scriptsDir, "fetch-proxy-core.sh"), `echo fetch-proxy-core >> ${JSON.stringify(log)}\n`);
  await writeFile(path.join(scriptsDir, "build-intel-macos-runtime.sh"), `[ "$1" = --check ] || exit 9\n${intelCheck}\n`);
  await writeStub(binDir, "uname", `if [ "$1" = -m ]; then echo ${machine}; else echo Darwin; fi`);
  await writeStub(binDir, "sysctl", 'echo "${FIXTURE_TRANSLATED:-0}"');
  await writeStub(binDir, "uv", "exit 0");
  await writeStub(binDir, "sw_vers", "echo 15.0");
  await writeStub(binDir, "xcrun", 'if [ "$1" = lipo ]; then echo "$FIXTURE_BACKEND_ARCH"; fi');
  await writeStub(binDir, "node", `echo ${nodeVersion}`);
  await writeStub(binDir, "npm", `echo ${npmVersion}`);
  // go: the cgo preflight probe fails with FIXTURE_CGO_ERROR when it is set.
  await writeStub(
    binDir,
    "go",
    [
      'case "$1" in',
      '  env) printf "%s\\n" "${CC:-clang}" ;;',
      '  build) [ -z "${FIXTURE_CGO_ERROR:-}" ] || { printf "%s\\n" "$FIXTURE_CGO_ERROR" >&2; exit 1; } ;;',
      "esac",
    ].join("\n"),
  );
  await writeStub(
    binDir,
    "make",
    [
      `echo "make $*" >> ${JSON.stringify(log)}`,
      `[ "${failTarget}" = cage-ui ] && [ "$1" = cage-ui ] && exit 1`,
      `[ "${failTarget}" = cage ] && [ "$1" = -o ] && { printf "%s\\n" "\${FIXTURE_MAKE_STDERR:-}" >&2; exit 1; }`,
      "exit 0",
    ].join("\n"),
  );
  if (setup) await setup(root);
  const res = spawnSync(bashPath, [path.join(scriptsDir, "build-app.sh"), ...args], {
    cwd: root,
    env: { ...process.env, PATH: `${binDir}:/usr/bin:/bin`, HOME: root, ...env },
    encoding: "utf8",
  });
  const calls = await readFile(log, "utf8").catch(() => "");
  return { res, calls, root };
}

test(
  "build-app.sh stops on unsupported Node.js before downloading mihomo (#1103)",
  { skip: process.platform === "win32" },
  async (t) => {
    const { res, calls } = await runBuildApp(t, { nodeVersion: "v20.17.0" });
    assert.equal(res.status, 1, res.stderr);
    assert.match(res.stderr, /requires Node\.js \^20\.19\.0 \|\| >=22\.12\.0; found v20\.17\.0/);
    assert.equal(calls, "");
  },
);

test(
  "build-app.sh stops on npm 6 with Node.js 24 before downloading mihomo (#1443)",
  { skip: process.platform === "win32" },
  async (t) => {
    const { res, calls } = await runBuildApp(t, { nodeVersion: "v24.11.1", npmVersion: "6.14.13" });
    assert.equal(res.status, 1, res.stderr);
    assert.match(res.stderr, /requires npm 7 or later .*found npm 6\.14\.13 at /);
    assert.equal(calls, "");
  },
);

test(
  "build-client.sh checks Node.js and npm only when it builds the UI (#1443)",
  async () => {
    const script = await readFile(path.join(repoRoot, "scripts", "build-client.sh"), "utf8");
    const check = script.indexOf('[[ "$skip_ui" == true ]] || macos_check_node');
    assert.ok(check > script.indexOf("source scripts/macos-build-env.sh"), "check after sourcing");
    assert.ok(check < script.indexOf("npm --prefix ui ci"), "check before npm ci");
  },
);

test(
  "build-app.sh reports a UI build failure without the GOPROXY hint (#1103)",
  { skip: process.platform === "win32" },
  async (t) => {
    const { res, calls } = await runBuildApp(t, { nodeVersion: "v22.12.0", failTarget: "cage-ui" });
    assert.equal(res.status, 1, res.stderr);
    assert.match(res.stderr, /Building the workbench UI failed/);
    assert.match(res.stderr, /Node\.js on PATH: v22\.12\.0/);
    assert.doesNotMatch(res.stderr, /GOPROXY/);
    assert.equal(calls, "fetch-proxy-core\nmake cage-ui\n");
  },
);

test(
  "build-app.sh keeps the GOPROXY hint for Go download failures after the UI step (#1103, #1681)",
  { skip: process.platform === "win32" },
  async (t) => {
    const downloads = [
      'go: github.com/example/mod@v1.2.3: Get "https://proxy.golang.org/github.com/example/mod/@v/v1.2.3.mod": dial tcp: lookup proxy.golang.org: no such host',
      "go: downloading go1.27.3 (darwin/arm64)\ngo: download go1.27.3 for darwin/arm64: toolchain not available",
      'verifying github.com/example/mod@v1.2.3: github.com/example/mod@v1.2.3: Get "https://sum.golang.org/lookup/github.com/example/mod@v1.2.3": i/o timeout',
    ];
    for (const error of downloads) {
      const { res, calls } = await runBuildApp(t, {
        nodeVersion: "v22.12.0",
        failTarget: "cage",
        env: { FIXTURE_MAKE_STDERR: error },
      });
      assert.equal(res.status, 1, res.stderr);
      assert.ok(res.stderr.includes(error), res.stderr);
      assert.match(res.stderr, /GOPROXY=https:\/\/goproxy\.cn/, error);
      assert.doesNotMatch(res.stderr, /workbench UI failed/);
      assert.equal(calls, "fetch-proxy-core\nmake cage-ui\nmake -o cage-ui cage VERSION=0.2.2 GOOS=darwin GOARCH=arm64\n");
    }
  },
);

test(
  "build-app.sh reports a cgo compile failure without the GOPROXY hint (#1681)",
  { skip: process.platform === "win32" },
  async (t) => {
    const error = [
      "# github.com/Code-Hex/vz/v3",
      "In file included from /Library/Developer/CommandLineTools/SDKs/MacOSX.sdk/System/Library/Frameworks/Foundation.framework/Headers/Foundation.h:6:",
      "/Library/Developer/CommandLineTools/SDKs/MacOSX.sdk/System/Library/Frameworks/Foundation.framework/Headers/NSObjCRuntime.h:12:9: error: unknown type name 'NSUInteger'",
    ].join("\n");
    const { res, root } = await runBuildApp(t, {
      nodeVersion: "v22.12.0",
      failTarget: "cage",
      env: { FIXTURE_MAKE_STDERR: error, CC: "x86_64-apple-darwin13.4.0-clang" },
    });
    assert.equal(res.status, 1, res.stderr);
    assert.ok(res.stderr.includes("unknown type name 'NSUInteger'"), res.stderr);
    assert.doesNotMatch(res.stderr, /GOPROXY|goproxy/);
    assert.match(res.stderr, /make cage failed for darwin\/arm64; see the errors above\. cgo compiles with CC=x86_64-apple-darwin13\.4\.0-clang/);
    // The captured make log is removed.
    assert.deepEqual((await readdir(path.join(root, "_output"))).filter((n) => n.startsWith("make-cage.")), []);
  },
);

test(
  "build-app.sh stops on an incompatible cgo compiler before downloading mihomo (#1681)",
  { skip: process.platform === "win32" },
  async (t) => {
    const { res, calls } = await runBuildApp(t, {
      nodeVersion: "v22.12.0",
      env: { CC: "x86_64-apple-darwin13.4.0-clang", CGO_ENABLED: "1", FIXTURE_CGO_ERROR: "error: unknown type name 'NSUInteger'" },
    });
    assert.equal(res.status, 1, res.stderr);
    assert.match(res.stderr, /unknown type name 'NSUInteger'/);
    assert.match(res.stderr, /minimal cgo program for darwin\/arm64 .*CC=x86_64-apple-darwin13\.4\.0-clang from the CC environment variable/);
    assert.doesNotMatch(res.stderr, /GOPROXY/);
    assert.equal(calls, "");
  },
);

test(
  "build-app.sh builds the Go backend for the launcher's architecture, not a stale GOARCH (#1492)",
  { skip: process.platform === "win32" },
  async (t) => {
    for (const [machine, goarch, stale] of [
      ["arm64", "arm64", "amd64"],
      ["x86_64", "amd64", "arm64"],
    ]) {
      const { res, calls } = await runBuildApp(t, {
        nodeVersion: "v22.12.0",
        failTarget: "cage",
        machine,
        env: { GOOS: "linux", GOARCH: stale },
      });
      assert.equal(res.status, 1, res.stderr);
      assert.match(calls, new RegExp(`^make -o cage-ui cage VERSION=0\\.2\\.2 GOOS=darwin GOARCH=${goarch}$`, "m"), machine);
    }
  },
);

test("build-app.sh finds out that the Intel runtime cannot be built before the long build", {
  skip: process.platform === "win32",
}, async (t) => {
  const intelCheck = "echo NO_NINJA >&2; exit 1";
  const { res, calls } = await runBuildApp(t, { nodeVersion: "v22.12.0", machine: "x86_64", intelCheck });
  assert.deepEqual([res.status, calls], [1, ""], res.stderr);
  assert.match(res.stderr, /NO_NINJA/);
  const appleSilicon = await runBuildApp(t, { nodeVersion: "v22.12.0", failTarget: "cage", intelCheck });
  assert.match(appleSilicon.calls, /^make -o cage-ui cage /m);
});

test("build-app.sh does not build an Intel App on Apple Silicon by accident", {
  skip: process.platform === "win32",
}, async (t) => {
  const { res, calls } = await runBuildApp(t, { nodeVersion: "v22.12.0", machine: "x86_64", env: { FIXTURE_TRANSLATED: "1" } });
  assert.deepEqual([res.status, calls], [1, ""], res.stderr);
  assert.match(res.stderr, /under Rosetta.*arch -arm64 bash scripts\/build-app\.sh/);
});

test("build-app.sh rejects a mismatched backend before executing it", {
  skip: process.platform === "win32",
}, async (t) => {
  const { res } = await runBuildApp(t, { nodeVersion: "v22.12.0", env: { FIXTURE_BACKEND_ARCH: "x86_64" } });
  assert.equal(res.status, 1);
  assert.match(res.stderr, /built for x86_64, not this Mac \(arm64\)/);
});

test("build-app.sh --install stops before building when ~/Applications is not writable (#1648)", {
  skip: process.platform === "win32" || process.getuid?.() === 0,
}, async (t) => {
  const { res, calls } = await runBuildApp(t, {
    nodeVersion: "v22.12.0",
    args: ["--install"],
    setup: async (home) => {
      const apps = path.join(home, "Applications");
      await mkdir(apps);
      await chmod(apps, 0o555);
    },
  });
  assert.equal(res.status, 1, res.stderr);
  assert.match(res.stderr, /Cannot write to .*\/Applications/);
  assert.match(res.stderr, /CAGE_BUILD_OUTPUT="\/Applications\/Cage\.app" bash scripts\/build-app\.sh/);
  assert.equal(calls, "");
});

// #1681: xcrun clang passes macos_check_toolchain, but cgo uses go's CC. The go
// stub mirrors cmd/go: CC (default clang) with -arch for GOARCH plus
// CGO_CFLAGS. The Conda-style cross clang only handles x86_64; Apple clang and
// an explicit Homebrew clang handle both.
const condaClang = "x86_64-apple-darwin13.4.0-clang";
async function cgoFixture(t) {
  const fixture = await createFixture(t, { xcrunScript: "exit 0" });
  const goLog = path.join(fixture.root, "go.log");
  await writeStub(
    fixture.binDir,
    "go",
    `
printf '%s %s/%s cgo=%s toolchain=%s work=%s flags=[%s] dir=%s\\n' "$1" "$GOOS" "$GOARCH" "\${CGO_ENABLED:-}" "\${GOTOOLCHAIN:-}" "\${GOWORK:-}" "\${GOFLAGS-unset}" "$PWD" >> "$FAKE_GO_LOG"
case "$1" in
  env) printf '%s\\n' "\${CC:-clang}"; exit 0 ;;
  build)
    grep -q 'Foundation/Foundation.h' main.go && grep -q '^go ' go.mod || { echo 'probe is not a Foundation cgo module' >&2; exit 1; }
    case "$GOARCH" in arm64) arch=arm64 ;; amd64) arch=x86_64 ;; *) exit 2 ;; esac
    exec \${CC:-clang} -arch "$arch" \${CGO_CFLAGS:-} -x objective-c main.go
    ;;
esac
exit 1
`,
  );
  await writeStub(fixture.binDir, "clang", "exit 0");
  const brew = path.join(fixture.root, "homebrew-llvm", "bin");
  await mkdir(brew, { recursive: true });
  await writeStub(brew, "clang", "exit 0");
  await writeStub(
    fixture.binDir,
    condaClang,
    `
case " $* " in *" -arch x86_64 "*) exit 0 ;; esac
echo "/Library/Developer/CommandLineTools/SDKs/MacOSX.sdk/System/Library/Frameworks/Foundation.framework/Headers/NSObjCRuntime.h:12:9: error: unknown type name 'NSUInteger'" >&2
exit 1
`,
  );
  const run = (goarch, env = {}) => {
    const childEnv = { ...process.env, PATH: `${fixture.binDir}:/usr/bin:/bin`, FAKE_GO_LOG: goLog, GOARCH: "amd64", GOOS: "linux", ...env };
    for (const name of ["CC", "CGO_ENABLED", "CGO_CFLAGS", "GO", "SDKROOT"]) if (!(name in env)) delete childEnv[name];
    const command = [
      "set -euo pipefail",
      `source ${JSON.stringify(envScript)}`,
      "macos_check_toolchain",
      `macos_check_cgo_compiler ${goarch}`,
      "echo CGO_CHECK_PASSED",
    ].join("\n");
    return spawnSync(bashPath, ["-c", command], { cwd: fixture.workDir, env: childEnv, encoding: "utf8" });
  };
  const goCalls = async () => (await readFile(goLog, "utf8").catch(() => "")).trim().split("\n").filter(Boolean);
  const leftovers = async () => (await readdir(path.join(fixture.workDir, "_output"))).filter((n) => n.startsWith("cgo-check."));
  return { ...fixture, brewClang: path.join(brew, "clang"), run, goCalls, leftovers };
}

test(
  "macos_check_cgo_compiler rejects an inherited cross clang that xcrun clang does not catch (#1681)",
  { skip: process.platform === "win32" },
  async (t) => {
    const fx = await cgoFixture(t);
    const res = fx.run("arm64", { CC: condaClang, CGO_CFLAGS: "-mmacosx-version-min=14.0" });
    assert.equal(res.status, 1, res.stderr);
    assert.doesNotMatch(res.stdout, /CGO_CHECK_PASSED/);
    assert.match(res.stderr, /unknown type name 'NSUInteger'/);
    assert.ok(
      res.stderr.includes(`minimal cgo program for darwin/arm64 that imports Foundation`) &&
        res.stderr.includes(`cgo uses CC=${condaClang} from the CC environment variable, not xcrun clang`),
      res.stderr,
    );
    assert.doesNotMatch(res.stderr, /GOPROXY/);
    const [build, env] = await fx.goCalls();
    // The probe targets the requested GOARCH, not the stale environment, offline in its own module.
    assert.match(build, /^build darwin\/arm64 cgo=1 toolchain=local work=off flags=\[\] dir=.*\/_output\/cgo-check\.[^/]+$/);
    assert.match(env, /^env darwin\/arm64 .*dir=.*\/work$/);
    assert.deepEqual(await fx.leftovers(), []);
  },
);

test(
  "macos_check_cgo_compiler accepts Apple clang, an explicit working CC and a supported cross target (#1681)",
  { skip: process.platform === "win32" },
  async (t) => {
    const cases = [
      ["arm64", {}],
      ["amd64", {}],
      ["arm64", { CC: "" }],
      ["arm64", { CC: "BREW_CLANG" }],
      ["amd64", { CC: condaClang }],
    ];
    for (const [goarch, env] of cases) {
      const fx = await cgoFixture(t);
      const childEnv = { ...env };
      if (childEnv.CC === "BREW_CLANG") childEnv.CC = fx.brewClang;
      const res = fx.run(goarch, childEnv);
      const name = `${goarch} ${JSON.stringify(childEnv)}`;
      assert.equal(res.status, 0, `${name}: ${res.stderr}`);
      assert.match(res.stdout, /CGO_CHECK_PASSED/, name);
      assert.equal(res.stderr.trim(), "", name);
      const calls = await fx.goCalls();
      assert.equal(calls.length, 1, name);
      assert.match(calls[0], new RegExp(`^build darwin/${goarch} cgo=1 `), name);
      assert.deepEqual(await fx.leftovers(), [], name);
    }
  },
);

test(
  "macos_check_cgo_compiler is skipped when cgo is disabled (#1681)",
  { skip: process.platform === "win32" },
  async (t) => {
    const fx = await cgoFixture(t);
    const res = fx.run("arm64", { CC: condaClang, CGO_ENABLED: "0" });
    assert.equal(res.status, 0, res.stderr);
    assert.match(res.stdout, /CGO_CHECK_PASSED/);
    assert.deepEqual(await fx.goCalls(), []);
  },
);

test("macOS cgo preflight uses the Go executable selected by make", { skip: process.platform === "win32" }, async (t) => {
  const fx = await cgoFixture(t);
  await rename(path.join(fx.binDir, "go"), path.join(fx.workDir, "project-go"));
  await writeStub(fx.binDir, "go", "exit 67");
  const res = fx.run("arm64", { GO: "./project-go" });
  assert.equal(res.status, 0, res.stderr);
  assert.equal((await fx.goCalls()).length, 1);
});

test("macos_go_download_failure only matches Go download errors (#1681)", { skip: process.platform === "win32" }, async (t) => {
  const root = await mkdtemp(path.join(os.tmpdir(), "cage-go-download-"));
  t.after(() => rm(root, { recursive: true, force: true }));
  const cases = {
    'go: github.com/a/b@v1.0.0: Get "https://proxy.golang.org/github.com/a/b/@v/v1.0.0.zip": dial tcp 1.2.3.4:443: i/o timeout': true,
    "go: github.com/a/b@v1.0.0: reading https://goproxy.io/github.com/a/b/@v/v1.0.0.info: 404 Not Found": true,
    "go: download go1.27.3 for darwin/arm64: toolchain not available": true,
    "go: github.com/a/b@v1.0.0: lookup proxy.golang.org: no such host": true,
    "fatal: unable to access 'https://github.com/a/b/': Could not resolve host: github.com": true,
    "go: downloading github.com/a/b v1.0.0": false,
    "NSObjCRuntime.h:12:9: error: unknown type name 'NSUInteger'": false,
    "./main.go:3:1: syntax error: unexpected EOF": false,
    "ld: warning: building for macOS 14.0": false,
    "clang: error: linker command failed with exit code 1": false,
  };
  for (const [line, expected] of Object.entries(cases)) {
    const log = path.join(root, "make.log");
    await writeFile(log, `# github.com/Lee-xeo/Claude-Cage/cmd/cage\n${line}\n`);
    const res = spawnSync(bashPath, ["-c", `set -euo pipefail\nsource ${JSON.stringify(envScript)}\nmacos_go_download_failure "$1"`, "_", log], {
      cwd: root,
      encoding: "utf8",
    });
    assert.equal(res.status === 0, expected, line);
  }
});

// Runs build-app.sh to the end. Compilers and downloads are stubs that hand
// out one small real executable; signing, copying and verification are the
// system's own tools.
async function publishFixture(t) {
  const root = await realpath(await mkdtemp(path.join(os.tmpdir(), "cage-publish-")));
  t.after(() => rm(root, { recursive: true, force: true }));
  const checkout = path.join(root, "checkout");
  const binDir = path.join(root, "bin");
  const home = path.join(root, "home");
  const temporary = path.join(root, "tmp");
  for (const directory of [binDir, home, temporary]) await mkdir(directory, { recursive: true });
  for (const file of ["scripts/build-app.sh", "scripts/macos-build-env.sh", "third_party/lima/vz.entitlements", "packaging/macos/cage-app.entitlements"]) {
    await mkdir(path.dirname(path.join(checkout, file)), { recursive: true });
    await copyFile(path.join(repoRoot, file), path.join(checkout, file));
  }
  const standIn = path.join(root, "stand-in");
  await writeFile(`${standIn}.c`, "int main(void) { return 0; }\n");
  const compiled = spawnSync("/usr/bin/xcrun", ["clang", "-mmacosx-version-min=14.0", `${standIn}.c`, "-o", standIn], { encoding: "utf8" });
  assert.equal(compiled.status, 0, compiled.stderr);
  const script = (name, body) => writeFile(path.join(checkout, "scripts", name), body);
  await script("fetch-proxy-core.sh", 'mkdir -p _output/proxy-core\ncp "$STAND_IN" _output/proxy-core/mihomo\n: > _output/proxy-core/LICENSE\n: > _output/proxy-core/NOTICE\n');
  await script("build-intel-macos-runtime.sh", '[ "$1" = --check ] || mkdir -p "$1"\n');
  await script("bundle-cloud-kit.mjs", "");
  await script("collect-app-licenses.mjs", "");
  // The real cleanup, kept inside the fixture: --install also names this
  // Mac's own /Applications, where Cage may be installed.
  await script(
    "cleanup-apps.mjs",
    `import { spawnSync } from "node:child_process";
const args = [];
for (let i = 2; i < process.argv.length; i += 2) if (process.argv[i + 1].startsWith(${JSON.stringify(root + "/")})) args.push(process.argv[i], process.argv[i + 1]);
process.exit(spawnSync(process.execPath, [${JSON.stringify(path.join(repoRoot, "scripts", "cleanup-apps.mjs"))}, ...args], { stdio: "inherit" }).status);
`,
  );
  await writeStub(binDir, "uv", "exit 0");
  await writeStub(binDir, "npm", "echo 10.9.2");
  await writeStub(binDir, "go", "exit 0");
  await writeStub(binDir, "make", 'mkdir -p _output/bin\ncp "$STAND_IN" _output/bin/cage');
  await writeStub(binDir, "iconutil", 'while [ "$1" != -o ]; do shift; done\n: > "$2"');
  await writeStub(
    binDir,
    "xcrun",
    [
      'case "$1" in',
      '  lipo) exec /usr/bin/xcrun "$@" ;;',
      '  swiftc) while [ "$#" -gt 1 ]; do if [ "$1" = -o ]; then cp "$STAND_IN" "$2"; fi; shift; done ;;',
      "esac",
      "exit 0",
    ].join("\n"),
  );
  // FIXTURE_SYNCED leaves a copy as a synced folder does: with Finder
  // information that codesign rejects.
  await writeStub(
    binDir,
    "ditto",
    `/usr/bin/ditto "$@" || exit 1\n[ -z "\${FIXTURE_SYNCED:-}" ] || /usr/bin/xattr -wx com.apple.FinderInfo ${"00".repeat(8)}40${"00".repeat(23)} "$2"`,
  );
  // FIXTURE_REFUSE is an App that no longer verifies once it replaced another.
  await writeStub(
    binDir,
    "codesign",
    [
      "for last; do :; done",
      'if [ "$1" = --verify ] && [ "$last" = "${FIXTURE_REFUSE:-}" ] && ls -d "${last%/*}"/.Cage-publish.*/previous.app > /dev/null 2>&1; then exit 1; fi',
      'exec /usr/bin/codesign "$@"',
    ].join("\n"),
  );
  // FIXTURE_INTERRUPT is Ctrl-C while the new App is about to be moved in.
  await writeStub(
    binDir,
    "node",
    `if [ -n "\${FIXTURE_INTERRUPT:-}" ] && [ "$1" = -e ]; then case "$3" in */.Cage-publish.*/Cage.app) kill -INT "$PPID"; kill -INT $$ ;; esac; fi\nexec ${JSON.stringify(process.execPath)} "$@"`,
  );
  const run = async (version, { args = [], env = {} } = {}) => {
    await writeFile(path.join(checkout, "VERSION"), `${version}\n`);
    const childEnv = { ...process.env, PATH: `${binDir}:/usr/bin:/bin`, HOME: home, TMPDIR: temporary, STAND_IN: standIn, ...env };
    for (const name of ["CAGE_BUILD_OUTPUT", "CAGE_SIGNING_IDENTITY", "CAGE_PROVISIONING_PROFILE", "CC", "GO", "SDKROOT"]) if (!(name in env)) delete childEnv[name];
    return spawnSync(bashPath, ["scripts/build-app.sh", ...args], { cwd: checkout, env: childEnv, encoding: "utf8" });
  };
  // An App that verifies, by its version; null when there is none.
  const published = (app) => {
    if (!existsSync(app)) return null;
    assert.equal(spawnSync("/usr/bin/codesign", ["--verify", "--deep", "--strict", app]).status, 0, `${app} does not verify`);
    return spawnSync("/usr/libexec/PlistBuddy", ["-c", "Print :CageVersion", path.join(app, "Contents/Info.plist")], { encoding: "utf8" }).stdout.trim();
  };
  // Nothing of a finished build stays behind, whether it published or not.
  const assertNoStages = async (...directories) => {
    assert.deepEqual(await readdir(temporary), []);
    for (const directory of directories) assert.deepEqual((await readdir(directory)).filter((name) => name.startsWith(".")), []);
  };
  return { output: path.join(checkout, "_output"), applications: path.join(home, "Applications"), temporary, run, published, assertNoStages };
}

test("build-app.sh signs outside the checkout, then replaces the previous App", { skip: process.platform !== "darwin" }, async (t) => {
  const fx = await publishFixture(t);
  const built = path.join(fx.output, "Cage.app");
  const installed = path.join(fx.applications, "Cage.app");
  for (const version of ["0.1.0", "0.2.0"]) {
    const res = await fx.run(version);
    assert.equal(res.status, 0, res.stderr);
    assert.ok(res.stderr.includes(`${fx.temporary}/cage-app-build.`), res.stderr);
    assert.ok(res.stdout.includes(`Built: ${built}\n`), res.stdout);
    assert.equal(fx.published(built), version);
    await fx.assertNoStages(fx.output);
  }
  // An installed build leaves one launchable copy, and names the one that an
  // interrupted build kept.
  const retained = path.join(fx.applications, ".Cage-publish.Ab12Cd");
  await mkdir(path.join(retained, "previous.app"), { recursive: true });
  const res = await fx.run("0.3.0", { args: ["--install"] });
  assert.equal(res.status, 0, res.stderr);
  assert.ok(res.stdout.includes(`Installed: ${installed}\n`), res.stdout);
  assert.equal(fx.published(installed), "0.3.0");
  assert.equal(fx.published(built), null);
  assert.ok(res.stderr.includes(`keeps a previous application at ${retained}/previous.app\n`), res.stderr);
  await rm(retained, { recursive: true });
  await fx.assertNoStages(fx.output, fx.applications);
});

test("build-app.sh leaves the previous App in place when a build fails or is interrupted", { skip: process.platform !== "darwin" }, async (t) => {
  const fx = await publishFixture(t);
  const built = path.join(fx.output, "Cage.app");
  const installed = path.join(fx.applications, "Cage.app");
  let res = await fx.run("0.1.0");
  assert.equal(res.status, 0, res.stderr);
  res = await fx.run("0.2.0", { env: { FIXTURE_SYNCED: "1" } });
  assert.equal(res.status, 1, res.stderr);
  assert.match(res.stderr, /detritus not allowed[^]*Could not verify the copied application\. .*set CAGE_BUILD_OUTPUT to a local \.app path or use --install/);
  assert.equal(fx.published(built), "0.1.0");
  await fx.assertNoStages(fx.output);

  res = await fx.run("0.1.0", { args: ["--install"] });
  assert.equal(res.status, 0, res.stderr);
  for (const [env, status, signal] of [[{ FIXTURE_REFUSE: installed }, 1, null], [{ FIXTURE_INTERRUPT: "1" }, null, "SIGINT"]]) {
    res = await fx.run("0.2.0", { args: ["--install"], env });
    assert.deepEqual([res.status, res.signal], [status, signal], res.stderr);
    assert.doesNotMatch(res.stdout, /Installed:/);
    assert.equal(fx.published(installed), "0.1.0");
    await fx.assertNoStages(fx.output, fx.applications);
  }
});

test("macos_localize_bundle writes the name and the permission texts in every language of the interface", { skip: process.platform !== "darwin" }, async (t) => {
  const bundle = await mkdtemp(path.join(os.tmpdir(), "cage-localize-"));
  t.after(() => rm(bundle, { recursive: true, force: true }));
  await mkdir(path.join(bundle, "Contents", "Resources"), { recursive: true });
  await writeFile(path.join(bundle, "Contents", "Info.plist"), `<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0"><dict><key>NSLocalNetworkUsageDescription</key><string>The network.</string><key>NSMicrophoneUsageDescription</key><string>The microphone.</string></dict></plist>`);
  const script = 'set -euo pipefail; source scripts/macos-build-env.sh; macos_localize_bundle "$1" "Cage lite" "局域网。"';
  const written = spawnSync(bashPath, ["-c", script, "bash", bundle], { cwd: repoRoot, encoding: "utf8" });
  assert.equal(written.status, 0, written.stderr);
  const strings = (language) => JSON.parse(spawnSync("plutil", ["-convert", "json", "-o", "-", path.join(bundle, "Contents", "Resources", `${language}.lproj`, "InfoPlist.strings")], { encoding: "utf8" }).stdout);
  assert.deepEqual(strings("en"), { CFBundleDisplayName: "Cage lite", NSLocalNetworkUsageDescription: "The network.", NSMicrophoneUsageDescription: "The microphone." });
  const chinese = { CFBundleDisplayName: "Cage lite", NSLocalNetworkUsageDescription: "局域网。", NSMicrophoneUsageDescription: "只在环境里的应用请求录音时使用麦克风。" };
  for (const language of ["zh-Hans", "zh-Hant"]) assert.deepEqual(strings(language), chinese, language);
});
