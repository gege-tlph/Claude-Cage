// The workbench's own connection to the backend, as its status read tells it
// (main.jsx). Most breaks are over within a second: a backend that restarts, a
// request the desktop gateway could not pass on. Such a break is only
// reconnecting: the status is read again, the reads of the pages wait for it
// (api.js), and nothing on the page says so. onChange names the break once it
// has lasted, and with it every place that shows a lost connection.
//
// It has lasted when
//   - no request got through for LOST_AFTER, LOST_FAILURES of them in a row,
//     and one more asked then does not either;
//   - or a request went out SILENT_AFTER ago and nothing has answered since. One
//     without an answer for ANSWER_WITHIN counts as a failure, but it is not
//     taken back: a late answer is as good as any. A backend that answers late
//     is slow, not gone: after such an answer the next ones have twice its
//     time (SILENT_MOST at most), until one comes within ANSWER_WITHIN again.
// An answer of any kind ends the break. One that says the backend failed
// (500), or refuses the request, is named at once.
//
// Nothing is counted while the window is not seen or the workbench is locked,
// nor while the computer sleeps: the time starts over after that, with a new
// request.

import { translate } from "./message-catalog.mjs";

export const RETRY_AFTER = 1_000;
// While the window is not seen: as often as the status is read then.
export const RETRY_UNSEEN = 15_000;
export const LOST_AFTER = 5_000;
export const LOST_FAILURES = 3;
export const ANSWER_WITHIN = 5_000;
export const SILENT_AFTER = 10_000;
export const SILENT_MOST = 60_000;
// During a wait or a break the time is looked at every BEAT. More than ASLEEP
// since the last look: the computer slept, and every timer with it.
export const BEAT = 1_000;
export const ASLEEP = 4_000;

// unreachable: the request did not get through, as opposed to an answer the
// backend gave: no answer at all, one cut off on its way (a TypeError), or the
// desktop gateway's own for a backend that is gone or stuck (api.js gateway).
// A TimeoutError is a read of the page's own given up (AbortSignal.timeout).
export const unreachable = (error) =>
  Boolean(error?.unreachable || error?.gateway || error?.cause instanceof TypeError || error?.name === "TimeoutError");
// The backend answers the status without asking anyone else: a 502 or a 504
// of it is always the gateway's, whatever it says.
const statusUnreachable = (error) => unreachable(error) || [502, 504].includes(error.status) || error instanceof TypeError;

