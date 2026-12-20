import { createHash } from "node:crypto";
import { realpathSync } from "node:fs";
import { readFile, readdir, stat, writeFile } from "node:fs/promises";
import { join, resolve } from "node:path";
import { fileURLToPath } from "node:url";
import { spawnSync } from "node:child_process";

const defaultDirectory = fileURLToPath(new URL("../../internal/workbench/web/", import.meta.url));

// WebView2 draws no blur for -webkit-backdrop-filter alone. The minifier
// keeps only the last of the two when a rule lists the prefixed one after
// backdrop-filter, so the built rule loses the one WebView2 reads. Returns
// the first such rule's body, or "".
export function prefixedBlurOnly(css) {
  for (const [, body] of css.matchAll(/\{([^{}]*)\}/g)) {
    const names = body.split(";").map((declaration) => declaration.split(":")[0].trim().toLowerCase());
    if (names.includes("-webkit-backdrop-filter") && !names.includes("backdrop-filter")) return body.trim().slice(0, 160);
  }
  return "";
}

export async function verifyBuild(directory = defaultDirectory) {
  const files = {};
  async function inspect(relative = "") {
    for (const entry of await readdir(join(directory, relative), { withFileTypes: true })) {
      const name = [relative, entry.name].filter(Boolean).join("/");
      if (entry.isDirectory()) { await inspect(name); continue; }
      if (name === "README" || name === "build-integrity.json") continue;
      const bytes = await readFile(join(directory, name));
      if (bytes.length === 0) throw new Error(`Empty build resource: ${name}`);
      if (/\.(?:js|css|html)$/.test(name)) {
        if (bytes.includes(0)) throw new Error(`NUL bytes in build resource: ${name}`);
        if (name.endsWith(".css")) {
          const rule = prefixedBlurOnly(bytes.toString("utf8"));
          if (rule) throw new Error(`Blur without backdrop-filter in build resource: ${name} (only -webkit-backdrop-filter, which WebView2 ignores): ${rule}`);
        }
        if (name.endsWith(".js")) {
          const parsed = spawnSync(process.execPath, ["--check", "--input-type=module"], { input: bytes, encoding: "utf8" });
          if (parsed.error) throw parsed.error;
          if (parsed.status !== 0) throw new Error(`Invalid JavaScript build resource: ${name}\n${parsed.stderr}`);
        }
      }
      files[name] = createHash("sha256").update(bytes).digest("hex");
    }
  }
  await inspect();
  for (const entry of ["index.html", "mobile.html"]) {
    const html = await readFile(join(directory, entry), "utf8");
    const scripts = [...html.matchAll(/<script\b[^>]*\bsrc=["']([^"']+)["']/gi)];
    if (!scripts.length) throw new Error(`Missing entry script: ${entry}`);
    for (const match of html.matchAll(/<(?:script|link)\b[^>]*\b(?:src|href)=["']([^"']+)["']/gi)) {
      const url = new URL(match[1], "http://cage.local/" + entry);
      if (url.origin !== "http://cage.local") throw new Error(`External build resource: ${match[1]}`);
      const resource = decodeURIComponent(url.pathname).slice(1);
      if (!files[resource] || !(await stat(join(directory, resource))).isFile()) throw new Error(`Missing build resource: ${resource}`);
    }
  }
  await writeFile(join(directory, "build-integrity.json"), JSON.stringify({ version: 1, files }, null, 2) + "\n");
  return Object.keys(files).length;
}

// Node reports the entry module by its real path; compare real paths so symlinked checkouts still run.
if (process.argv[1] && realpathSync(resolve(process.argv[1])) === realpathSync(fileURLToPath(import.meta.url))) {
  const count = await verifyBuild(process.argv[2] ? resolve(process.argv[2]) : defaultDirectory);
  console.log(`Verified ${count} frontend build resources.`);
}
