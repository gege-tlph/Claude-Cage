import assert from "node:assert/strict";
import { readFile } from "node:fs/promises";
import test from "node:test";
import { deleteDraftReleases } from "./delete-draft-releases.mjs";

const repository = "example/app";

// GitHub's list and single-release endpoints over an in-memory list.
function github(releases, onRead = () => {}) {
  const deleted = [];
  const api = async (method, path) => {
    const url = new URL(path, "https://api.invalid");
    const id = Number(url.pathname.match(/\/releases\/(\d+)$/)?.[1]);
    if (method === "GET" && !id) {
      const page = Number(url.searchParams.get("page"));
      return structuredClone(releases.slice((page - 1) * 100, page * 100));
    }
    const release = releases.find(item => item.id === id);
    if (method === "GET") { onRead(release); return structuredClone(release); }
    assert.equal(method, "DELETE");
    deleted.push(id);
    return null;
  };
  return { api, deleted };
}
const release = (id, tag_name, draft) => ({ id, tag_name, draft, created_at: "2026-01-01T00:00:00Z", assets: [{}] });

test("every draft of the tag is deleted and named, other releases stay", async () => {
  // The older draft sits behind the first page.
  const others = Array.from({ length: 100 }, (_, index) => release(index + 100, `v0.${index}.0`, index % 2 === 0));
  const { api, deleted } = github([release(1, "v1.2.3", true), ...others, release(2, "v1.2.3", true), release(3, "v1.2.30", true)]);
  const lines = [];
  assert.equal(await deleteDraftReleases(api, repository, "v1.2.3", line => lines.push(line)), 2);
  assert.deepEqual(deleted, [1, 2]);
  assert.equal(lines.length, 2);
  assert.match(lines[0], /v1\.2\.3.*ID 1/);
});

test("a published release with the tag stops the run before anything is deleted", async () => {
  const { api, deleted } = github([release(1, "v1.2.3", true), release(2, "v1.2.3", false)]);
  await assert.rejects(deleteDraftReleases(api, repository, "v1.2.3", () => {}), /already published/);
  assert.deepEqual(deleted, []);
});

test("a draft published after it was listed is kept", async () => {
  const { api, deleted } = github([release(1, "v1.2.3", true)], item => { item.draft = false; });
  await assert.rejects(deleteDraftReleases(api, repository, "v1.2.3", () => {}), /no longer a draft/);
  assert.deepEqual(deleted, []);
});

test("without a draft nothing is deleted, and an empty tag is refused", async () => {
  const { api, deleted } = github([release(1, "v1.2.2", false), release(2, "", true)]);
  assert.equal(await deleteDraftReleases(api, repository, "v1.2.3", () => {}), 0);
  await assert.rejects(deleteDraftReleases(api, repository, "", () => {}), /Not a release tag/);
  assert.deepEqual(deleted, []);
});

test("the release workflow removes leftover drafts before it creates its own", async () => {
  const workflow = await readFile(new URL("../.github/workflows/cage-lite-release.yml", import.meta.url), "utf8");
  const cleanup = workflow.indexOf("node scripts/delete-draft-releases.mjs");
  assert.ok(cleanup > 0 && cleanup < workflow.indexOf("gh release create"));
});
