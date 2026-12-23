import React, { useLayoutEffect, useRef, useState } from "react";
import { Power, RefreshCw } from "lucide-react";
import { CageLogo } from "./cage-logo.jsx";
import { FailureCard } from "./failure-card.jsx";
import { StepTook } from "./job-steps.jsx";
import { useTranslation } from "./interface-language.mjs";
import { VEIL_TITLES, veilWaits } from "./environment-veil.mjs";
import "./startup-splash.css";
import "./environment-veil.css";

// The veil over a page that waits: the workbench's startup animation, a
// title naming the state, one line under it (the step, or nothing) and a
// bar or the dots. A state that waits for the user (stopped) shows the
// crab asleep in its shut cage and its button instead. Every element keeps its
// place, so a change of state or step moves nothing.
// One veil often follows another: the environment's, then the screen's
// connection, or the same state in another page. The cage then stays shut
// instead of drawing itself again.
// control: a button that ends the wait (停止安装), under the bar or the dots
// and out of the flow, so it moves neither.
// note: a button in the line under the title, in place of the step, on a
// veil without one (有新版本 on 未启动); the line keeps its height either way.
// icon: an application's own picture in place of the crab, on the pages of
// that application; the crab comes back if the picture does not load.
// card: what opened here and failed (failure-card.jsx), in place of the title,
// the line and the button; the crab keeps its place: the height of the crab
// and what is under it, measured on each drawing without a card, sets the
// space above it (--veil-content, environment-veil.css). Every page that
// opens something shows its failure this way.
// trouble: the veil names a failure: the crab in alarm, the line under the
// title the whole reason, over lines of its own (problem-veil).
let lastVeilGone = 0;
const CONTINUE_WITHIN = 800;

// Whether a veil showing now would follow another (the screen's connection
// shows its own at once then, leaving no gap between the two).
export const veilContinues = () => Date.now() - lastVeilGone < CONTINUE_WITHIN;

export function Veil({ waiting, title, detail = "", progress = null, action = null, control = null, note = null, className = "", icon = "", card = null, trouble = false }) {
  const [continued, setContinued] = useState(veilContinues);
  const [iconFailed, setIconFailed] = useState("");
  // The cage shuts only on a veil that opens on a wait; one that starts at
  // rest, or follows another, shows it shut, and a later change of state
  // only changes the crab (crab-motion.mjs: asleep at rest, working while
  // it waits, waking in between).
  const [opensOnWait] = useState(waiting);
  const root = useRef(null);
  // A veil that replaces another in one commit renders before that one is
  // gone; layout effects run after the removal, so look again there.
  useLayoutEffect(() => { if (!continued && veilContinues()) setContinued(true); }, []);
  useLayoutEffect(() => () => { lastVeilGone = Date.now(); }, []);
  useLayoutEffect(() => {
    const node = root.current;
    if (card || !node) return;
    const stage = node.querySelector(":scope > .environment-veil-stage"), foot = node.querySelector(":scope > .environment-veil-foot");
    if (stage && foot) node.style.setProperty("--veil-content", `${foot.getBoundingClientRect().bottom - stage.getBoundingClientRect().top}px`);
  });
  return (
    <div ref={root} className={`environment-veil ${waiting ? "waiting" : "resting"}${continued ? " continued" : ""}${card ? " with-card" : ""}${trouble ? " problem-veil" : ""} ${className}`}
      {...(card ? {} : { role: trouble ? "alert" : "status", "aria-live": trouble ? "assertive" : "polite" })}>
      <div className="environment-veil-stage">
        {waiting && <div className="startup-splash-glow" aria-hidden="true" />}
        {icon && iconFailed !== icon
          ? <img className="environment-veil-icon" src={icon} alt="" draggable="false" onError={() => setIconFailed(icon)} />
          : <CageLogo mood={waiting ? "work" : trouble ? "alarm" : "sleep"} intro={opensOnWait && !continued} />}
      </div>
      {card || <>
      <h2 key={title}>{title}</h2>
      <p className={`environment-veil-detail${note ? " environment-veil-note" : ""}`}>
        {note || <span key={detail}>{detail}</span>}
      </p>
      <div className="environment-veil-foot">
        {progress ? (
          <div className="environment-veil-bar" role="progressbar" aria-valuemin={0} aria-valuemax={100}
            aria-valuenow={Math.round(progress.fraction * 100)}>
            <i style={{ inlineSize: `${progress.fraction * 100}%` }} />
          </div>
        ) : waiting ? (
          <div className="startup-splash-dots" aria-hidden="true"><i /><i /><i /></div>
        ) : action}
        {control && <div className="environment-veil-control">{control}</div>}
      </div>
      </>}
    </div>
  );
}

// The environment's state over the browser or the Claude Desktop page
// (environment-veil.mjs). onStart starts the environment, onRecover brings
// a lost browser connection back; busy disables both. trouble: why it is not
// there (environment-trouble.mjs), as a card in place of the state and its
// button; onTool runs the card's tools. job: the one waited for, whose step
// says its time once it takes long.
export function EnvironmentVeil({ state, detail = "", busy = false, onStart, onRecover, trouble = null, onTool, job = null, className = "" }) {
  const tr = useTranslation();
  if (!state) return null;
  const action = state === "stopped" && onStart
    ? <button className="primary" disabled={busy} onClick={onStart}><Power size={16} />{tr("启动环境")}</button>
    : state === "lost" && onRecover
      ? <button className="primary" disabled={busy} onClick={onRecover}><RefreshCw size={16} />{tr("恢复浏览器")}</button>
      : null;
  const waiting = veilWaits(state);
  const card = !waiting && trouble ? <FailureCard key={trouble.id} failure={trouble.failure} onTool={onTool} onClose={trouble.close} /> : null;
  return <Veil waiting={waiting} title={tr(VEIL_TITLES[state])} detail={detail} action={action} trouble={state === "lost" || Boolean(card)} card={card}
    control={waiting && job ? <StepTook job={job} /> : null}
    className={`environment-veil-${state} ${className}`} />;
}
