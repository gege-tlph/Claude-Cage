// Names the host screen's refresh rate to the environment
// (POST /api/display/refresh), whose GPU outputs run at it within a limit.
// The guest forgets the rate when it restarts: the reporter names it again
// each time the environment comes up, and each time the rate changes while
// it is up. A failed report is tried again after retryDelay, at most
// retries times, then waits for the next change.
export function createRefreshReporter({ send, retryDelay = 3000, retries = 5, setTimer = setTimeout, clearTimer = clearTimeout }) {
  let up = false, hz = null, sent = null, sending = false, failures = 0, timer, disposed = false;
  const flush = async () => {
    clearTimer(timer);
    timer = undefined;
    if (disposed || sending || !up || !hz || hz === sent) return;
    const value = hz;
    sending = true;
    try {
      await send(value);
      sent = value;
      failures = 0;
    } catch {
      failures++;
      if (failures <= retries) timer = setTimer(flush, retryDelay);
    } finally {
      sending = false;
    }
    if (!timer && up && hz && hz !== sent && failures === 0) flush();
  };
  return {
    // Whether the environment is up (running and ready).
    environment(isUp) {
      isUp = Boolean(isUp);
      if (isUp === up) return;
      up = isUp;
      if (!up) sent = null;
      failures = 0;
      flush();
    },
    // The screen's refresh rate in hertz, or null where it is not known.
    rate(value) {
      const next = Number.isFinite(value) && value > 0 ? Math.round(value) : null;
      if (next === hz) return;
      hz = next;
      failures = 0;
      flush();
    },
    dispose() {
      disposed = true;
      clearTimer(timer);
    },
  };
}
