import { useCallback, useEffect, useRef, useState } from "react";
import { api } from "./api";
import { useWindowVisibility } from "./window-visibility";

const POLL_MS = 5000;
const NOTHING = { running: {}, openings: {} };

// Which plugin desktop applications run (keys plugin/app), and the openings
// under way or failed (app-page-failure.mjs windowOpening), for their entries
// in the sidebar: read every 5 seconds while the environment is up and the window
// shows, at once on refresh(), and set by an application's own page as it
// reads its state (set). Nothing runs while the environment is down.
export function useDesktopAppsRunning(keys, environmentUp) {
  const windowVisible = useWindowVisibility();
  const [shown, setShown] = useState(NOTHING);
  const [revision, setRevision] = useState(0);
  const list = keys.join(",");
  const asked = useRef(0);
  useEffect(() => {
    if (!environmentUp) { setShown(NOTHING); return; }
    if (!list || !windowVisible) return;
    let disposed = false, timer;
    const read = async () => {
      const id = ++asked.current;
      try {
        const value = await api("/desktop-apps/running?apps=" + encodeURIComponent(list));
        if (!disposed && id === asked.current && value && typeof value === "object") {
          const { openings = {}, ...running } = value;
          setShown({ running, openings });
        }
      } catch {
        // The entries keep what they showed; the next read tries again.
      }
      if (!disposed) timer = setTimeout(read, POLL_MS);
    };
    read();
    return () => { disposed = true; clearTimeout(timer); };
  }, [list, environmentUp, windowVisible, revision]);
  const refresh = useCallback(() => setRevision((n) => n + 1), []);
  const set = useCallback((key, value, opening = null) => {
    asked.current++;
    setShown(({ running, openings }) => ({ running: { ...running, [key]: value }, openings: { ...openings, [key]: opening } }));
  }, []);
  return { ...shown, refresh, set };
}
