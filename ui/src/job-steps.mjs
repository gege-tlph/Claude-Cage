// A long job's steps (job_steps.go): how far it is, its clock, and when it
// has gone quiet. Pure, for job-steps.jsx, the card and the status bar.

// After two minutes without output the running step says so:
// an honest 已 N 分钟没有新进展 instead of a spinner that never changes.
export const STALL_MS = 120000;

// A step says how long it has taken from here on: a start's usual minute
// passes without a clock on it.
export const LONG_STEP_MS = 90000;

// The job names its step list carries (the job's own stage changes with
// each message).
export const STEP_JOB_NAMES = {
  "environment-tools": "更新环境工具",
  "environment-update": "更新环境组件",
};

// The jobs whose details are on 设置 › 关于: the home card's
// 查看详情 goes there.
export const ABOUT_JOBS = ["environment-tools", "environment-update", "claude-desktop-install", "claude-desktop-update", "claude-desktop-repair"];

export function aboutJob(job) {
  return Boolean(job?.kind) && ABOUT_JOBS.includes(job.kind);
}

export const INSTALL_PHASES = ["desktop", "desktop-app"];

// desktopPercent: the bar of a Claude Desktop install or of a plugin
// desktop application's install or update, counted in thousandths
// (desktop_install_progress.go), as a whole percent.
export function desktopPercent(job) {
  const progress = job?.setup_progress;
  if (!INSTALL_PHASES.includes(progress?.phase) || !progress.total || progress.received == null) return null;
  return Math.max(0, Math.min(100, Math.floor((progress.received / progress.total) * 100)));
}

// stepCount: at is the step under way (1-based), of total.
export function stepCount(job) {
  const steps = job?.steps;
  if (!steps?.length) return null;
  const done = steps.filter((step) => step.state === "done").length;
  const current = steps.findIndex((step) => step.state === "running" || step.state === "failed");
  return { done, total: steps.length, at: current >= 0 ? current + 1 : Math.max(1, Math.min(done, steps.length)) };
}

const pad = (value) => String(value).padStart(2, "0");

// clock: 0:21, 3:12, 1:02:09.
export function clock(ms) {
  const seconds = Math.max(0, Math.floor((ms || 0) / 1000));
  const hours = Math.floor(seconds / 3600);
  const minutes = Math.floor((seconds % 3600) / 60);
  return hours ? `${hours}:${pad(minutes)}:${pad(seconds % 60)}` : `${minutes}:${pad(seconds % 60)}`;
}

// stalledMinutes: whole minutes without output, once past STALL_MS.
export function stalledMinutes(quietMs) {
  return quietMs >= STALL_MS ? Math.floor(quietMs / 60000) : 0;
}

// progressShare: the done steps' share, and the running step's, for the
// card's edge.
export function progressShare(job) {
  const count = stepCount(job);
  if (!count) return null;
  const running = job.steps.some((step) => step.state === "running") ? 1 : 0;
  return { done: count.done / count.total, current: running / count.total };
}
