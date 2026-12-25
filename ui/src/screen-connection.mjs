// The remote screen's connection as the viewer sees it (RemoteView in
// views.jsx). A blip must not cover the screen: the last frame
// stays, dimmed, under 正在重新连接, and only a connection that stays away
// becomes the veil 画面连接已断开 with its button. An outage escalates once
// (frozen frame, then veil) and never back; retries change nothing shown.
//
// Phases:
//   idle        the screen is not wanted (another page, a hidden window)
//   blank       just opened: the waiting veil is there but not yet visible
//   connecting  the first connection takes longer: 正在连接画面
//   live        connected; a cover (the waiting veil or the frozen frame)
//               stays until the first frame of the new connection is drawn
//   frozen      dropped: the last frame, dimmed, under 正在重新连接
//   lost        away for LOST_AFTER, or flapping: 画面连接已断开 + 重新连接画面
//
// The view asks for a connection when onAttempt(id) is called and reports
// on that id: connected(id), framed(id) (its first frame), failed(id) (the
// attempt failed or the connection dropped). Reports on any other id are
// late news from a connection already given up and are ignored.

// A connection made within this time shows no veil at all.
export const SHOW_WAIT_AFTER = 400;
// Not back after this long: the frozen frame gives way to the veil.
export const LOST_AFTER = 5_000;
// Away this long: the Claude Desktop page also offers to reopen the app.
export const REOPEN_AFTER = 30_000;
// A connection shorter than this flaps: it does not end the outage.
export const STABLE_AFTER = 1_000;
// Retries while the screen may still come back quickly, then every SLOW_RETRY.
export const QUICK_RETRIES = [250, 500, 1_000];
export const SLOW_RETRY = 5_000;
// An attempt that has not connected by then is given up and retried.
export const ATTEMPT_TIMEOUT = 10_000;
// A connection that draws nothing by then uncovers what it has.
export const FRAME_WAIT = 1_000;
// How long a cover takes to fade out over the new picture.
export const FADE_MS = 150;
// A GPU output's connection outlives the window, minimized or in the tray, by
// this much (watchAway).
export const KEPT_AFTER_WINDOW = 300_000;

// Tells onAway whether the window has been gone for KEPT_AFTER_WINDOW: no as
// soon as it is back. Returns how to stop waiting.
export function watchAway(windowVisible, onAway, timers = globalThis) {
  if (windowVisible) { onAway(false); return undefined; }
  const timer = timers.setTimeout(() => onAway(true), KEPT_AFTER_WINDOW);
  return () => timers.clearTimeout(timer);
}

const keys = ["phase", "veil", "pending", "frozen", "label", "leaving", "reopen", "retrying", "connected", "shown"];

