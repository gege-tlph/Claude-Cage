// Names the host screen's refresh rate to the environment
// (POST /api/display/refresh), whose GPU outputs run at it within a limit.
// The guest forgets the rate when it restarts: the reporter names it again
// each time the environment comes up, and each time the rate changes while
// it is up. A failed report is tried again after retryDelay, at most
// retries times, then waits for the next change.
//
// One report is out at a time. Each stop of the environment starts a new
// generation: a report that ends after a stop only frees the sender, its
// answer is not kept, and the rate is checked again for the environment that
// runs now.
export function createRefreshReporter({ send, retryDelay = 3000, retries = 5, setTimer = setTimeout, clearTimer = clearTimeout }) {
  let up = false, hz = null, sent = null, sending = false, failures = 0, timer, disposed = false, generation = 0;
  const flush = () => {
    clearTimer(timer);
    timer = undefined;
    if (disposed || sending || !up || !hz || hz === sent) return;
    const value = hz, started = generation;
    sending = true;
    let reply;
    try {
      reply = Promise.resolve(send(value));
    } catch (error) {
      reply = Promise.reject(error);
    }
    void reply.then(() => ended(started, value, true), () => ended(started, value, false));
  };
  const ended = (started, value, delivered) => {
    sending = false;
    if (started !== generation) return flush();
    if (delivered) {
      sent = value;
      failures = 0;
      return flush();
    }
    failures++;
    if (failures <= retries && !disposed) timer = setTimer(flush, retryDelay);
  };
  return {
    // Whether the environment is up (running and ready).
    environment(isUp) {
      isUp = Boolean(isUp);
      if (isUp === up) return;
      up = isUp;
      if (!up) {
        sent = null;
        generation++;
      }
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
