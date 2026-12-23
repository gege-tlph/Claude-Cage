import React, { useEffect, useState } from "react";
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
export function WorkbenchLost({ reason }) {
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
  return <div className="workbench-lost" aria-hidden={leaving || undefined} inert={leaving}>
    <Veil className={`workbench-veil${leaving ? " leaving" : ""}`} trouble title={tr("工作台连接中断")} detail={reason || shown}
      action={<button className="primary" onClick={() => nativeAvailable() ? native("reconnect") : location.reload()}>
        <RefreshCw size={16} aria-hidden="true" />{tr("重新连接工作台")}
      </button>} />
  </div>;
}
