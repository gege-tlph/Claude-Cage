// One press, one request (use-press.js). From the press until what it changed
// is on screen, another press sends nothing. Most requests answer in a
// moment, and a spinner that came and went with them would flicker: it shows
// after SHOW_WAIT_AFTER, and then stays for MIN_BUSY_MS.
//   idle  takes a press
//   held  sent, and nothing to see yet
//   busy  the button that was pressed turns
import { SHOW_WAIT_AFTER } from "./screen-connection.mjs";
import { MIN_BUSY_MS } from "./status-phase.mjs";

export const IDLE = { phase: "idle", key: "" };

// A request that nothing answers for this long gives its button back.
export const SILENCE_MS = 60_000;

// createPress drives one action, or several that wait for each other: key
// names the one pressed. run(action, key, onSilence) resolves or rejects as
// the action does, and to undefined, sending nothing, during another. The
// action calls the function it is given once its request has an answer.
// Without one for SILENCE_MS onSilence is called and the next press is taken;
// the action goes on, and an answer that still comes is worth what it always
// is. What onSilence gives back is called then. Timers are injected for tests.
export function createPress(onChange, { now = () => performance.now(), setTimer = setTimeout, clearTimer = clearTimeout } = {}) {
  let phase = "idle", shown = 0, timer = 0, waiting = 0;
  const set = (next, key = "") => {
    phase = next;
    onChange(next === "idle" ? IDLE : { phase, key });
  };
  return {
    get phase() { return phase; },
    async run(action, key = "", onSilence) {
      if (phase !== "idle") return undefined;
      set("held", key);
      timer = setTimer(() => { shown = now(); set("busy", key); }, SHOW_WAIT_AFTER);
      // Once only: after a silence the button may be at work for another press.
      let ended = false, answeredLate;
      const end = () => {
        if (ended) return;
        ended = true;
        clearTimer(timer);
        if (phase === "busy") timer = setTimer(() => set("idle"), Math.max(0, shown + MIN_BUSY_MS - now()));
        else set("idle");
      };
      const silence = waiting = setTimer(() => { end(); answeredLate = onSilence?.(); }, SILENCE_MS);
      try { return await action(() => clearTimer(silence)); }
      finally {
        clearTimer(silence);
        end();
        answeredLate?.();
      }
    },
    dispose() { clearTimer(timer); clearTimer(waiting); },
  };
}

// An answer is worth waiting for, but not without end: what the press holds
// must come free when nothing answers any more.
export const atMost = (promise, ms, setTimer = setTimeout) =>
  Promise.race([promise, new Promise((resolve) => { setTimer(resolve, ms); })]);
