import { useEffect } from "react";
import { native, nativeAvailable } from "./api";
import { useTranslation } from "./interface-language.mjs";
import { isMac, isWindows } from "./platform.mjs";
import { createTray } from "./tray-state.mjs";

// The Linux shell has no such icon (desktop/native-actions.json).
const tray = createTray((state) => {
  if ((isWindows || isMac) && nativeAvailable()) native("trayState", state).catch(() => {});
});
window.addEventListener("cage-tray-state", () => tray.repeat());

// The page holds the tray, on Mac the menu bar icon, while state is set
// (tray-state.mjs); null while another page is up. status and network are
// catalog keys.
export function useTrayState(state) {
  const tr = useTranslation();
  const text = state ? JSON.stringify({ ...state, status: tr(state.status || ""), network: tr(state.network || "") }) : "";
  useEffect(() => (text ? tray.hold(JSON.parse(text)) : undefined), [text]);
}

// For a page that is not a function component.
export function TrayPage({ state }) {
  useTrayState(state);
  return null;
}
