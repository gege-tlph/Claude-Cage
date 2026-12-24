import React, { useEffect, useState } from "react";
import { Activity } from "lucide-react";
import { api } from "./api";
import { useTranslation } from "./interface-language.mjs";

// One sampler for the whole status bar (useLatencySampler in StatusBar): the
// bar item, the 「⋯」 row and the network popup all show its last sample, so
// opening any of them shows a number at once. It probes the
// exit node only while one of them is on screen, every 30 s, as 0.2.9 did
// (review 12-08 P-1); with none shown it waits, keeping the last sample. A
// view opening measures at once when the last sample is 30 s old or more.
// A click on any of them measures again.
let viewers = 0;
const wakers = new Set();
function useLatencyViewer(on) {
  useEffect(() => {
    if (!on) return undefined;
    viewers += 1;
    for (const wake of wakers) wake();
    return () => { viewers -= 1; };
  }, [on]);
}

export function useLatencySampler({ enabled, revision, selected, key }) {
  const [sample, setSample] = useState(null),
    [retry, setRetry] = useState(0);
  useEffect(() => {
    // Another node, revision or environment: the old sample does not apply.
    setSample(null);
    if (!enabled) return;
    let cancelled = false,
      measuring = false,
      last = -Infinity,
      timer;
    const schedule = () => {
      clearTimeout(timer);
      if (!viewers) return;
      timer = setTimeout(() => { if (viewers) measure(); }, Math.max(0, last + 30000 - performance.now()));
    };
    const measure = async () => {
      if (measuring) return;
      measuring = true;
      last = performance.now();
      try {
        const proxy = await api("/proxy");
        if (cancelled) return;
        if (!proxy.active || !proxy.running || !proxy.selected) {
          setSample({ label: "暂无数据", detail: "当前代理未连接" });
        } else {
          const result = await api("/proxy/delay", { node_id: proxy.selected }, undefined, {}, { read: true });
          if (cancelled) return;
          const current = await api("/proxy");
          if (cancelled) return;
          if (
            !current.active ||
            !current.running ||
            current.selected !== proxy.selected ||
            current.revision !== proxy.revision
          ) {
            setSample(null);
          } else if (Number.isFinite(result.delay) && result.delay > 0) {
            setSample({
              label: `${Math.round(result.delay)} ms`,
              detail: result.target ||
                "当前节点到 www.gstatic.com 的 HTTP 往返延迟（统一延迟口径），通常不含建连开销，不代表网页首开耗时。每 30 秒更新，点击重新检测；环境联网状态单独检查。",
            });
          } else {
            setSample({
              label: "延迟不可用",
              detail: "当前节点测速未成功，点击重试",
            });
          }
        }
      } catch {
        if (!cancelled)
          setSample({
            label: "延迟不可用",
            detail: "无法测量当前节点延迟，点击重试",
          });
      } finally {
        measuring = false;
        if (!cancelled) schedule();
      }
    };
    const wake = () => { if (!measuring) schedule(); };
    wakers.add(wake);
    if (viewers) measure();
    return () => {
      cancelled = true;
      wakers.delete(wake);
      clearTimeout(timer);
    };
  }, [enabled, revision, selected, key, retry]);
  const remeasure = () => {
    setSample(null);
    setRetry((value) => value + 1);
  };
  return { sample, remeasure };
}

// Without a sample (no environment, no proxy) it says 暂无数据, as the speed
// item, and greys out with it (was 延迟 — on the bar). inMenu:
// the popup's row already says 延迟, so measuring drops the word (检测中…).
// watch: false for a bar slot folded into 「⋯」, which stays mounted but is
// not on screen.
export function NetworkLatency({ enabled, sample, onRemeasure, inMenu = false, watch = true }) {
  const tr = useTranslation();
  useLatencyViewer(watch);
  // In the popup 检测中… is a state, not a value: muted. 暂无数据 greys the
  // whole item, icon too, as the speed item (is-empty, 12-10).
  const text = enabled ? sample?.label || (inMenu ? "检测中…" : "测延迟…") : "暂无数据";
  return (
    <button
      className={`status-latency${text === "暂无数据" ? " is-empty" : ""}`}
      aria-label={tr("网络延迟：{0}", tr(enabled ? sample?.label || "检测中" : "未连接"))}
      title={
        enabled
          ? tr(sample?.detail || "正在检测当前节点的网络延迟")
          : tr("环境启动并连接代理后检测网络延迟")
      }
      disabled={!enabled}
      onClick={onRemeasure}
    >
      <Activity size={12} />
      <span className={inMenu && text === "检测中…" ? "status-menu-muted" : undefined}>{tr(text)}</span>
    </button>
  );
}
