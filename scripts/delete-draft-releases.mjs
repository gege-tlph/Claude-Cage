// Deletes the drafts an interrupted run left under a release tag. A draft
// makes no Git tag, so checks for the tag do not see it, and commands that
// name the release by tag could pick the old draft instead of the new one.
// Published releases are never touched: one with this tag stops the run.
//
//   GH_TOKEN=... node scripts/delete-draft-releases.mjs <owner/repository> <tag>
import { isMainModule } from "./is-main-module.mjs";

export async function deleteDraftReleases(api, repository, tag, log = console.log) {
  if (!/^[\w.-]+\/[\w.-]+$/.test(repository ?? "")) throw new Error(`Not a repository: ${repository}`);
  if (!/^v\d+\.\d+\.\d+$/.test(tag ?? "")) throw new Error(`Not a release tag: ${tag}`);
  const base = `/repos/${repository}/releases`;
  const found = [];
  // The endpoint for one tag returns only published releases; the list has drafts.
  for (let page = 1; ; page++) {
    const releases = await api("GET", `${base}?per_page=100&page=${page}`);
    found.push(...releases.filter(release => release.tag_name === tag));
    if (releases.length < 100) break;
  }
  if (found.some(release => release.draft !== true)) throw new Error(`${tag} is already published; nothing was deleted.`);
  for (const { id } of found) {
    // Read it again: it may have been published since it was listed.
    const release = await api("GET", `${base}/${id}`);
    if (release.id !== id || release.draft !== true || release.tag_name !== tag) {
      throw new Error(`Release ${id} is no longer a draft of ${tag}; it was not deleted.`);
    }
    await api("DELETE", `${base}/${id}`);
    log(`Deleted the draft of ${tag} that an earlier run left: ID ${id}, created ${release.created_at}, ${release.assets?.length ?? 0} files.`);
  }
  if (!found.length) log(`No earlier draft of ${tag}.`);
  return found.length;
}

async function main() {
  const token = process.env.GH_TOKEN;
  if (!token) throw new Error("Missing release token.");
  const api = async (method, path) => {
    const response = await fetch(`https://api.github.com${path}`, {
      method, redirect: "error", signal: AbortSignal.timeout(60000),
      headers: { authorization: `Bearer ${token}`, accept: "application/vnd.github+json", "X-GitHub-Api-Version": "2022-11-28" },
    });
    if (!response.ok) throw new Error(`GitHub ${method} ${path.split("?")[0]} failed (${response.status}).`);
    return response.status === 204 ? null : response.json();
  };
  await deleteDraftReleases(api, process.argv[2], process.argv[3]);
}

if (isMainModule(import.meta.url)) {
  main().catch(error => { console.error(`::error::${error.message}`); process.exitCode = 1; });
}
