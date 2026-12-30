import { withHttps } from "./web-address.mjs";

// The Ferry address as typed or pasted: a bare host is an HTTPS address, and
// of a page's address or of Ferry's own subscription link
// (<address>/sub/<token>?f=cage) only the address stays.
export const ferryAddress = (value) => {
  const text = withHttps(value);
  try {
    const u = new URL(text);
    const path = u.pathname.replace(/\/sub\/[^/]*\/?$/, "").replace(/\/+$/, "");
    return u.search || u.hash || path !== u.pathname.replace(/\/+$/, "") ? `${u.origin}${path}` : text;
  } catch {
    return text;
  }
};

// Ferry's own subscription is the exits, not a relay. Before sign-in it shows
// as the Ferry address's host, or Ferry's /sub/<token>?f=cage; after it the
// backend compares with the subscription Ferry sent (ferryRelayIsFerry).
export const ferryOwnLink = (value, server) => {
  try {
    const u = new URL(value.trim());
    let ferryHost = "";
    try { ferryHost = new URL(server.trim()).host.toLowerCase(); } catch { /* no address yet */ }
    return u.host.toLowerCase() === ferryHost || /^\/sub\/[^/]+\/?$/.test(u.pathname) && u.searchParams.get("f") === "cage";
  } catch {
    return false;
  }
};
