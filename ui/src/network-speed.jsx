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

export function NetworkSpeed({ enabled }) {
  const tr = useTranslation();
  const [rates, setRates] = useState(null);
  useEffect(() => {
    if (!enabled) return;
    const controller = new AbortController();
    let previous = null, timer;
    const measure = async () => {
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
        if (!controller.signal.aborted) timer = setTimeout(measure, 1000);
      }
    };
    measure();
    return () => {
      controller.abort();
      clearTimeout(timer);
    };
  }, [enabled]);

  // One drawn up/down icon, lined up with the latency icon above it, then
  // upload and download side by side; without a rate the same icon and one
  // muted state (12-08).
  return (
    <span className="status-network-speed" role="group" aria-label={tr("代理实时速度")}>
      <SpeedIcon />
      {enabled && rates ? <>
        <span className="status-network-speed-up" title={tr("上行速度")} aria-label={`${tr("上行速度")} ${speedLabel(rates.up)}`}>{speedLabel(rates.up)}</span>
        <span className="status-network-speed-down" title={tr("下行速度")} aria-label={`${tr("下行速度")} ${speedLabel(rates.down)}`}>{speedLabel(rates.down)}</span>
      </> : <span className="status-network-speed-empty">{tr("暂无数据")}</span>}
    </span>
  );
}
