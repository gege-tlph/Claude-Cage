import React, { useEffect, useRef, useState } from "react";
import { api } from "./api";
import { agentAwakeState } from "./agent-awake-state.mjs";
import { localizeBackendMessage } from "./backend-message.mjs";
import { InlineSelect } from "./inline-select";
import { activeInterfaceLanguage, useTranslation } from "./interface-language.mjs";
import { useWindowVisibility } from "./window-visibility";

const clock = (value) => new Date(value).toLocaleTimeString(activeInterfaceLanguage(), { hour: "2-digit", minute: "2-digit" });

// 通用 › Agent 工作时保持唤醒 (upstream ccf8ab9c), on the Mac the environment
// runs on. Saved at once, as 界面语言 is: the line under the switch then says
// what it does.
export function AgentAwakeSettings() {
  const tr = useTranslation();
  const visible = useWindowVisibility();
  const [view, setView] = useState(null);
  const [error, setError] = useState("");
  const [saving, setSaving] = useState(false);
  const [saves, setSaves] = useState(0);
  // A reading that left before a save, or meets one, is not shown.
  const revision = useRef(0), writing = useRef(false);

  useEffect(() => {
    if (!visible) return;
    let live = true, timer;
    const read = async () => {
      const before = revision.current;
      // Out of reach: the page says so itself, and the next reading may get through.
      const next = await api("/agent-awake").catch(() => null);
      if (!live) return;
      if (next && !writing.current && before === revision.current) {
        setView(next);
        if (!next.supported) return;
      }
      timer = setTimeout(read, 5000);
    };
    // The first look at the environment after a save takes a moment.
    timer = setTimeout(read, saves ? 1000 : 0);
    return () => { live = false; clearTimeout(timer); };
  }, [visible, saves]);

  const save = async (change) => {
    if (writing.current) return;
    writing.current = true;
    revision.current++;
    setSaving(true); setError("");
    try { setView(await api("/agent-awake", { enabled: view.enabled, pairedMode: view.pairedMode, ...change })); }
    catch (e) { setError(e.message); }
    finally { writing.current = false; setSaving(false); setSaves((n) => n + 1); }
  };

  if (!view?.supported) return null;
  const state = agentAwakeState(view, tr, clock);
  const problem = error ? localizeBackendMessage(error, tr)
    : view.error ? tr("主机防休眠未生效：") + localizeBackendMessage(view.error, tr) : "";
  // aria-disabled keeps the keyboard's place while it saves.
  return <>
    <label className="settings-row settings-switch-row" title={tr("环境里的 Claude Code、Codex CLI 或 Claude Desktop 的 Code 任务运行时，这台 Mac 不会因为空闲而休眠，屏幕照常熄灭。任务结束 1 分钟后、等待审批满 10 分钟后，或者用电池且电量低于 20% 时不再保持。合上盖子或手动选择睡眠时仍会休眠。")}>
      <span className="settings-row-copy">
        <strong>{tr("Agent 工作时保持唤醒")}</strong>
        {problem ? <small className="account-row-error" role="alert">{problem}</small> : state && <small>{state}</small>}
      </span>
      <input type="checkbox" role="switch" checked={view.enabled} aria-disabled={saving}
        onChange={(event) => save({ enabled: event.target.checked })} />
    </label>
    {view.paired && <div className="settings-row" title={tr("这台 Mac 休眠时，手机连不上它。")}>
      <div className="settings-row-copy">
        <strong>{tr("手机配对期间")}</strong>
        {!view.enabled && view.pairedMode === "activity" && <small>{tr("上面的开关已关闭，Mac 空闲时会休眠")}</small>}
      </div>
      <div className="settings-row-control">
        <InlineSelect aria-label={tr("手机配对期间")} value={view.pairedMode} aria-disabled={saving}
          onValueChange={(mode) => save(mode === "activity" ? { pairedMode: mode, enabled: true } : { pairedMode: mode })}>
          <option value="always">{tr("始终保持唤醒")}</option>
          <option value="activity">{tr("仅在 Agent 工作时")}</option>
        </InlineSelect>
      </div>
    </div>}
  </>;
}
