// The sign of a wait (a spinner, 正在…): none for one that is over at once,
// and one that did show stays long enough to be seen. begin() with what turns
// the sign on and off; the function it returns ends the wait, and resolves
// once the sign may go.
import { SHOW_WAIT_AFTER } from "./screen-connection.mjs";
import { MIN_BUSY_MS } from "./status-phase.mjs";

export function beginWait(show, { timers = globalThis, now = () => Date.now() } = {}) {
  let shown = null;
  const timer = timers.setTimeout(() => { shown = now(); show(true); }, SHOW_WAIT_AFTER);
  return async () => {
    timers.clearTimeout(timer);
    if (shown === null) return;
    const left = MIN_BUSY_MS - (now() - shown);
    if (left > 0) await new Promise((resolve) => timers.setTimeout(resolve, left));
    show(false);
  };
}
