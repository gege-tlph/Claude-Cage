import React, { useEffect, useState } from "react";
import { createPortal } from "react-dom";
import { RefreshCw } from "lucide-react";
import { native, nativeAvailable } from "./api";
import { Veil } from "./environment-veil.jsx";
import { useTranslation } from "./interface-language.mjs";
import { FADE_MS } from "./screen-connection.mjs";
import { reducedMotion } from "./status-phase.mjs";
import "./workbench-lost.css";

// The workbench's own connection is lost (workbench-connection.mjs): a veil
// over every page, which all show what was read before. reason: why, "" once
// it is back; the veil then fades out over the pages, which are in use again.
// overSettings: 设置 is open, and the workbench under it inert. The veil is then
// at the end of the page, over the settings, so that its button can be pressed.
export function WorkbenchLost({ reason, overSettings = false }) {
  const tr = useTranslation();
  const [shown, setShown] = useState(reason);
  if (reason && reason !== shown) setShown(reason);
  const leaving = Boolean(!reason && shown && !reducedMotion());
  useEffect(() => {
    if (reason) return undefined;
    const timer = setTimeout(() => setShown(""), leaving ? FADE_MS : 0);
    return () => clearTimeout(timer);
  }, [reason, leaving]);
  if (!reason && !leaving) return null;
  const veil = <div className={`workbench-lost${overSettings ? " over-settings" : ""}`} aria-hidden={leaving || undefined} inert={leaving}>
    <Veil className={`workbench-veil${leaving ? " leaving" : ""}`} trouble title={tr("工作台连接中断")} detail={reason || shown}
      action={<button className="primary" onClick={() => nativeAvailable() ? native("reconnect") : location.reload()}>
        <RefreshCw size={16} aria-hidden="true" />{tr("重新连接工作台")}
      </button>} />
  </div>;
  return overSettings ? createPortal(veil, document.body) : veil;
}
