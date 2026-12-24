import React, { useEffect, useState } from "react";
import { Square } from "lucide-react";
import { useTranslation } from "./interface-language.mjs";

// 停止安装 under the bar while Claude Desktop or a plugin desktop application
// installs. The install alone stops: nothing of the user's is lost, and the
// environment and its terminals run on. Not an update or a repair, whose
// closed windows would stay closed. installing: the page's own install runs
// as job. cancel(id) asks for its end and is refused with 409 when it ended
// meanwhile: its own end then shows as usual. stopping: asked for, not ended.
export function useStopInstall({ job, installing, cancel, onFail }) {
  const tr = useTranslation();
  const [asked, setAsked] = useState("");
  const id = job?.id || "", stopping = installing && asked === id;
  useEffect(() => { if (asked && !(job?.running && id === asked)) setAsked(""); }, [asked, id, job?.running]);
  const stop = async () => {
    setAsked(id);
    try { await cancel(id); } catch (error) {
      if (error.status === 409) return;
      setAsked("");
      onFail(error, "cancel");
    }
  };
  return {
    stopping,
    button: installing && <button type="button" className="quiet-button" disabled={stopping} onClick={stop}>
      <Square size={13} aria-hidden="true" />{tr("停止安装")}
    </button>,
  };
}
