import React, { useEffect, useLayoutEffect, useRef, useState } from "react";
import { ArrowLeftRight, Globe2, LogIn, Play, ShieldCheck } from "lucide-react";
import { ActionButton } from "./action-button";
import { FailureCard } from "./failure-card";
import { Fold } from "./fold";
import { Modal } from "./modal";
import { localizeBackendMessage } from "./backend-message.mjs";
import { useTranslation } from "./interface-language.mjs";
import { promptState, promptTools, workingLabel } from "./network-pause.mjs";
import { usableDialogs } from "./inert.mjs";
import "./paused-network.css";

// ResumeButton is 恢复外网 where it stays on screen for the check: 检查中, then
// 完成, in its own colour. held: why it waits, as when another operation runs.
// name, icon: what it does at rest where the network is closed for another
// reason. busy: what it says for a job that is no check.
export function ResumeButton({ phase, held = "", name = "恢复外网", icon = <Play size={15} />, busy = "检查中", ...rest }) {
  const tr = useTranslation();
  return <ActionButton once phase={phase} icon={icon} busyLabel={tr(busy)} disabled={Boolean(held) && phase === "idle"}
    title={held && phase === "idle" ? tr(held) : undefined} {...rest}>{tr(name)}</ActionButton>;
}

// FerryWays are the two ways on from a sign-out of Ferry, on every page that
// names it: another 前置, which the sign-in goes through, and the sign-in,
// which is the main one and stands last, where the page's main button is.
// menu: the rows of the status bar's popup, the main one first with when it
// happened.
export function FerryWays({ ferry, note = "", menu = false, primary = false }) {
  const tr = useTranslation();
  if (menu) return <>
    <button type="button" className="popup-menu-item status-resume" onClick={ferry.onSignIn}>
      <LogIn size={14} /><span><span>{tr("登录 Ferry")}</span>{note && <small>{note}</small>}</span>
    </button>
    <button type="button" className="popup-menu-item" onClick={ferry.onChangeRelay}>
      <ArrowLeftRight size={14} /><span>{tr("更换前置")}</span>
    </button>
  </>;
  return <>
    <button type="button" className={primary ? undefined : "ferry-way-quiet"} onClick={ferry.onChangeRelay}>{tr("更换前置")}</button>
    <button type="button" className={primary ? "primary" : "ferry-way"} onClick={ferry.onSignIn}>{tr("登录 Ferry")}</button>
  </>;
}

// The step the job is at, as it says it.
function useStep(job) {
  const tr = useTranslation();
  return job?.running && job.message ? localizeBackendMessage(job.message, tr) : tr("正在检查…");
}

// HomePaused is the pause's row on the home card, under 隔离环境: when it
// began, or the check's step, and the button. The card's own line names the
// state. Once the check has passed the row folds away; when it has not, the
// failure card takes its place. The keyboard then goes on with the card's
// main button.
// ferry: signed out of Ferry, the row has its two ways on instead (label:
// the state, where the card's own line names another, 环境已停止).
export function HomePaused({ open, phase, note, job, held, onResume, ferry = null, label = "" }) {
  const tr = useTranslation();
  const step = useStep(job);
  const row = useRef(null);
  useLayoutEffect(() => {
    if (!open && row.current?.contains(document.activeElement))
      row.current.closest(".start-project-box")?.querySelector(".start-project-row button")?.focus();
  }, [open]);
  if (ferry) return <Fold open={open}>
    <div className="home-paused" ref={row}>
      <span className="home-paused-text" role="status">{label ? tr(label) : note}</span>
      <span className="home-paused-ways"><FerryWays ferry={ferry} /></span>
    </div>
  </Fold>;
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
// here with the address, and 重新检测 on it, or a repair such as 重新应用,
// carries on the same way: once its job runs, the step and the main button at
// work take the card's place. Closing the prompt ends only that: a check
// under way goes on, and opens nothing.
// checking: this page's check runs (network-resume.js); repairing: a repair
// of the failure card has not ended.
export function PausedPrompt({ anchor, url, status, network, checking, repairing, note, held, ferry = null, onResume, onTool, onClose, onOpen }) {
  const tr = useTranslation();
  const step = useStep(status.job);
  const body = useRef(null);
  const [error, setError] = useState("");
  const state = promptState({ status, network, checking, repairing });
  const failed = state === "failed";
  const open = useRef(onOpen);
  open.current = onOpen;
  useEffect(() => {
    if (state !== "passed") return undefined;
    const timer = setTimeout(() => open.current(), OPEN_AFTER_MS);
    return () => clearTimeout(timer);
  }, [state]);
  // The button that goes on has the focus: 恢复外网, or the failure card's
  // first, each gone with the other's state. One that cannot be used leaves it
  // to 取消, so that it never falls to the page. Not from another dialog that
  // has it, or that is above this one.
  useLayoutEffect(() => {
    const dialog = body.current.closest(".modal"), focused = document.activeElement;
    const top = focused?.closest('[aria-modal="true"]') || usableDialogs('[aria-modal="true"]').at(-1);
    if (top !== dialog || (dialog.contains(focused) && !focused.disabled)) return;
    [".failure-card button", ".modal-footer .primary", ".modal-footer button", ".close-modal"]
      .map((button) => dialog.querySelector(`${button}:not([disabled])`)).find(Boolean)?.focus();
  });
  // Thrown on as well: a failure card's button then shows 失败.
  const resume = async () => {
    setError("");
    try { return await onResume({ again: true }); }
    catch (refused) { setError(refused.message); throw refused; }
  };
  const job = status.job;
  const failure = failed && (job.failure || { level: "error", lead: job.message, note: job.error });
  const card = failure && { ...failure, tools: promptTools(failure.tools) };
  const busy = state === "checking" || state === "working";
  const refused = error && !busy && state !== "passed";
  const text = refused ? localizeBackendMessage(error, tr) : busy ? step : state === "passed" ? tr("检查已通过")
    : state === "paused" ? note : failed ? "" : localizeBackendMessage(status.safety?.gate?.reason || "", tr);
  const rest = state === "closed" ? { name: "重新检测", icon: <ShieldCheck size={15} /> } : {};
  return <Modal title={state === "passed" ? "外网已放行" : state === "checking" ? "正在检查" : network.label} anchor={anchor} scrimClassName="paused-prompt" onClose={onClose}
    footer={failed ? null : <>
      <button type="button" onClick={onClose}>{tr("取消")}</button>
      {ferry ? <FerryWays ferry={ferry} primary /> : <ResumeButton className="primary" phase={busy ? "busy" : state === "passed" ? "done" : "idle"} held={held}
        busy={state === "working" ? workingLabel(job) : undefined} {...rest}
        // Enter still held down from the address bar is not an answer.
        onKeyDown={(event) => { if (event.repeat && event.key === "Enter") event.preventDefault(); }} onClick={() => resume().catch(() => {})} />}
    </>}>
    <div className="modal-body" ref={body}>
      {card && <FailureCard failure={card} compact busy={Boolean(held)} onTool={(name) => name === "recheck" ? resume() : onTool(name)} />}
      {text && <p className={`paused-prompt-state${refused ? " is-error" : ""}`} role="status">{text}</p>}
      <p className="paused-prompt-url"><Globe2 size={14} aria-hidden="true" /><span title={url}>{url}</span></p>
    </div>
  </Modal>;
}
