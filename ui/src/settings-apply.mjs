import { useEffect, useRef, useSyncExternalStore } from "react";
import { failureOf } from "./failure-text.mjs";
import { followSaved } from "./settings-pending.mjs";

// What 设置 is applying, kept outside its page (settings.jsx applyAll). A node
// in another country is several requests: the route, the restart its time zone
// waits for, the settings changed with it. The page may close meanwhile (← and
// the other sections leave at once): the rest still runs, the page opened
// again shows 应用中 with the same changes (draftOf), and how it ends goes to
// the page on screen, or without one to the workbench (useUnseenFailure).
let applying = null;
let latest = null; // the last one begun, ended or not
let page = null;
let unseen = null;
const listeners = new Set();
const subscribe = (listener) => {
  listeners.add(listener);
  return () => listeners.delete(listener);
};
const readUnseen = () => unseen;
const setUnseen = (next) => {
  unseen = next;
  listeners.forEach((listener) => listener());
};

export const applyInProgress = () => applying;

// draftOf is the draft of an apply over the settings saved now (current):
// apply.saved are the ones it was made from, so what differs from them is the
// user's, and the rest follows what the backend saved meanwhile (the new
// node's IP rule, the time zone of its exit). Taken as it was at the click,
// the old node's rule would show as a change to apply to the new node.
export const draftOf = (apply, current) => followSaved(apply.draft, apply.saved, current);

// showApply names the settings page on screen: ended(apply, result) hears the
// end of an apply, also one begun on a page closed since. Returns what takes
// the page away again.
export function showApply(ended) {
  page = ended;
  return () => { if (page === ended) page = null; };
}

// runApply runs steps, which resolve to how the apply ended:
//   { ok: true }
//   { canceled: true }                nothing to say
//   { step, error, shown }            shown: its own controls say why
//   { step: "settings", job, error }  the settings' job failed
// apply is what the page shows meanwhile; its start() goes on with 保存并启动环境
// after the page is gone. readJob reads the job the backend has now.
// The failure an earlier apply left goes as this one begins: what stores
// 计算资源 is no job, and only a later job would take it away otherwise.
export async function runApply(apply, steps, readJob = async () => null) {
  applying = latest = apply;
  setUnseen(null);
  let result;
  try { result = await steps(); }
  catch (error) { result = { error }; }
  applying = null;
  if (page) { page(apply, result); return; }
  if (result.ok) { apply.start?.(); return; }
  // A job that failed says so by itself, in the status bar and on home. A
  // request the backend refused left nothing behind but this; one the user
  // stopped has nothing to say.
  if (!result.error || result.error.jobEnded || result.error.canceled) return;
  const job = await readJob().catch(() => null);
  if (latest !== apply) return;
  setUnseen({ ...failedStep(result.step, result.error), after: job?.id || "" });
}

// The steps by the name their job goes by, and what does each again.
const STEPS = {
  resources: { lead: "应用资源配置失败", next: "重新应用设置", tools: ["settings:resources"] },
  route: { lead: "应用代理节点失败", next: "重新应用节点", tools: ["settings:network"] },
  settings: { lead: "应用设置失败", next: "重新应用设置", tools: [] },
  restart: { lead: "重启环境失败", next: "保存工作后重启环境", tools: ["restart"] },
};
let count = 0;

// stepFailure is why a step failed, for a failure card: its job's own failure,
// else the refusal under the step's name.
export function stepFailure(step, error) {
  const { lead, next, tools } = STEPS[step] || STEPS.settings;
  const own = failureOf(error);
  if (own) return own.lead ? own : { ...own, lead };
  const reason = error.unreachable ? "工作台连接中断" : String(error.message).replace(/[。.]+$/, "");
  return { level: "error", lead, reason: `原因是${reason}`, next, tools };
}

// failedStep is a refused step in the shape of the failed job it did not
// become, for the status bar and home.
function failedStep(step, error) {
  const failure = stepFailure(step, error);
  const next = failure.next ? `解决建议：${failure.next}。` : "";
  return { id: `apply-${++count}`, kind: "settings", running: false, stage: failure.lead, error: `${failure.lead}，${failure.reason}。${next}`, failure };
}

// useUnseenFailure is that failure, until a later job says something newer, as
// a failed job's is, or another apply begins. status is the last status read;
// it may still name the job before the failure, which is no later one.
export function useUnseenFailure(status) {
  const failed = useSyncExternalStore(subscribe, readUnseen, readUnseen);
  const job = status?.job?.id || "";
  const known = useRef([]);
  useEffect(() => { if (failed) known.current = [failed.after, job]; }, [failed]);
  useEffect(() => { if (failed && job && !known.current.includes(job)) setUnseen(null); }, [failed, job]);
  return failed;
}
