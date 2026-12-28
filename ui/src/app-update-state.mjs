// releaseOnlyVersion is the newer release that has nothing to install here
// (phase "manual"), "" when there is none. It stays that while it is checked
// again and when a check fails: nothing about the release changed, and no
// update of the user's failed.
export function releaseOnlyVersion(known, { phase, latestVersion = "" }) {
  if (phase === "manual") return latestVersion;
  return ["checking", "failed", "waiting"].includes(phase) && latestVersion === known ? known : "";
}
