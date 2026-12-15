import React, { useEffect, useState } from "react";
import { api } from "./api";
import { useTranslation } from "./interface-language.mjs";

// Up arrow on the left, down arrow on the right, in the 24-unit grid and
// stroke of the lucide icons around it (Activity for latency).
function SpeedIcon() {
  return (
    <svg className="status-network-speed-icon" width="12" height="12" viewBox="0 0 24 24" fill="none"
      stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true">
      <path d="M7 20V4M3 8l4-4 4 4" />
      <path d="M17 4v16M13 16l4 4 4-4" />
    </svg>
  );
}

function speedLabel(value) {
  if (value == null) return "—";
  if (value < 1024) return `${Math.round(value)} B/s`;
  if (value < 1024 ** 2) return `${(value / 1024).toFixed(1)} KiB/s`;
  if (value < 1024 ** 3) return `${(value / 1024 ** 2).toFixed(1)} MiB/s`;
  return `${(value / 1024 ** 3).toFixed(1)} GiB/s`;
}

// One sampler for the whole status bar (useSpeedSampler in StatusBar): the
// bar item, the bar's menu and the network popup all show its last rate, so
// opening any of them shows a number at once. It reads every
// second while one of them is on screen, every 5 s otherwise.
let viewers = 0;
const wakers = new Set();
// A folded bar slot stays mounted but is not on screen: it passes
// watch false and is not counted (review 12-08 P-2).
function useSpeedViewer(on) {
  useEffect(() => {
    if (!on) return undefined;
    viewers += 1;
    for (const wake of wakers) wake();
    return () => { viewers -= 1; };
  }, [on]);
}

export function useSpeedSampler(enabled, key) {
  const [rates, setRates] = useState(null);
  useEffect(() => {
    setRates(null);
    if (!enabled) return;
    const controller = new AbortController();
    let previous = null, timer = 0, last = 0, measuring = false;
    const schedule = () => {
      clearTimeout(timer);
      const wait = Math.max(0, last + (viewers ? 1000 : 5000) - performance.now());
      timer = setTimeout(measure, wait);
    };
    const measure = async () => {
      if (measuring) return;
      measuring = true;
      last = performance.now();
      try {
        const result = await api("/proxy/connections", undefined, undefined, {}, {
          signal: controller.signal,
        });
        if (controller.signal.aborted) return;
        if (result.available === false) throw new Error("流量数据不可用");
        const current = {
          up: result.uploadTotal,
          down: result.downloadTotal,
          time: performance.now(),
        };
        if (![current.up, current.down].every(value => Number.isFinite(value) && value >= 0)) {
          throw new Error("流量数据不可用");
        }
        // A restarted core or an unavailable core can reset the counters.
        // Collect a fresh baseline before calculating another rate.
        if (previous && (current.up < previous.up || current.down < previous.down)) {
          previous = null;
          setRates(null);
        } else {
          const seconds = previous && (current.time - previous.time) / 1000;
          setRates(seconds > 0 ? {
            up: (current.up - previous.up) / seconds,
            down: (current.down - previous.down) / seconds,
          } : null);
          previous = current;
        }
      } catch {
        if (controller.signal.aborted) return;
        previous = null;
        setRates(null);
      } finally {
        measuring = false;
        if (!controller.signal.aborted) schedule();
      }
    };
    // A view opening moves the next reading up to one second after the last.
    const wake = () => { if (!measuring) schedule(); };
    wakers.add(wake);
    measure();
    return () => {
      wakers.delete(wake);
      controller.abort();
      clearTimeout(timer);
    };
  }, [enabled, key]);
  return rates;
}

export function NetworkSpeed({ enabled, rates, watch = true }) {
  const tr = useTranslation();
  useSpeedViewer(watch);

  // One drawn up/down icon, lined up with the latency icon above it, then
  // upload and download side by side; without a rate the same icon and one
  // muted state (12-08), greyed on the bar as the latency item (12-10).
  const empty = !(enabled && rates);
  return (
    <span className={`status-network-speed${empty ? " is-empty" : ""}`} role="group" aria-label={tr("代理实时速度")}>
      <SpeedIcon />
      {enabled && rates ? <>
        <span className="status-network-speed-up" title={tr("上行速度")} aria-label={`${tr("上行速度")} ${speedLabel(rates.up)}`}>{speedLabel(rates.up)}</span>
        <span className="status-network-speed-down" title={tr("下行速度")} aria-label={`${tr("下行速度")} ${speedLabel(rates.down)}`}>{speedLabel(rates.down)}</span>
      </> : <span className="status-network-speed-empty">{tr("暂无数据")}</span>}
    </span>
  );
}

// Both rates in a popup's 速度 row, after the up/down icon, on one line at
// their own width: 「1.3 KiB/s / 62 B/s」, upload first as the icon's arrows;
// without a rate the icon and 暂无数据 greyed out, as the latency row.
export function SpeedRates({ enabled, rates }) {
  const tr = useTranslation();
  useSpeedViewer(true);
  const empty = !(enabled && rates);
  return <span className={`status-network-speed status-speed-rates${empty ? " is-empty" : ""}`} role="group" aria-label={tr("代理实时速度")}>
    <SpeedIcon />
    {empty ? <span>{tr("暂无数据")}</span> : <span>
      <span title={tr("上行速度")}>{speedLabel(rates.up)}</span>
      <span className="status-speed-sep"> / </span>
      <span title={tr("下行速度")}>{speedLabel(rates.down)}</span>
    </span>}
  </span>;
}
