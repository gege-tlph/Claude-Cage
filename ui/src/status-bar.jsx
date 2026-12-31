// The status bar's own parts (notes/ui-demo-2026-12-07).
// Fixed items keep their place at both ends; items that come and go sit
// together between the message and the right-hand fixed items, so they take
// the message's room and push no fixed button. What does not fit folds away;
// a right click on the bar lists it and chooses what the bar shows. The bar only carries reminders
// that outlive the page where they arose (待重启, host mode, a failure).
import React, { useLayoutEffect, useState, useSyncExternalStore } from "react";
import { ChevronUp, Eye, EyeOff, Play, RefreshCw, Settings2, TerminalSquare, Undo2, ZapOff } from "lucide-react";
import { restartSettingNames } from "./restart-pending.mjs";
import { gpuStalled, subscribeGpuStall } from "./gpu-stall.mjs";
import { useTranslation } from "./interface-language.mjs";
import { PopupMenu, MenuGroup, SwitchItem } from "./popup-menu";
import { EnvironmentShield } from "./environment-shield";
import { NetworkSpeed } from "./network-speed";
import { NetworkLatency } from "./network-latency";
import { PressIcon } from "./press-icon.jsx";
import { FerryWays } from "./paused-network";
import { anthropicLabel, anthropicReason } from "./anthropic-state.mjs";
import "./status-parts.css";

const ITEMS_KEY = "cage-status-items";
// Items the bar can show. The exit's place is not among them: it sits in the
// network item, folds last when space runs out and is
// never masked (the mask hides addresses only, 12-08).
// Latency and speed live in the network popup; a switch pins either to the bar.
export const STATUS_ITEM_DEFAULTS = { latency: false, speed: false, clock: true, audio: true };
const ITEM_NAMES = { latency: "延迟", speed: "网速", clock: "环境时间", audio: "声音" };

export function useStatusItems() {
  const [items, setItems] = useState(() => {
    try { return { ...STATUS_ITEM_DEFAULTS, ...JSON.parse(localStorage.getItem(ITEMS_KEY) || "{}") }; } catch { return STATUS_ITEM_DEFAULTS; }
  });
  const set = (key, on) => setItems(current => {
    const next = { ...current, [key]: on };
    try { localStorage.setItem(ITEMS_KEY, JSON.stringify(next)); } catch { /* private window */ }
    return next;
  });
  return [items, set];
}

// UDPMark: a U in a box beside the exit's address while the environment's
// UDP leaves from that exit too. Nothing shows on TCP alone.
function UDPMark() {
  const tr = useTranslation();
  const name = tr("UDP 已启用");
  return <span className="status-udp-mark" role="img" aria-label={name} title={name}>
    <svg viewBox="0 0 10 10" aria-hidden="true">
      <rect x="0.5" y="0.5" width="9" height="9" rx="1.8" />
      <path d="M3.3 2.8v2.6a1.7 1.7 0 0 0 3.4 0V2.8" />
    </svg>
  </span>;
}

