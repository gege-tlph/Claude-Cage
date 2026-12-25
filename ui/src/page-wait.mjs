import { useEffect, useLayoutEffect, useRef, useState } from "react";
import { SHOW_WAIT_AFTER } from "./screen-connection.mjs";
import { MIN_BUSY_MS } from "./status-phase.mjs";
import { errorText, localizeFailure, operationName } from "./error-message.mjs";

// createWait times 正在读取… and a spinner that says the same: neither shows
// for an answer that comes within SHOW_WAIT_AFTER, and once shown it stays
// MIN_BUSY_MS, so that it never flickers. onChange(shown) is called when it
// comes and goes. Timers are injected for tests.
export function createWait(onChange, {
  now = () => performance.now(),
  setTimer = setTimeout,
  clearTimer = clearTimeout,
} = {}) {
  let shown = false, since = 0, timer = null;
  const later = (ms, next) => {
    clearTimer(timer);
    timer = setTimer(() => {
      timer = null;
      shown = next;
      since = now();
      onChange(next);
    }, ms);
  };
  const stop = () => {
    clearTimer(timer);
    timer = null;
  };
  return {
    begin() {
      if (shown) stop();
      else if (timer === null) later(SHOW_WAIT_AFTER, true);
    },
    end() {
      if (shown) later(Math.max(0, MIN_BUSY_MS - (now() - since)), false);
      else stop();
    },
    dispose: stop,
  };
}

// useWait is what a page shows while something is being read (waiting):
// "quiet" nothing yet, "shown" 正在读取…, "" what has been read. The content
// comes in the same frame as "", also when the words had to stay a little.
export function useWait(waiting) {
  const [shown, setShown] = useState(false);
  const wait = useRef(null);
  if (!wait.current) wait.current = createWait(setShown);
  useLayoutEffect(() => {
    if (waiting) wait.current.begin();
    else wait.current.end();
  }, [waiting]);
  useEffect(() => () => wait.current.dispose(), []);
  return shown ? "shown" : waiting ? "quiet" : "";
}

// readReason is why a GET of path failed, for 「读取…失败，原因是{0}」. The
// messages api() words itself open with the step that failed, which the line
// already names.
export function readReason(path, error, tr) {
  const step = operationName(path);
  if (error.message === localizeFailure(tr, errorText.connection, step)) return tr("与 Cage lite 后台的连接已中断");
  const lead = localizeFailure(tr, errorText.http, step, error.status, "");
  if (error.message === localizeFailure(tr, errorText.invalidResponse, step)) return tr("后台返回的结果格式无效");
  return error.message.startsWith(lead) ? error.message.slice(lead.length) : error.message;
}
