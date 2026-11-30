import React, { useEffect, useState, useSyncExternalStore } from "react";
import { PanelLeftClose, PanelLeftOpen } from "lucide-react";
import { CageLogo } from "./cage-logo.jsx";
import { ProductName } from "./product-name.jsx";
import { useTranslation } from "./interface-language.mjs";
import "./window-controls.css";

// The Windows App can draw the window without its system title bar
// (<html data-window-frame="custom">). The app then draws its own: one slim
// row in the sidebar's colour, so title bar and sidebar read as one frame and
// the page sits in it as a sheet. The page's own top rows stay as they are;
// the window's buttons live in this row, apart from the page's own ✕.

export function customWindowFrame() {
  return typeof document !== "undefined" && document.documentElement.dataset.windowFrame === "custom";
}

// The Windows App draws the window buttons itself, over this row: Windows 11
// offers snap layouts only on a native maximize button (desktop/windows/
// WindowFrame.cs). The row keeps their space; the page's own stay hidden.
function nativeWindowButtons() {
  return customWindowFrame() && document.documentElement.dataset.windowButtons === "native";
}

function windowCommand(operation, detail = {}) {
  const native = window.webkit?.messageHandlers?.cage;
  if (!native) return;
  Promise.resolve(native.postMessage({ action: "windowControl", operation, ...detail })).catch(() => {});
}

// How many workbench title bars are mounted (0 or 1). Pages without one
// (sign-in, first run) get a bare drag row from WindowFrameHost instead.
let mountedTitleBars = 0;
const titleBarListeners = new Set();
function changeTitleBars(delta) {
  mountedTitleBars += delta;
  titleBarListeners.forEach((listener) => listener());
}
function subscribeTitleBars(listener) {
  titleBarListeners.add(listener);
  return () => titleBarListeners.delete(listener);
}

// A CSS colour variable as #rrggbb, for the native window buttons' surface.
function cssColor(name) {
  if (!document.body) return "";
  const probe = document.createElement("span");
  probe.style.display = "none";
  probe.style.color = `var(${name})`;
  document.body.append(probe);
  const value = getComputedStyle(probe).color;
  probe.remove();
  const hex = (parts) => "#" + parts.map((part) => Math.round(Math.min(255, Math.max(0, part))).toString(16).padStart(2, "0")).join("");
  const rgb = value.match(/^rgba?\(\s*([\d.]+)[,\s]+([\d.]+)[,\s]+([\d.]+)/);
  if (rgb) return hex(rgb.slice(1, 4).map(Number));
  const srgb = value.match(/^color\(srgb\s+([\d.]+)\s+([\d.]+)\s+([\d.]+)/);
  return srgb ? hex(srgb.slice(1, 4).map((part) => Number(part) * 255)) : "";
}

// Mounted once at the root, around every page. Tells the Windows App that
// the page has its title bar row and which colours lie under the window
// buttons: the workbench's row (--chrome), or the page background where only
// the bare drag row is drawn (--paper). Theme changes report again.
export function WindowFrameHost() {
  const enabled = nativeWindowButtons();
  const titleBars = useSyncExternalStore(subscribeTitleBars, () => mountedTitleBars, () => 0);
  useEffect(() => (enabled ? () => windowCommand("titlebar", { present: false }) : undefined), [enabled]);
  useEffect(() => {
    if (!enabled) return undefined;
    let frame = 0;
    const report = () => {
      cancelAnimationFrame(frame);
      frame = requestAnimationFrame(() => windowCommand("titlebar", {
        present: true,
        surface: cssColor(titleBars > 0 ? "--chrome" : "--paper"),
        ink: cssColor("--ink"),
      }));
    };
    report();
    const observer = new MutationObserver(report);
    observer.observe(document.documentElement, { attributes: true, attributeFilter: ["style", "class", "data-theme", "data-preset"] });
    return () => { observer.disconnect(); cancelAnimationFrame(frame); };
  }, [enabled, titleBars]);
  if (!customWindowFrame() || titleBars > 0) return null;
  return <div className="titlebar-bare" aria-hidden="true" />;
}

export function TitleBar({ home, onHome, collapsed, onToggleSidebar, sidebarWidth, settingsOpen }) {
  const tr = useTranslation();
  const enabled = customWindowFrame();
  const [maximized, setMaximized] = useState(false);
  useEffect(() => {
    if (!enabled) return undefined;
    const change = (event) => setMaximized(Boolean(event.detail?.maximized));
    window.addEventListener("cage-window-state", change);
    return () => window.removeEventListener("cage-window-state", change);
  }, [enabled]);
  useEffect(() => {
    if (!enabled) return undefined;
    changeTitleBars(1);
    return () => changeTitleBars(-1);
  }, [enabled]);
  if (!enabled) return null;
  // The sidebar's top row (logo → home, collapse) moves up here whole; while
  // the sidebar is open it spans its width, as it did there. Buttons are left
  // out of the drag region, so the logo still opens home on a click.
  // Dragging, double-click to maximize and the right-click system menu come
  // from WebView2 itself (app-region: drag), as on a system title bar.
  return <header className="titlebar" style={sidebarWidth ? { "--sidebar-width": `${sidebarWidth}px` } : undefined}>
    {/* While settings is open its own ‹ and 设置 are drawn into this slot
        (settings.jsx); the workbench's logo row steps aside. */}
    <div id="titlebar-slot" className="titlebar-slot" />
    {!settingsOpen && <div className={`titlebar-start${collapsed ? " collapsed" : ""}`}>
      <button type="button" className={`sidebar-brand titlebar-brand ${home ? "selected" : ""}`} onClick={onHome}
        aria-label={tr("工作台")} aria-current={home ? "page" : undefined} title={tr("工作台")}>
        <CageLogo className="brand-logo" />
        <ProductName />
      </button>
      <button type="button" className="icon-button titlebar-sidebar-toggle" onClick={onToggleSidebar}
        aria-label={collapsed ? tr("展开侧栏") : tr("收起侧栏")} title={collapsed ? tr("展开侧栏") : tr("收起侧栏")}>
        {collapsed ? <PanelLeftOpen size={16} /> : <PanelLeftClose size={16} />}
      </button>
    </div>}
    <div className="titlebar-drag" />
    <div className="window-controls" role="group" aria-label={tr("窗口")}>
      <button type="button" aria-label={tr("最小化")} title={tr("最小化")} onClick={() => windowCommand("minimize")}>
        <svg viewBox="0 0 10 10" aria-hidden="true"><path d="M0 5.5h10" /></svg>
      </button>
      <button type="button" aria-label={maximized ? tr("还原") : tr("最大化")} title={maximized ? tr("还原") : tr("最大化")}
        onClick={() => windowCommand(maximized ? "restore" : "maximize")}>
        {maximized
          ? <svg viewBox="0 0 10 10" aria-hidden="true"><path d="M2.5 2.5V.5h7v7h-2M.5 2.5h7v7h-7z" /></svg>
          : <svg viewBox="0 0 10 10" aria-hidden="true"><path d="M.5.5h9v9h-9z" /></svg>}
      </button>
      <button type="button" className="window-close" aria-label={tr("关闭")} title={tr("关闭")} onClick={() => windowCommand("close")}>
        <svg viewBox="0 0 10 10" aria-hidden="true"><path d="M.5.5l9 9M9.5.5l-9 9" /></svg>
      </button>
    </div>
  </header>;
}
