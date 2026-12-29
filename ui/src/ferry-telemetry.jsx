import React, { useEffect, useState } from "react";
import { api } from "./api";
import { localizeBackendMessage } from "./backend-message.mjs";
import { eventTime, eventView } from "./ferry-telemetry.mjs";
import { useTranslation } from "./interface-language.mjs";
import { Modal } from "./modal";
import { MASKED_NAME, usePrivacyMask } from "./privacy-mask.mjs";
import { StatusIcon } from "./status-icon";

// 「企业上报」: what this computer reported to the organisation's Ferry or is
// about to, for which accounts, exactly as it goes out.
export function FerryTelemetry({ server, onClose }) {
  const tr = useTranslation();
  const masked = usePrivacyMask();
  const [report, setReport] = useState(null);
  const [error, setError] = useState("");
  useEffect(() => {
    let live = true;
    const load = () => api("/ferry/telemetry").then((value) => { if (live) { setReport(value); setError(""); } }, (e) => { if (live) setError(e.message); });
    load();
    const timer = setInterval(load, 15_000);
    return () => { live = false; clearInterval(timer); };
  }, []);
  const text = (item) => (Array.isArray(item) ? localizeBackendMessage(tr(...item), tr) : item);
  const accounts = [...(report?.domains || []).map((domain) => `@${domain}`), ...(report?.accounts || []).map((email) => (masked ? MASKED_NAME : email))];
  return (
    <Modal title={tr("企业上报")} onClose={onClose} footer={<button type="button" className="primary" autoFocus onClick={onClose}>{tr("关闭")}</button>}>
      <div className="ferry-telemetry">
        <dl className="ferry-summary">
          <dt>{tr("上报到")}</dt><dd>{hostOf(server)}</dd>
          <dt>{tr("公司账号")}</dt><dd>{accounts.join("、") || "—"}</dd>
          <dt>{tr("会话标题")}</dt><dd>{tr(report?.titles ? "仅被拦截的会话" : "不上报")}</dd>
          <dt>{tr("拦截原文")}</dt><dd>{tr(report?.originals ? "仅被严重拦截的那一次提问和回答 · 加密" : "不上报")}</dd>
          <dt>{tr("其他账号")}</dt><dd>{tr("只报个数 · {0}", report?.unlisted || 0)}</dd>
        </dl>
        {error && <p className="account-error" role="alert">{localizeBackendMessage(error, tr)}</p>}
        {report && !report.events.length && <p className="ferry-muted">{tr("暂无记录")}</p>}
        {report?.events.length > 0 && (
          <ul className="ferry-device-list" aria-label={tr("上报记录")}>
            {report.events.map((event, index) => {
              const view = eventView(event, masked);
              return (
                <li key={`${report.events.length - index}-${event.k}`}>
                  <StatusIcon state={view.state} size={16} />
                  <span className="ferry-device-text">
                    <span className="ferry-telemetry-title">{tr(view.title)}{event.waiting && <span className="ferry-tag">{tr("待上报")}</span>}{event.original && <span className="ferry-tag">{tr(event.original === "sent" ? "已上传原文" : "原文待上传")}</span>}</span>
                    {view.details.length > 0 && <span className="ferry-muted">{view.details.map(text).join(" · ")}</span>}
                  </span>
                  <span className="ferry-muted ferry-telemetry-time">{eventTime(event)}</span>
                </li>
              );
            })}
          </ul>
        )}
      </div>
    </Modal>
  );
}

function hostOf(server) {
  try { return new URL(server).host; } catch { return server || "—"; }
}
