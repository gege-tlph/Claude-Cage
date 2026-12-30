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

// The setup code Ferry's console gives an administrator to send: one line,
// "ferry1_" and the base64url of {"s": Ferry address, "u": user name,
// "p": password, "r": relay subscription}, r optional. It is only encoded:
// whoever has it can sign in. Found also among other words, or where a chat
// broke the line. null when there is none; { broken: true } when it was not
// copied whole.
const CODE = /ferry1_([A-Za-z0-9_-]+)/;
export const ferryConfig = (text) => {
  const typed = String(text ?? "");
  const code = [typed, typed.replace(/\s+/g, "")].map((value) => value.match(CODE)?.[1]).filter(Boolean);
  for (const part of code) {
    try {
      const bytes = Uint8Array.from(atob(part.replaceAll("-", "+").replaceAll("_", "/")), (char) => char.charCodeAt(0));
      const { s, u, p, r } = JSON.parse(new TextDecoder("utf-8", { fatal: true }).decode(bytes));
      const found = Object.fromEntries(Object.entries({ server: s, username: u, password: p, relay: r }).filter(([, value]) => typeof value === "string" && value && value.length <= 2048));
      if (found.server) found.server = ferryAddress(found.server);
      if (Object.keys(found).length) return found;
    } catch { /* cut short */ }
  }
  return code.length ? { broken: true } : null;
};