// NetworkChip: 「外网已放行 · 美国 · 洛杉矶 ⌃」, its shield warning while
// the network is open but unwell (加密 DNS 不可用). The place drops when it does
// not fit; the privacy mask leaves it (it hides addresses only). The popup
// holds the exit (address, then place), the time zone, the latency and the
// speed. The mask itself stays in the bar (PrivacyMaskButton). On an open
// network whose line does not reach Anthropic, that takes the place's place.
// paused: the user paused the network. No place then, and the popup starts
// with 恢复外网 (onResume; resumeHeld: why it waits), the pause's time beside it.
// ferry: it is paused because this computer was signed out of Ferry: the two
// ways on from there (FerryWays) instead.
// outage: the network closed by itself: { reason: { short, full }, line }, why in a
// few words and when it is checked again, at the top of the popup. No place either; the bar's item
// stays as it is until the network opens. stopped: there is no network.
export function NetworkChip({ label, healthy, warning, paused, outage = null, stopped = false, pausedAt, resumeHeld, onResume, place, anthropic, exitLines, timezone, timezoneAuto, udpOpen, speedEnabled, rates, latencyEnabled, latencySample, onSafety, onNetworkSettings, onRegionSettings, ferry = null }) {
  const tr = useTranslation();
  const [anchor, setAnchor] = useState(null);
  const close = (then) => () => { setAnchor(null); then(); };
  const anthropicState = anthropicLabel(anthropic, tr);
  const unreachable = anthropic?.state === "unreachable";
  return <>
    <button className="status-network" aria-haspopup="dialog" aria-expanded={Boolean(anchor)}
      onClick={event => setAnchor(anchor ? null : event.currentTarget)}>
      <EnvironmentShield size={14} healthy={healthy} warning={warning} paused={paused} outage={Boolean(outage)} label={label} />
      {/* Unless healthy the shield is called what this says. */}
      <span className="status-network-state" aria-hidden={healthy ? undefined : true}>{label}</span>
      {unreachable
        ? <span className="status-network-anthropic" title={anthropicReason(anthropic, tr)}>· Anthropic {anthropicState}</span>
        : !paused && !outage && !stopped && place && <span className="status-network-place" data-fold="4" data-fold-key="location">· {place}</span>}
      <ChevronUp size={12} className="status-network-chevron" aria-hidden="true" />
    </button>
    {anchor && <PopupMenu anchor={anchor} role="dialog" label={tr("网络")} className="status-network-menu" align="center" onClose={() => setAnchor(null)}>
      {ferry && <>
        <FerryWays menu note={pausedAt} ferry={{ onSignIn: close(ferry.onSignIn), onChangeRelay: close(ferry.onChangeRelay) }} />
        <div className="status-menu-sep" />
      </>}
      {paused && !ferry && <>
        {/* The state it changes is the button's own: the focus goes back there. */}
        <button type="button" className="popup-menu-item status-resume" disabled={Boolean(resumeHeld)} title={resumeHeld ? tr(resumeHeld) : undefined}
          onClick={() => { anchor.focus(); setAnchor(null); onResume(); }}>
          <Play size={14} /><span><span>{tr("恢复外网")}</span>{pausedAt && <small>{pausedAt}</small>}</span>
        </button>
        <div className="status-menu-sep" />
      </>}
      {outage && <>
        <div className="status-outage">
          <EnvironmentShield size={14} outage label={label} />
          <span><strong title={outage.reason.full || undefined}>{outage.reason.short}</strong>{outage.line && <small>{outage.line}</small>}</span>
        </div>
        <div className="status-menu-sep" />
      </>}
      <MenuGroup label={tr("网络")}>
        <div className="status-menu-row">
          <span className="status-menu-key">{tr("出口")}</span>
          <span className="status-menu-value status-exit-lines" title={exitLines.join(" · ")}>
            {exitLines.map((line, index) => index || !udpOpen
              ? <span key={index}>{line}</span>
              : <span key={index} className="status-exit-address"><span>{line}</span><UDPMark /></span>)}
          </span>
        </div>
        {anthropicState && <div className="status-menu-row">
          <span className="status-menu-key">Anthropic</span>
          <span className={`status-menu-value${unreachable ? " is-unreachable" : ""}`} title={anthropicReason(anthropic, tr)}>{[anthropicState, anthropicReason(anthropic, tr)].filter(Boolean).join(" · ")}</span>
        </div>}
        <button type="button" className="status-menu-row status-menu-link" onClick={close(onRegionSettings)}>
          <span className="status-menu-key">{tr("时区")}</span>
          <span className="status-menu-value">{timezone}{timezoneAuto && <span className="status-menu-muted"> {tr("· 自动")}</span>}</span>
        </button>
        <div className="status-menu-row">
          <span className="status-menu-key">{tr("延迟")}</span>
          <span className="status-menu-value"><NetworkLatency enabled={latencyEnabled} sample={latencySample.sample} onRemeasure={latencySample.remeasure} inMenu /></span>
        </div>
        <div className="status-menu-row">
          <span className="status-menu-key">{tr("速度")}</span>
          <span className="status-menu-value"><NetworkSpeed enabled={speedEnabled} rates={rates} /></span>
        </div>
      </MenuGroup>
      <div className="status-menu-sep" />
      <button type="button" className="popup-menu-item" onClick={close(onSafety)}>
        <span className="status-menu-glyph" aria-hidden="true"><EnvironmentShield size={14} healthy={healthy} warning={warning} outage={Boolean(outage)} /></span><span>{tr("网络检查")}</span>
      </button>
      <button type="button" className="popup-menu-item" onClick={close(onNetworkSettings)}>
        <Settings2 size={14} /><span>{tr("网络设置")}</span>
      </button>
    </PopupMenu>}
  </>;
}

