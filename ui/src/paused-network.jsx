import React, { useEffect, useLayoutEffect, useRef, useState } from "react";
import { Globe2, Play, ShieldCheck } from "lucide-react";
import { ActionButton } from "./action-button";
import { FailureCard } from "./failure-card";
import { Fold } from "./fold";
import { Modal } from "./modal";
import { localizeBackendMessage } from "./backend-message.mjs";
import { useTranslation } from "./interface-language.mjs";
import { promptState } from "./network-pause.mjs";
import "./paused-network.css";

// ResumeButton is 恢复外网 where it stays on screen for the check: 检查中, then
// 完成, in its own colour. held: why it waits, as when another operation runs.
// name, icon: what it does at rest where the network is closed for another
// reason.
export function ResumeButton({ phase, held = "", name = "恢复外网", icon = <Play size={15} />, ...rest }) {
  const tr = useTranslation();
  return <ActionButton phase={phase} icon={icon} busyLabel={tr("检查中")} disabled={Boolean(held) && phase === "idle"}
    title={held && phase === "idle" ? tr(held) : undefined} {...rest}>{tr(name)}</ActionButton>;
}

// The step the check is at, as its job says it.
function useStep(job) {
  const tr = useTranslation();
  return job?.running && job.message ? localizeBackendMessage(job.message, tr) : tr("正在检查…");
}

// HomePaused is the pause's row on the home card, under 隔离环境: when it
// began, or the check's step, and the button. The card's own line names the
// state. Once the check has passed the row folds away; when it has not, the
// failure card takes its place. The keyboard then goes on with the card's
// main button.
export function HomePaused({ open, phase, note, job, held, onResume }) {
  const tr = useTranslation();
  const step = useStep(job);
  const row = useRef(null);
  useLayoutEffect(() => {
    if (!open && row.current?.contains(document.activeElement))
      row.current.closest(".start-project-box")?.querySelector(".start-project-row button")?.focus();
  }, [open]);
  const text = phase === "busy" ? step : phase === "done" ? tr("检查已通过") : note;
  return <Fold open={open}>
    <div className="home-paused" ref={row}>
      <span className="home-paused-text" role="status" title={phase === "busy" ? text : undefined}>{text}</span>
      <ResumeButton phase={phase} held={held} onClick={onResume} />
    </div>
  </Fold>;
}

// 完成 stays this long before the address opens.
const OPEN_AFTER_MS = 900;

// PausedPrompt floats under the address bar when an address outside is opened
// while the network is paused (anchor: the bar; url: what was asked for). Its
// button has the focus: Enter resumes, and once the check has passed the
// address opens by itself. A check that did not pass leaves its failure card
// here with the address, and 重新检测 on it carries on the same way. Closing
// the prompt ends only that: a check under way goes on, and opens nothing.
// checking: this page's check runs (network-resume.js).
export function PausedPrompt({ anchor, url, status, network, checking, note, held, onResume, onTool, onClose, onOpen }) {
  const tr = useTranslation();
  const step = useStep(status.job);
  const body = useRef(null);
  const [error, setError] = useState("");
  const state = promptState({ status, network, checking });
  const failed = state === "failed";
  const open = useRef(onOpen);
  open.current = onOpen;
  useEffect(() => {
    if (state !== "passed") return undefined;
    const timer = setTimeout(() => open.current(), OPEN_AFTER_MS);
    return () => clearTimeout(timer);
  }, [state]);
  // The button that goes on has the focus: 恢复外网, or the failure card's
  // first, each gone with the other's state. Not from a dialog above this one.
  useLayoutEffect(() => {
    const dialog = body.current.closest(".modal"), other = document.activeElement?.closest('[aria-modal="true"]');
    if (!other || other === dialog) dialog.querySelector(failed ? ".failure-card button" : ".modal-footer .primary")?.focus();
  }, [failed]);
  // Thrown on as well: a failure card's button then shows 失败.
  const resume = async () => {
    setError("");
    try { return await onResume({ again: true }); }
    catch (refused) { setError(refused.message); throw refused; }
  };
  const job = status.job;
  const failure = failed && (job.failure || { level: "error", lead: job.message, note: job.error });
  // 重新检测 is always there: the address is still to be opened.
  const card = failure && { ...failure, tools: failure.tools?.includes("recheck") ? failure.tools : ["recheck", ...(failure.tools || [])] };
  const refused = error && state !== "checking" && state !== "passed";
  const text = refused ? localizeBackendMessage(error, tr) : state === "checking" ? step : state === "passed" ? tr("检查已通过")
    : state === "paused" ? note : failed ? "" : localizeBackendMessage(status.safety?.gate?.reason || "", tr);
  const rest = state === "closed" ? { name: "重新检测", icon: <ShieldCheck size={15} /> } : {};
  return <Modal title={state === "passed" ? "外网已放行" : state === "checking" ? "正在检查" : network.label} anchor={anchor} scrimClassName="paused-prompt" onClose={onClose}
    footer={failed ? null : <>
      <button type="button" onClick={onClose}>{tr("取消")}</button>
      <ResumeButton className="primary" phase={state === "checking" ? "busy" : state === "passed" ? "done" : "idle"} held={held} {...rest}
        // Enter still held down from the address bar is not an answer.
        onKeyDown={(event) => { if (event.repeat && event.key === "Enter") event.preventDefault(); }} onClick={() => resume().catch(() => {})} />
    </>}>
    <div className="modal-body" ref={body}>
      {card && <FailureCard failure={card} compact busy={Boolean(held)} onTool={(name) => name === "recheck" ? resume() : onTool(name)} />}
      {text && <p className={`paused-prompt-state${refused ? " is-error" : ""}`} role="status">{text}</p>}
      <p className="paused-prompt-url"><Globe2 size={14} aria-hidden="true" /><span title={url}>{url}</span></p>
    </div>
  </Modal>;
}
