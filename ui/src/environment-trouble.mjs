// Why the environment is not there although the user wants it, for one card
// on whichever page shows that: a start that failed (the job's own failure),
// or the virtual machine ending by itself.
//
// Only an end this window saw makes a card. The record of an end stays on the
// disk until the next start, and a computer shut down with the environment
// running can leave one too: a card for what is only read would greet the
// user every morning. The environment card still names such an end.
import { useState } from "react";
import { STARTING_JOBS, vmEndReason } from "./environment-veil.mjs";
import { failureFromText } from "./failure-text.mjs";

// The ends nobody asked for (vmEndKind, internal/workbench guest_reboot.go).
// Not among them: poweroff, asked for inside the environment; reboot, after
// which Cage starts it again; host, Windows ending its session.
const FAULTS = new Set(["crash", "exit", "panic"]);

export const NOTHING_SEEN = { running: false, job: "", end: "", up: "" };
const same = (a, b) => Object.keys(NOTHING_SEEN).every((key) => a[key] === b[key]);

// seeStatus follows the environment from one status to the next.
//   running, job  it ran, with no job stopping or starting it, and the last
//                 job then
//   end           the time of the end that came out of that; its record comes
//                 a moment after the machine has gone
//   up            the last job when it was ready: a start's failure is over
//                 once the browser answered after all
// A job that starts or stops the environment is what was asked for next, also
// one that ran between two statuses: it explains any end by itself.
export function seeStatus(seen, status) {
  if (!status) return seen;
  const { job } = status, id = job?.id || "";
  const changes = Boolean(job) && (job.kind === "stop" || STARTING_JOBS.has(job.kind));
  let next = seen;
  if (changes && job.running) next = { ...NOTHING_SEEN, up: seen.up };
  else if (status.vm_running) next = { running: true, job: id, end: "", up: status.ready ? id : seen.up };
  else if (seen.running && changes && id !== seen.job) next = { ...NOTHING_SEEN, up: seen.up };
  else if (seen.running && status.vm_end) next = { ...seen, running: false, end: status.vm_end.time || "" };
  return same(next, seen) ? seen : next;
}

// endFailure is the card of an end that is a fault, or null. The reboots are
// counted over guest_reboot.go's guestRebootWindow, ten minutes.
export function endFailure(end, tr) {
  const card = { level: "error", next: "启动环境", tools: ["start", "diagnostics"] };
  if (end?.reboots) return { ...card, lead: "环境已停止", reason: tr("原因是环境内部反复重启（10 分钟内 {0} 次），没有再自动启动", end.reboots) };
  return end && FAULTS.has(end.kind) ? { ...card, lead: "环境意外停止", reason: tr("原因是{0}", vmEndReason(end, tr)) } : null;
}

// startFailure: the start's own three lines, or its text where the backend
// had only that (QEMU's own words).
const START_TOOLS = ["start", "log", "diagnostics"];
const startFailure = (job) => job.failure || failureFromText(job.error, START_TOOLS)
  || { level: "error", lead: job.message || "启动环境失败", note: job.error, tools: START_TOOLS };

// environmentTrouble is { id, failure } for the card, or null: none while a
// job runs, nor once the environment is ready. job is the last job. An end
// this window saw is newer than any start (seeStatus). id names what the card
// is about, so that one put away stays away.
export function environmentTrouble({ status, job, seen, tr }) {
  if (!status || status.ready || status.job?.running) return null;
  const end = status.vm_running ? null : status.vm_end;
  const fault = end && seen.end && seen.end === end.time ? endFailure(end, tr) : null;
  if (fault) return { id: "end:" + end.time, ended: true, failure: fault };
  const failed = job?.error && !job.canceled && STARTING_JOBS.has(job.kind) && job.id !== seen.up;
  return failed ? { id: job.id, failure: startFailure(job) } : null;
}

// useEnvironmentTrouble: that card for the pages, with close to put it away.
// connection: another computer's environment has not been seen yet.
export function useEnvironmentTrouble({ status, job, connection, tr }) {
  const [seen, setSeen] = useState({ connection, status: NOTHING_SEEN });
  const now = seeStatus(seen.connection === connection ? seen.status : NOTHING_SEEN, status);
  if (seen.connection !== connection || now !== seen.status) setSeen({ connection, status: now });
  const [away, setAway] = useState("");
  const trouble = environmentTrouble({ status, job, seen: now, tr });
  return { away, trouble: trouble && trouble.id !== away ? { ...trouble, close: () => setAway(trouble.id) } : null };
}
