import React from "react";
import { Shield, ShieldAlert, ShieldCheck, ShieldX } from "lucide-react";
import { useTranslation } from "./interface-language.mjs";

// The network's state as a shield, each with its own shape, so none is told by
// colour alone:
// warning: the network is open but unwell (加密 DNS 不可用).
// paused: the user paused it (外网已暂停): a pause sign on the shield, still.
// outage: it closed by itself (safety-state.mjs networkOutage).
// label: the state's name, which a screen reader hears for the shield.
export function EnvironmentShield({ healthy, warning = false, paused = false, outage = false, label = "", className = "", size = 20 }) {
  const tr = useTranslation();
  const Icon = healthy ? ShieldCheck : outage ? ShieldX : warning ? ShieldAlert : Shield;
  return (
    <Icon
      size={size}
      className={`environment-shield ${healthy ? "healthy" : outage ? "outage" : warning || paused ? "warning" : ""} ${className}`}
      role="img"
      aria-label={healthy ? tr("环境运行正常，网络检查通过") : tr(label || "环境")}
      strokeWidth={1.8}
    >{paused && !outage && <><path d="M10 9.2v5.2" /><path d="M14 9.2v5.2" /></>}</Icon>
  );
}
