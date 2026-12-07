import React, { useEffect, useState } from "react";
import { Activity } from "lucide-react";
import { api } from "./api";
import { useTranslation } from "./interface-language.mjs";

// One sampler for the whole status bar (useLatencySampler in StatusBar),
// every 30 s while the environment is up: the bar item, the 「⋯」 row and
// the network popup all show its last sample, so opening any of them shows a
// number at once (user 12-08). A click on any of them measures again.
export function useLatencySampler({ enabled, revision, selected, key }) {
  const [sample, setSample] = useState(null),
    [retry, setRetry] = useState(0);
  useEffect(() => {
    // Another node, revision or environment: the old sample does not apply.
    setSample(null);
    if (!enabled) return;
    let cancelled = false,
      timer;
    const measure = async () => {
      try {
        const proxy = await api("/proxy");
        if (cancelled) return;
        if (!proxy.active || !proxy.running || !proxy.selected) {
          setSample({ label: "延迟 —", detail: "当前代理未连接" });
        } else {
          const result = await api("/proxy/delay", { node_id: proxy.selected });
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
        if (!cancelled) timer = setTimeout(measure, 30000);
      }
    };
    measure();
    return () => {
      cancelled = true;
      clearTimeout(timer);
    };
  }, [enabled, revision, selected, key, retry]);
  const remeasure = () => {
    setSample(null);
    setRetry((value) => value + 1);
  };
  return { sample, remeasure };
}

// inMenu: the popup's row already says 延迟, so idle and measuring states
// drop the word (暂无数据 / 检测中…, as the speed row).
export function NetworkLatency({ enabled, sample, onRemeasure, inMenu = false }) {
  const tr = useTranslation();
  // In the popup, 检测中… and 暂无数据 are states, not values: muted, as the
  // speed row's 暂无数据 (12-08).
  const text = enabled ? (inMenu && sample?.label === "延迟 —" ? "暂无数据" : sample?.label) || (inMenu ? "检测中…" : "测延迟…") : (inMenu ? "暂无数据" : "延迟 —");
  return (
    <button
      className="status-latency"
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
      <span className={inMenu && (text === "检测中…" || text === "暂无数据") ? "status-menu-muted" : undefined}>{tr(text)}</span>
    </button>
  );
}
