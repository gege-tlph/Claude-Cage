import React from "react";
import { Shield, ShieldAlert, ShieldCheck } from "lucide-react";
import { useTranslation } from "./interface-language.mjs";

// warning: the network is open but unwell (加密 DNS 不可用).
// paused: the user paused it (外网已暂停): a pause sign on the shield, still.
export function EnvironmentShield({ healthy, warning = false, paused = false, className = "", size = 20 }) {
  const tr = useTranslation();
  const Icon = healthy ? ShieldCheck : warning ? ShieldAlert : Shield;
  return (
    <Icon
      size={size}
      className={`environment-shield ${healthy ? "healthy" : warning || paused ? "warning" : ""} ${className}`}
      role="img"
      aria-label={healthy ? tr("环境运行正常，网络检查通过") : tr("环境")}
      strokeWidth={1.8}
    >{paused && <><path d="M10 9.2v5.2" /><path d="M14 9.2v5.2" /></>}</Icon>
  );
}
