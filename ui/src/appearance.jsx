import React, {
  createContext,
  useContext,
  useEffect,
  useMemo,
  useRef,
  useState,
} from "react";
import { api, native, nativeAvailable } from "./api";
import { useAccount } from "./account";
import { isMac } from "./platform.mjs";
import { holidayTheme, holidayVariables, todaysHoliday } from "./holiday.mjs";
import {
  appearanceSurface,
  defaultAppearance,
  normalizeAppearance,
  presetInfo,
  themeVariables,
} from "./appearance-state.mjs";

const AppearanceContext = createContext(null);
export const useAppearance = () => useContext(AppearanceContext);
export function AppearanceProvider({ children }) {
  const [appearance, setAppearance] = useState(() => {
    try {
      return normalizeAppearance(
        JSON.parse(localStorage.getItem("cage-appearance")) ||
          defaultAppearance,
      );
    } catch {
      return defaultAppearance;
    }
  });
  const [systemDark, setSystemDark] = useState(
    matchMedia("(prefers-color-scheme: dark)").matches,
  );
  const [systemReduced, setSystemReduced] = useState(
    matchMedia("(prefers-reduced-motion: reduce)").matches,
  );
  const [loading, setLoading] = useState(true),
    [saving, setSaving] = useState(false),
    [error, setError] = useState("");
  const revision = useRef(0),
    queue = useRef(Promise.resolve()),
    current = useRef(appearance);
  const variant =
    appearance.mode === "system"
      ? systemDark
        ? "dark"
        : "light"
      : appearance.mode;
  // Today's holiday, or none while the holiday theme is off; looked at again
  // every minute, so an app left open changes when the day does.
  const [today, setToday] = useState(todaysHoliday);
  useEffect(() => {
    const timer = setInterval(() => setToday(todaysHoliday()), 60000);
    return () => clearInterval(timer);
  }, []);
  const holiday = appearance.holidayTheme === false ? "" : today;
  const chosen = appearance[variant + "Theme"];
  // The accessibility themes keep their own colours; the home page still
  // shows the holiday.
  const colours = presetInfo[chosen?.preset]?.group === "无障碍" ? "" : holiday;
  const theme = useMemo(() => holidayTheme(chosen, colours, variant), [chosen, colours, variant]);
  current.current = appearance;
  useEffect(() => {
    let live = true;
    const load = () =>
      api("/appearance")
        .then((value) => {
          if (live) {
            setAppearance(normalizeAppearance(value));
            localStorage.setItem("cage-appearance", JSON.stringify(value));
          }
        })
        .catch((e) => {
          if (live) setError(e.message);
        })
        .finally(() => {
          if (live) setLoading(false);
        });
    if (location.hash)
      window.addEventListener("cage-session-ready", load, { once: true });
    else load();
    const dark = matchMedia("(prefers-color-scheme: dark)"),
      reduced = matchMedia("(prefers-reduced-motion: reduce)");
    const onDark = () => setSystemDark(dark.matches),
      onReduced = () => setSystemReduced(reduced.matches);
    dark.addEventListener("change", onDark);
    reduced.addEventListener("change", onReduced);
    return () => {
      live = false;
      window.removeEventListener("cage-session-ready", load);
      dark.removeEventListener("change", onDark);
      reduced.removeEventListener("change", onReduced);
    };
  }, []);
  useEffect(() => {
    const root = document.documentElement;
    const variables = themeVariables(theme, variant);
    // On a holiday the interface takes its colours (holiday.mjs).
    Object.assign(variables, holidayVariables(variables, colours, variant));
    if (colours) root.dataset.holiday = colours;
    else delete root.dataset.holiday;
    for (const [key, value] of Object.entries(variables))
      root.style.setProperty(key, value);
    root.style.setProperty("--ui-font-size", appearance.uiFontSize + "px");
    root.style.setProperty("--code-font-size", appearance.codeFontSize + "px");
    root.style.setProperty(
      "--control-cursor",
      appearance.pointerCursors ? "pointer" : "default",
    );
    const surface = appearanceSurface({
      isMac,
      opaqueWindows: theme.opaqueWindows,
      fontSmoothing: appearance.fontSmoothing,
    });
    root.dataset.theme = variant;
    root.dataset.preset = theme.preset || "custom";
    root.dataset.translucent = String(surface.translucent);
    root.dataset.fontSmoothing = String(surface.fontSmoothing);
    root.dataset.reducedMotion = String(
      appearance.reducedMotion === "on" ||
        (appearance.reducedMotion === "system" && systemReduced),
    );
    root.style.colorScheme = variant;
    if (nativeAvailable())
      native("appearance", {
        mode: appearance.mode,
        variant,
        background: variables["--sidebar"],
        foreground: variables["--sidebar-ink"],
        menuBackground: variables["--chrome"],
        menuForeground: variables["--ink"],
        muted: variables["--muted"],
        border: variables["--line"],
        hover: variables["--hover"],
        selected: variables["--selected"],
        danger: variables["--danger"],
        translucent: surface.translucent,
      }).catch(() =>
        setError("外观已应用到工作台，原生窗口未能同步，请重新打开 Cage lite。"),
      );
  }, [appearance, theme, colours, variant, systemReduced]);
  // A start under the lock: the backend refuses the sync (423) until the
  // account is open, so it goes again at each unlock (test build, 12-13: the
  // environment stayed light under a dark workbench).
  const unlocked = Boolean(useAccount()?.account?.unlocked);
  useEffect(() => {
    if (loading || !appearance.syncGuestTheme || !unlocked) return;
    let cancelled = false;
    queue.current.catch(() => {}).then(() => {
      if (!cancelled && current.current.syncGuestTheme)
        api("/appearance/guest-theme", { variant }).catch(() => {});
    });
    return () => {
      cancelled = true;
    };
  }, [loading, appearance.syncGuestTheme, variant, unlocked]);
  const update = (next) => {
    next = normalizeAppearance(
      typeof next === "function" ? next(current.current) : next,
    );
    current.current = next;
    setAppearance(next);
    setSaving(true);
    setError("");
    const id = ++revision.current;
    queue.current = queue.current
      .catch(() => {})
      .then(async () => {
        if (id !== revision.current) return;
        try {
          await api("/appearance", next);
          localStorage.setItem("cage-appearance", JSON.stringify(next));
          if (id === revision.current) setSaving(false);
          return true;
        } catch (e) {
          if (id === revision.current) {
            setError(e.message);
            setSaving(false);
          }
          return false;
        }
      });
    return queue.current;
  };
  return (
    <AppearanceContext.Provider
      value={{
        appearance,
        theme,
        holiday,
        variant,
        loading,
        saving,
        error,
        update,
        retry: () => update(current.current),
      }}
    >
      {children}
    </AppearanceContext.Provider>
  );
}
