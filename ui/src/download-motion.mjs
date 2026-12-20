// What the 下载 button's motion follows (browser-downloads.jsx
// useDownloadMotion, DownloadRing).

export const busyDownload = (item) => item.state === "downloading" || item.state === "saving";

// downloadShare: the part of the running downloads received, 0 to 1; a file
// being saved here counts as received. null while a size is unknown.
export function downloadShare(items) {
  let received = 0, total = 0;
  for (const item of items) {
    if (item.state === "saving") {
      received += item.totalBytes > 0 ? item.totalBytes : 0;
      total += item.totalBytes > 0 ? item.totalBytes : 0;
      continue;
    }
    if (!(item.totalBytes > 0)) return null;
    received += Math.min(Math.max(item.receivedBytes || 0, 0), item.totalBytes);
    total += item.totalBytes;
  }
  return total > 0 ? received / total : 1;
}

// downloadMoments: what changed between two readings of the list (id ->
// state): started, a download new to it; saved, one that ran and is saved.
export function downloadMoments(before, after) {
  let started = false, saved = false;
  for (const [id, state] of after) {
    const was = before.get(id);
    if (busyDownload({ state }) && was === undefined) started = true;
    if (state === "saved" && busyDownload({ state: was })) saved = true;
  }
  return { started, saved };
}
