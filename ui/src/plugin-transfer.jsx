import React from "react";
import { X } from "lucide-react";
import { FailureCard } from "./failure-card";
import { StatusIcon } from "./status-icon";
import { useTranslation } from "./interface-language.mjs";
import "./plugin-transfer.css";

// PluginTransferNotice is the strip above the page of the plugin that moves
// accounts (plugin-transfer.mjs): names and states, or a failure in three
// parts, whose own 关闭 then puts all of it away.
export function PluginTransferNotice({ notice, onTool, onClose }) {
  const tr = useTranslation();
  const { busy, wait, exported, web, unconfirmed, failure } = notice;
  const list = (names) => names.map((name) => tr(name)).join(tr("、"));
  const left = (notice.left || []).map(({ name, count }) => count ? tr("{0} {1} 条", tr(name), count) : tr(name)).join(tr("、"));
  const lines = [
    busy && { state: "busy", text: tr(busy) },
    exported && { state: "done", text: tr("账号数据已导出") },
    notice.included?.length > 0 && { text: tr("已包含登录数据：{0}", list(notice.included)) },
    notice.absent?.length > 0 && { text: tr("本机没有登录数据：{0}", list(notice.absent)) },
    web && { state: "done", text: tr("Claude 网页版登录数据已恢复") },
    unconfirmed && { state: "warn", text: tr("Claude Code 登录未确认") },
    left && { state: exported ? "" : "info", text: tr("未包含：{0}", left) },
  ].filter(Boolean);
  return <div className="plugin-transfer">
    {failure && <FailureCard compact failure={failure} onTool={onTool} onClose={onClose} />}
    {lines.length > 0 && <div className="plugin-transfer-lines" role="status">
      {lines.map(({ state, text }) => <p key={text}>
        {state ? <StatusIcon state={state} /> : <span aria-hidden="true" />}{text}
      </p>)}
    </div>}
    {wait && <button type="button" className="quiet-button" onClick={onClose}>{tr("停止等待")}</button>}
    {!busy && !failure && <button type="button" className="icon-button" aria-label={tr("关闭")} title={tr("关闭")} onClick={onClose}><X size={15} aria-hidden="true" /></button>}
  </div>;
}
