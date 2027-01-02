// The plugin market page's list state, from the host's answers
// (internal/workbench host_market_cache.go).

// MARKET_POLLS: how many times the page asks again while the host says a
// newer list is being read.
export const MARKET_POLLS = 20;

// marketQuery: 刷新 reads the list now; asking again only waits for the read
// the host said runs and never starts another.
export function marketQuery(fresh, polling) {
  return fresh ? "?refresh=1" : polling ? "?poll=1" : "";
}

// marketAnswer is the page's state after an answer and whether to ask again:
// while the host still reads, up to MARKET_POLLS times. After the last time
// 刷新 stops turning even if the host still reads.
export function marketAnswer(value, tries) {
  const again = Boolean(value?.refreshing) && tries < MARKET_POLLS;
  return { market: { ...value, refreshing: again, loading: false, loaded: true }, again };
}

// marketRequestFailed: the request itself failed; the list shown stays,
// nothing turns, and the page tells of this failure, not of an earlier read.
export function marketRequestFailed(previous, error) {
  const missing = error?.status === 404;
  return { ...previous, loading: false, loaded: true, refreshing: false, missing, failure: undefined, error: missing ? "" : error?.message };
}

// marketKept says which list the page still shows after a failed read: the
// one read at fetched, or none yet.
export function marketKept(fetched, tr, locale) {
  const time = fetched ? new Date(fetched) : null;
  return time && !Number.isNaN(time.getTime()) ? tr("（保留 {0} 的列表）", time.toLocaleString(locale)) : tr("（还没有列表）");
}

// marketOffer is a market entry as the pages use it, where source says which
// list it came from. The entry's own source, the open source project it is
// built on, becomes upstream.
export function marketOffer(item, downloads = 0) {
  return { ...item, ...(downloads > 0 ? { downloads } : {}), upstream: item.source, source: "market" };
}
