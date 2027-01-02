import { useEffect, useRef, useState } from "react";
import { native, nativeAvailable } from "./api.js";
import { isRemoteClient } from "./client-context.mjs";
import { isMac } from "./platform.mjs";

// What macOS itself has to allow before a plugin on this computer can see the
// screen or use the keyboard and mouse, in the order its guide asks for it
// (desktop/PermissionGuide.swift). Other systems have no such list.
const guarded = ["input", "screen"];
export const systemPermissionNames = { input: "辅助功能", screen: "录屏" };

export const neededSystemPermissions = (plugin, platform) =>
  platform === "darwin" && plugin && plugin.enabled !== false && plugin.kind !== "guest"
    ? guarded.filter((name) => plugin.permissions?.includes(name)) : [];

// Unknown is not missing: an older App does not answer.
export const missingSystemPermissions = (needed, allowed) => needed.filter((name) => allowed?.[name] === false);

// A program keeps the answer about Accessibility it got first: one that ran
// before has to start again. The screen needs nothing (both tried on macOS 26).
export const needsNewStart = (before, now) => before?.input === false && now?.input === true;

// The answer of macOS, read when the page opens, also behind another window,
// then when the window is used again and when the guide reports one; null where
// there is nothing to ask.
export function useSystemPermissions(needed) {
  const [allowed, setAllowed] = useState(null);
  const asks = needed.length > 0 && isMac && !isRemoteClient() && nativeAvailable();
  useEffect(() => {
    if (!asks) { setAllowed(null); return undefined; }
    let gone = false;
    const take = (value) => { if (!gone && value && typeof value === "object") setAllowed((old) => (guarded.every((name) => old?.[name] === value[name]) ? old : value)); };
    const ask = () => { native("hostPermissions", { operation: "status" }).then(take, () => {}); };
    // The event tells of both: used again, and left.
    const used = () => { if (window.cageWindowFocused !== false) ask(); };
    const told = (event) => take(event.detail);
    ask();
    window.addEventListener("cage-window-focus", used);
    window.addEventListener("cage-host-permissions", told);
    return () => { gone = true; window.removeEventListener("cage-window-focus", used); window.removeEventListener("cage-host-permissions", told); };
  }, [asks]);
  return allowed;
}

export const guideSystemPermissions = (needs, plugin) => native("hostPermissions", { operation: "guide", needs, plugin });

// macOS may quit the App and open it again for a permission. open(name) is
// then called with the plugin the guide was for, once the plugins are there.
export function useGuideReturn(ready, open) {
  const asked = useRef(false);
  useEffect(() => {
    if (!ready || asked.current || !isMac || isRemoteClient() || !nativeAvailable()) return;
    asked.current = true;
    native("hostPermissions", { operation: "return" }).then((name) => { if (name && typeof name === "string") open(name); }, () => {});
  }, [ready]);
}