export function screenConnection({ onChange = () => {}, onAttempt = () => {}, timers = globalThis, now = () => Date.now() } = {}) {
  let phase = "idle",
    // What still covers a live connection until its first frame: "waiting" or "frozen".
    cover = "",
    // The phase a live connection came from (blank, connecting, frozen).
    from = "",
    fading = "",
    reopen = false,
    retrying = false,
    outage = false,
    outageStart = 0,
    failures = 0,
    pausedAt = 0,
    running = false,
    attemptId = 0,
    active = 0,
    connected = false,
    framed = false,
    stable = false,
    disposed = false,
    last = null;
  const handles = new Map();
  const clear = (name) => {
    if (!handles.has(name)) return;
    timers.clearTimeout(handles.get(name));
    handles.delete(name);
  };
  const clearAll = () => { for (const name of [...handles.keys()]) clear(name); };
  const later = (name, delay, run) => {
    clear(name);
    handles.set(name, timers.setTimeout(() => {
      handles.delete(name);
      if (!disposed) run();
    }, Math.max(0, delay)));
  };

  const display = () => {
    const waiting = phase === "blank" || phase === "connecting" || (phase === "live" && cover === "waiting");
    return {
      phase,
      veil: waiting ? "waiting" : phase === "lost" ? "resting" : "",
      // The waiting veil is there but not yet shown.
      pending: phase === "blank",
      frozen: phase === "frozen" || (phase === "live" && cover === "frozen"),
      label: phase === "frozen",
      leaving: fading,
      reopen: phase === "lost" && reopen,
      retrying: phase === "lost" && retrying,
      connected,
      shown: phase === "live" && !cover,
    };
  };
  const emit = () => {
    const next = display();
    if (last && keys.every(key => last[key] === next[key])) return;
    last = next;
    onChange(next);
  };

  const fadeOut = (kind) => {
    fading = kind;
    later("fade", FADE_MS, () => { fading = ""; emit(); });
  };
  const toLost = () => {
    clear("lost");
    clear("show");
    phase = "lost";
    cover = "";
    emit();
  };
  const beginOutage = (at) => {
    outage = true;
    outageStart = at;
    failures = 0;
    reopen = false;
    armReopen();
  };
  const endOutage = () => {
    outage = false;
    failures = 0;
    reopen = false;
    from = "";
    clear("reopen");
    clear("lost");
  };
  const armReopen = () => {
    if (reopen) return;
    later("reopen", outageStart + REOPEN_AFTER - now(), () => { reopen = true; emit(); });
  };
  // The first connection turns into the veil only once an attempt failed:
  // a slow one is still connecting.
  const armLost = () => later("lost", outageStart + LOST_AFTER - now(), () => {
    if (phase === "frozen" || ((phase === "blank" || phase === "connecting") && failures > 0)) toLost();
  });
  const armShow = () => later("show", outageStart + SHOW_WAIT_AFTER - now(), () => {
    if (phase === "blank") { phase = "connecting"; emit(); }
  });

  const attempt = () => {
    clear("retry");
    clear("attempt");
    clear("frame");
    clear("stable");
    connected = framed = stable = false;
    const id = active = ++attemptId;
    later("attempt", ATTEMPT_TIMEOUT, () => failed(id));
    onAttempt(id);
  };
  const scheduleRetry = () => {
    const delay = phase === "lost" ? SLOW_RETRY : QUICK_RETRIES[Math.min(Math.max(failures, 1), QUICK_RETRIES.length) - 1];
    later("retry", delay, attempt);
  };

  const begin = (immediate) => {
    running = true;
    phase = immediate ? "connecting" : "blank";
    cover = from = "";
    retrying = false;
    beginOutage(now());
    if (!immediate) armShow();
    armLost();
    emit();
    attempt();
  };
  // Out from under the veil: the connection held and drew its picture.
  const goLive = () => {
    phase = "live";
    cover = "";
    fadeOut("resting");
    endOutage();
  };

  function framedNow(id) {
    if (id !== active || !connected || framed) return;
    framed = true;
    clear("frame");
    if (phase === "live" && cover) {
      fadeOut(cover);
      cover = "";
    } else if (phase === "lost" && stable) goLive();
    emit();
  }
  function failed(id) {
    if (id !== active || disposed) return;
    active = 0;
    const at = now();
    connected = framed = stable = false;
    retrying = false;
    clear("attempt");
    clear("frame");
    clear("stable");
    if (phase === "live") {
      clear("fade");
      fading = "";
      cover = "";
      if (!outage) {
        // A working screen dropped: keep its last frame.
        beginOutage(at);
        failures = 1;
        phase = "frozen";
        armLost();
      } else if (from === "frozen") {
        // Back for less than STABLE_AFTER: escalate once, to the veil.
        failures++;
        toLost();
      } else {
        // The first connection flapped: it is still being made.
        failures++;
        phase = at - outageStart >= LOST_AFTER ? "lost" : at - outageStart >= SHOW_WAIT_AFTER ? "connecting" : "blank";
        if (phase === "blank") armShow();
        if (phase !== "lost") armLost();
      }
    } else {
      failures++;
      if ((phase === "blank" || phase === "connecting") && at - outageStart >= LOST_AFTER) toLost();
    }
    scheduleRetry();
    emit();
  }

  return {
    // The screen is wanted. immediate: another veil was just showing, so the
    // waiting veil shows at once instead of leaving a gap between the two.
    // A frozen frame or the veil kept while hidden carries on, and the time
    // hidden does not count toward the next step.
    resume({ immediate = false } = {}) {
      if (disposed || running) return;
      if (phase === "idle") { begin(immediate); return; }
      running = true;
      outageStart += now() - pausedAt;
      if (phase === "frozen") armLost();
      armReopen();
      emit();
      attempt();
    },
    // The screen is not wanted: no timer runs and no attempt is made.
    pause() {
      if (disposed || !running) return;
      running = false;
      clearAll();
      active = 0;
      connected = framed = stable = false;
      retrying = false;
      fading = "";
      pausedAt = now();
      if (phase !== "frozen" && phase !== "lost") {
        phase = "idle";
        cover = from = "";
        outage = false;
        failures = 0;
        reopen = false;
      }
      emit();
    },
    connected(id) {
      if (id !== active || connected || disposed) return;
      connected = true;
      framed = stable = false;
      retrying = false;
      clear("attempt");
      clear("retry");
      later("frame", FRAME_WAIT, () => framedNow(id));
      later("stable", STABLE_AFTER, () => {
        if (id !== active || !connected) return;
        stable = true;
        if (phase === "lost") {
          if (framed) goLive();
        } else endOutage();
        emit();
      });
      if (phase !== "lost") {
        // Under the veil a connection settles first (STABLE_AFTER): a flapping
        // one never shows its picture between two veils.
        from = phase;
        cover = phase === "connecting" ? "waiting" : phase === "frozen" ? "frozen" : "";
        clear("lost");
        clear("show");
        phase = "live";
      }
      emit();
    },
    framed: framedNow,
    failed,
    // 重新连接画面, or a reconnect the workbench asks for (quiet: no spinner).
    // A connection that is up, or an attempt the button already started, is
    // left alone.
    retryNow({ quiet = false } = {}) {
      if (disposed || !running || connected || retrying) return;
      retrying = !quiet;
      attempt();
      emit();
    },
    current: (id) => id === active && !disposed,
    state: display,
    dispose() {
      disposed = true;
      running = false;
      active = 0;
      clearAll();
    },
  };
}