// send(signal) asks for the status. onChange(message): why the connection is
// lost, "" once it is not. watching: see watch().
export function workbenchConnection({ send, onChange = () => {}, watching = true, timers = globalThis, now = () => Date.now() }) {
  // The requests without an answer, oldest first: the oldest one, however long
  // it takes, and the newest. More would use up the few connections a page has.
  let requests = [],
    // The newest, until it is answered, fails or counts as a failure.
    current = null,
    count = 0,
    // Who waits: { after, done }, for the answer to a request later than after.
    waiting = [],
    failures = 0,
    reason = null,
    looked = null,
    // When the time last started over: a request from before it has slept, or
    // waited for the unlock, and says nothing of how long an answer takes.
    began = -Infinity,
    // How long the backend may stay silent now.
    silentAfter = SILENT_AFTER,
    message = "",
    disposed = false;
  const handles = new Map();
  const clear = (...names) => {
    for (const name of names) {
      timers.clearTimeout(handles.get(name));
      handles.delete(name);
    }
  };
  const later = (name, delay, run) => {
    clear(name);
    handles.set(name, timers.setTimeout(() => {
      handles.delete(name);
      // After a sleep the time has started over, and this timer with it.
      if (!slept()) run();
    }, delay));
  };
  const look = () => {
    looked = now();
    later("look", BEAT, look);
  };
  const slept = () => {
    const asleep = looked !== null && Math.abs(now() - looked) > ASLEEP;
    if (looked !== null) looked = now();
    if (asleep) began = now();
    if (asleep && watching) startOver();
    return asleep && watching;
  };

  // Lost: whoever waits to ask again has waited in vain.
  const say = (next) => {
    if (next === message) return;
    message = next;
    onChange(next);
    if (next) finish((one) => one.unlessLost, null);
  };
  const finish = (which, result) => {
    const done = waiting.filter(which);
    waiting = waiting.filter((one) => !done.includes(one));
    for (const one of done) one.done(result);
  };
  const silence = () => Object.assign(new Error(translate("等待后台响应超时。请检查环境负载，恢复连接后核对操作是否已生效。")), { unreachable: true });

  const ask = () => {
    const sent = current = { number: ++count, at: now(), control: new AbortController() };
    for (const extra of requests.splice(1)) extra.control.abort();
    requests.push(sent);
    clear("again");
    if (watching && !handles.has("silent")) later("silent", silentAfter, () => say((requests.length ? silence() : reason).message));
    later("unanswered", ANSWER_WITHIN, () => failed(silence(), true));
    look();
    Promise.resolve().then(() => send(sent.control.signal)).then((value) => ended(sent, { value }), (error) => ended(sent, { error }));
  };
  const failed = (error, unanswered = false) => {
    current = null;
    reason = error;
    clear("unanswered");
    if (watching) {
      failures += 1;
      // A request in time to end the break as it is named would flash the page.
      if (failures === 1) later("lost", LOST_AFTER, () => { if (!current) ask(); });
      // With a slow backend the silence alone says when it has lasted.
      if (message || (failures >= LOST_FAILURES && !handles.has("lost") && !(unanswered && silentAfter > SILENT_AFTER))) say(error.message);
    }
    later("again", watching ? RETRY_AFTER : RETRY_UNSEEN, ask);
  };
  const ended = (sent, result) => {
    slept();
    // Given up meanwhile: the answer came another way.
    if (disposed || !requests.includes(sent)) return;
    requests = requests.filter((one) => one !== sent);
    if (result.error && statusUnreachable(result.error)) {
      // One that went unanswered before has been counted.
      if (sent === current) failed(result.error);
      return;
    }
    if (sent.at >= began) {
      const took = now() - sent.at;
      silentAfter = took <= ANSWER_WITHIN ? SILENT_AFTER : Math.min(Math.max(2 * took, SILENT_AFTER), SILENT_MOST);
    }
    for (const other of requests) other.control.abort();
    requests = [];
    current = looked = null;
    failures = 0;
    clear("lost", "silent", "unanswered", "again", "look");
    say(result.error ? result.error.message : "");
    finish((one) => one.after < sent.number, result);
    if (waiting.length && !current) ask();
  };
  const startOver = () => {
    began = now();
    failures = 0;
    looked = null;
    clear("lost", "silent", "unanswered", "again", "look");
    if (waiting.length) ask();
  };
  const wait = (one) => {
    slept();
    waiting.push(one);
    if (!current && !handles.has("again")) ask();
  };

  return {
    // The next answer, however long it takes: the status, or the error the
    // backend gave.
    read: () => new Promise((resolve, reject) => {
      wait({ after: 0, done: ({ error, value }) => (error ? reject(error) : resolve(value)) });
    }),
    // For a request that did not get through: true once the backend answers
    // one sent from now on, false when the connection is lost instead.
    back: (signal) => new Promise((resolve, reject) => {
      if (disposed || message) { resolve(false); return; }
      if (signal?.aborted) { reject(signal.reason); return; }
      const abort = () => {
        waiting = waiting.filter((other) => other !== one);
        reject(signal.reason);
      };
      const one = { after: count, unlessLost: true, done: (result) => {
        signal?.removeEventListener("abort", abort);
        resolve(Boolean(result));
      } };
      signal?.addEventListener("abort", abort, { once: true });
      wait(one);
    }),
    // on: the window is seen, and unlocked.
    watch(on) {
      if (on === watching) return;
      watching = on;
      if (on) startOver();
      else {
        failures = 0;
        clear("lost", "silent");
      }
    },
    dispose() {
      disposed = true;
      clear(...handles.keys());
      for (const one of requests) one.control.abort();
      requests = [];
      finish((one) => one.unlessLost, null);
    },
  };
}