// PrivacyMaskButton: the privacy mask (#804, #836), always in the bar.
export function PrivacyMaskButton({ on, onChange }) {
  const tr = useTranslation();
  return <button className="status-privacy-mask" aria-pressed={on} aria-label={tr("隐私打码")} title={tr("隐私打码")}
    onClick={() => onChange(!on)}>{on ? <EyeOff size={12} /> : <Eye size={12} />}</button>;
}

// HostModeButton: 「主机模式」, with a dot while always allowed; the full
// state is its accessible name and tooltip.
export function HostModeButton({ unasked, current, onOpen }) {
  const tr = useTranslation();
  const name = unasked ? tr("主机模式 · 始终允许") : tr("主机模式");
  return <button className="status-host-mode" aria-current={current ? "page" : undefined} aria-label={name} title={name} onClick={onOpen}>
    <TerminalSquare size={12} />
    <span>{tr("主机模式")}</span>
    {unasked && <span className="status-host-dot" aria-hidden="true" />}
  </button>;
}

// Mesa's drivers by the API they render with (status gpu_acceleration).
const GPU_RENDERERS = { zink: "Vulkan", d3d12: "Direct3D 12" };

// Lucide's zap: drawn twice, its fill under its outline (status-parts.css).
const BOLT = "M15.914 4a1.5 1.5 0 00-2.474-1.561l-9 9A1.5 1.5 0 005.5 14h4.002a.5.5 0 01.471.666L8.086 20a1.5 1.5 0 002.475 1.56l9-9A1.5 1.5 0 0018.5 10h-3.997a.5.5 0 01-.472-.667z";

// GpuAccelerationButton: a bolt alone while the running environment draws on
// this computer's GPU (info: status gpu_acceleration); 显示无响应 while the
// shell reports the GPU display stalled (gpu-stall.mjs). Its popup holds the
// GPU, the API, the outputs' refresh rate, 重启环境 during a stall
// (onRestart, usable when canRestart) and 关闭 GPU 加速, which applies at the
// next start (onTurnOff).
export function GpuAccelerationButton({ info, onTurnOff, canRestart, onRestart, restarting = false }) {
  const tr = useTranslation();
  const [anchor, setAnchor] = useState(null);
  const [busy, setBusy] = useState(false);
  const stalled = useSyncExternalStore(subscribeGpuStall, gpuStalled);
  const name = tr(stalled ? "显示无响应" : "GPU 加速已启用");
  const turnOff = async () => {
    setBusy(true);
    try {
      await onTurnOff();
      setAnchor(null);
    } finally { setBusy(false); }
  };
  return <>
    <button className={`status-gpu${stalled ? " is-stalled" : ""}`} aria-label={name} title={name} aria-haspopup="dialog" aria-expanded={Boolean(anchor)}
      onClick={event => setAnchor(anchor ? null : event.currentTarget)}>
      <PressIcon busy={restarting} size={13}><svg className="status-gpu-bolt" viewBox="0 0 24 24" width="13" height="13" aria-hidden="true">
        <path className="status-gpu-fill" d={BOLT} />
        <path className="status-gpu-outline" d={BOLT} />
      </svg></PressIcon>
    </button>
    {anchor && <PopupMenu anchor={anchor} role="dialog" label={name} className="status-gpu-menu" align="center" onClose={() => setAnchor(null)}>
      <MenuGroup label={name}>
        <div className="status-menu-row">
          <span className="status-menu-key">{tr("显卡")}</span>
          <span className="status-menu-value" title={info.adapter}>{info.adapter}</span>
        </div>
        <div className="status-menu-row">
          <span className="status-menu-key">{tr("渲染")}</span>
          <span className="status-menu-value">{GPU_RENDERERS[info.renderer] ?? info.renderer}</span>
        </div>
        <div className="status-menu-row">
          <span className="status-menu-key">{tr("刷新率")}</span>
          <span className="status-menu-value">{info.refresh} Hz</span>
        </div>
      </MenuGroup>
      <div className="status-menu-sep" />
      {stalled && <button type="button" className="popup-menu-item" disabled={!canRestart} onClick={() => { setAnchor(null); onRestart(); }}>
        <RefreshCw size={14} /><span>{tr("重启环境")}</span>
      </button>}
      <button type="button" className="popup-menu-item" disabled={busy} onClick={turnOff}>
        <ZapOff size={14} /><span>{tr("关闭 GPU 加速")}</span>
      </button>
    </PopupMenu>}
  </>;
}

