import React, { useEffect, useMemo, useState } from "react";
import { Check, LoaderCircle, X } from "lucide-react";
import { useTranslation } from "./interface-language.mjs";
import { openOperationLog } from "./failure-card.jsx";
import { LONG_STEP_MS, STEP_JOB_NAMES, clock, desktopPercent, progressShare, stalledMinutes, stepCount } from "./job-steps.mjs";
import "./job-steps.css";

// useJobClock counts a job's times on between status reads, once a second
// while it runs.
export function useJobClock(job) {
  const base = useMemo(() => Date.now(), [job]);
  const [, tick] = useState(0);
  useEffect(() => {
    if (!job?.running) return undefined;
    const timer = setInterval(() => tick((n) => n + 1), 1000);
    return () => clearInterval(timer);
  }, [job?.running, job?.id]);
  const since = job?.running ? Math.max(0, Date.now() - base) : 0;
  return {
    elapsed: (job?.elapsed_ms || 0) + since,
    quiet: job?.running ? (job.quiet_ms || 0) + since : 0,
    // Nothing from a backend that does not time the step.
    stage: job?.running && job.stage_ms != null ? job.stage_ms + since : 0,
    step: (step) => (step.ms || 0) + (step.state === "running" ? since : 0),
  };
}

// openJobDetails opens 设置 › 关于, where an update's steps show (main.jsx).
export function openJobDetails() {
  window.dispatchEvent(new Event("cage-open-about"));
}

// useWatchedJob: the job of these kinds this page saw running. Its details
// stay after it ends, while the page is open; one that ended before shows
// nothing.
export function useWatchedJob(job, kinds) {
  const [watched, setWatched] = useState("");
  if (job?.running && kinds.includes(job.kind) && watched !== job.id) setWatched(job.id);
  return job?.id && job.id === watched ? job : null;
}

function StepMark({ state }) {
  if (state === "done") return <Check size={15} strokeWidth={2.6} />;
  if (state === "failed") return <X size={15} strokeWidth={2.6} />;
  if (state === "running") return <LoaderCircle size={15} className="spin" />;
  return <i />;
}

function LogLink() {
  const tr = useTranslation();
  return <button type="button" className="job-steps-log" onClick={openOperationLog}>{tr("操作日志")}</button>;
}

// StepTook: 已 1:32 and 操作日志 next to the step of a job that has taken
// LONG_STEP_MS, by this step's own time (stage_ms). In an element of its own:
// the number changes every second, the step's text beside it must not, and a
// screen reader hears neither the seconds nor the line again.
export function StepTook({ job }) {
  const tr = useTranslation();
  const { stage } = useJobClock(job);
  if (stage < LONG_STEP_MS) return null;
  return <span className="step-took" aria-live="off"><span aria-hidden="true">{tr("已 {0}", clock(stage))}</span><LogLink /></span>;
}

// JobStepList is an update's steps in its card on 设置 › 关于:
// done ones with their time, the running one with its own, two quiet minutes
// said as such, a failed one with the log.
export function JobStepList({ job }) {
  const tr = useTranslation();
  const time = useJobClock(job);
  const count = stepCount(job);
  const quiet = stalledMinutes(time.quiet);
  const failed = !job.running && (job.error || job.canceled);
  const name = tr(STEP_JOB_NAMES[job.kind] || job.stage || "");
  const head = job.running ? `${count.at}/${count.total} · ${clock(time.elapsed)}`
    : failed ? tr(job.canceled ? "已取消" : "失败")
      : tr("已完成 · 用时 {0}", clock(time.elapsed));
  return <div className={`job-steps${failed ? " failed" : !job.running ? " finished" : ""}`} role="group" aria-label={name}>
    <div className="job-steps-head" role="status">{head}</div>
    <ol>
      {job.steps.map((step) => {
        const stalled = step.state === "running" && quiet > 0;
        return <li key={step.key} className={`${step.state || "waiting"}${stalled ? " stalled" : ""}`}
          aria-current={step.state === "running" ? "step" : undefined}>
          <span className="job-steps-mark" aria-hidden="true"><StepMark state={step.state} /></span>
          <span className="job-steps-label">{tr(step.label)}</span>
          <span className="job-steps-detail">
            {stalled ? <>{tr("已 {0} 分钟没有新进展", quiet)}<LogLink /></>
              : step.state === "failed" ? <>{tr(job.canceled ? "已取消" : "失败")}<LogLink /></>
                : step.state ? clock(time.step(step)) : ""}
          </span>
        </li>;
      })}
    </ol>
  </div>;
}

// DesktopJobProgress is a Claude Desktop install, update or repair in its row on
// 设置 › 关于: the step, the percent and a bar; done or failed, the result.
export function DesktopJobProgress({ job }) {
  const tr = useTranslation();
  const time = useJobClock(job);
  const percent = desktopPercent(job);
  const failed = !job.running && (job.error || job.canceled);
  const label = job.running ? tr(job.setup_progress?.label || job.message || "")
    : failed ? tr(job.canceled ? "已取消" : "失败") : tr("已完成 · 用时 {0}", clock(time.elapsed));
  return <div className={`job-desktop${failed ? " failed" : !job.running ? " finished" : ""}`} role="group" aria-label={tr({ "claude-desktop-update": "更新 Claude Desktop", "claude-desktop-repair": "修复 Claude Desktop" }[job.kind] || "安装 Claude Desktop")}>
    <div className="job-desktop-line" role="status">
      <span className="job-steps-label">{label}</span>
      <span className="job-steps-detail">{job.running ? <>{percent != null && `${percent}% · `}{clock(time.elapsed)}</> : failed ? <LogLink /> : null}</span>
    </div>
    {job.running && percent != null && <div className="job-desktop-bar" role="progressbar" aria-valuemin={0} aria-valuemax={100} aria-valuenow={percent}
      aria-label={label}><span style={{ width: `${percent}%` }} /></div>}
  </div>;
}

// JobBar: what is done, and the running part breathing after it, as on the
// home card's edge (StepEdge); without a measure (PENDING_BAR) the whole
// length breathes.
export const PENDING_BAR = { done: 0, current: 1, pending: true };
export function JobBar({ bar, label }) {
  return <div className="job-desktop-bar" role="progressbar" aria-label={label} aria-valuemin={0} aria-valuemax={100}
    aria-valuenow={bar.pending ? undefined : Math.round(bar.done * 100)}>
    {bar.done > 0 && <span style={{ width: `${bar.done * 100}%` }} />}
    {bar.current > 0 && <i style={{ left: `${bar.done * 100}%`, width: `${bar.current * 100}%` }} />}
  </div>;
}

// StepCount is the card's status line tail: · 2/8 · 3:12.
export function StepCount({ job }) {
  const time = useJobClock(job);
  const count = stepCount(job);
  if (!count || !job.running) return null;
  return <span className="job-step-count"> · {count.at}/{count.total} · {clock(time.elapsed)}</span>;
}

// StepEdge is the thin bar along the card's bottom edge.
export function StepEdge({ job }) {
  const tr = useTranslation();
  const share = progressShare(job);
  const count = stepCount(job);
  if (!share || !job.running) return null;
  return <div className="job-steps-edge" role="progressbar" aria-label={tr(STEP_JOB_NAMES[job.kind] || job.stage || "")}
    aria-valuemin={0} aria-valuemax={count.total} aria-valuenow={count.done}>
    <span style={{ width: `${share.done * 100}%` }} />
    {share.current > 0 && <i style={{ left: `${share.done * 100}%`, width: `${share.current * 100}%` }} />}
  </div>;
}