// useFold: while the bar overflows, hide its [data-fold] items, lowest number
// first, and return the keys of those hidden for the bar's menu.
export function useFold(bar, deps) {
  const [folded, setFolded] = useState([]);
  useLayoutEffect(() => {
    const element = bar.current;
    if (!element) return undefined;
    let frame = 0;
    const fit = () => {
      frame = 0;
      const items = [...element.querySelectorAll("[data-fold]")].sort((a, b) => Number(a.dataset.fold) - Number(b.dataset.fold));
      for (const item of items) item.style.display = "";
      const gone = [];
      for (const item of items) {
        if (element.scrollWidth <= element.clientWidth) break;
        item.style.display = "none";
        gone.push(item.dataset.foldKey);
      }
      setFolded(current => current.join() === gone.join() ? current : gone);
    };
    const later = () => { if (!frame) frame = requestAnimationFrame(fit); };
    fit();
    const resize = new ResizeObserver(later);
    resize.observe(element);
    // Items that come and go, and text that changes length.
    const mutation = new MutationObserver(later);
    mutation.observe(element, { childList: true, subtree: true, characterData: true });
    return () => { resize.disconnect(); mutation.disconnect(); cancelAnimationFrame(frame); };
  }, deps);
  return folded;
}

// StatusBarMenu: opened by a right click anywhere on the bar, at the
// pointer's x on the bar's top edge: the items folded away (已收起), then
// which the bar shows. at: the pointer's x in the window.
export function StatusBarMenu({ at, folded, items, setItem, rows, onClose }) {
  const tr = useTranslation();
  const [point, setPoint] = useState(null);
  const shown = folded.filter(key => rows[key]);
  return <>
    <span ref={setPoint} className="status-menu-point" style={{ left: at }} aria-hidden="true" />
    {point && <PopupMenu key={at} anchor={point} label={tr("底栏显示")} className="status-bar-menu" align="start" onClose={onClose}>
      {shown.length > 0 && <>
        <MenuGroup label={tr("已收起")}>
          {shown.map(key => <div key={key} className="status-menu-row">
            <span className="status-menu-key">{tr(ITEM_NAMES[key])}</span>
            <span className="status-menu-value">{rows[key]}</span>
          </div>)}
        </MenuGroup>
        <div className="status-menu-sep" />
      </>}
      <MenuGroup label={tr("底栏显示")}>
        {Object.keys(ITEM_NAMES).map(key => <SwitchItem key={key} checked={items[key]} label={tr(ITEM_NAMES[key])} onChange={on => setItem(key, on)} />)}
      </MenuGroup>
    </PopupMenu>}
  </>;
}

// The x a right click on the bar opens its menu at: the pointer's, or the
// focused item's left edge for the keyboard's menu key.
export function statusMenuX(event) {
  return event.clientX > 0 ? event.clientX : Math.round(event.target.getBoundingClientRect?.().left ?? 8);
}

// RestartButton: the one place that says 待重启 for the whole app. It lists
// what waits and offers 立即重启, or 放弃修改: the settings go back to what
// the environment runs with and nothing waits.
// usable: 立即重启 and 放弃修改 can be sent (action-availability.mjs
// canRestartNow: the environment runs, no job does, the backend is in reach).
// restarting: 立即重启 was sent and has no answer yet.
export function RestartButton({ pending, usable, onRestart, onDiscard, restarting = false }) {
  const tr = useTranslation();
  const [anchor, setAnchor] = useState(null);
  return <>
    <button className="status-restart-pending" disabled={!usable} aria-haspopup="menu" aria-expanded={Boolean(anchor)}
      onClick={event => setAnchor(anchor ? null : event.currentTarget)}>
      <PressIcon busy={restarting} size={12}><RefreshCw size={12} /></PressIcon>
      <span>{tr("待重启")}</span>
    </button>
    {anchor && <PopupMenu anchor={anchor} label={tr("待重启")} className="status-restart-menu" onClose={() => setAnchor(null)}>
      <MenuGroup label={tr("待重启")}>
        {pending.map(id => <div key={id} className="status-menu-row status-menu-strong">{tr(restartSettingNames[id] ?? id)}</div>)}
      </MenuGroup>
      <div className="status-menu-sep" />
      <button type="button" className="popup-menu-item" disabled={!usable} onClick={() => { setAnchor(null); onRestart(); }}>
        <RefreshCw size={14} /><span>{tr("立即重启")}</span>
      </button>
      <button type="button" className="popup-menu-item" disabled={!usable} onClick={() => { setAnchor(null); onDiscard(); }}>
        <Undo2 size={14} /><span>{tr("放弃修改")}</span>
      </button>
    </PopupMenu>}
  </>;
}
