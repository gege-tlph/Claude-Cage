// What the crab repeats without end: asleep its breath and the z's, idle its
// blinks and glances (crab-motion.css; on a holiday the hat breathes along,
// holiday.css). The picture changes a few times a second at most, but an
// animation that runs has the page drawn again for every frame of the screen,
// up to 240 times a second. So these are held, and a timer moves each on when
// its next keyframe is due. One that is not held yet simply runs.
export const LOOPS = new Set(["crab-breathe", "crab-z", "crab-idle-blink", "crab-glance"]);

// The covers that hide the whole page the crab is on: settings and the lock.
const COVERED = ".workbench-shell[inert], .account-workbench[inert]";
export const crabCovered = (mark) => Boolean(mark.closest(COVERED));

// When a loop at time (ms, its delay counted) next changes the picture: at
// its start while it waits for that, else at the next keyframe or round.
export function nextChange(time, { delay, duration, offsets }) {
  const into = time - delay;
  if (into < 0) return delay;
  const round = Math.floor(into / duration);
  return delay + (round + (offsets.find((offset) => (round + offset) * duration > into) ?? 1)) * duration;
}

// The loops in one mark. still(): nobody sees it, so nothing moves; they go
// on from there afterwards. take() follows a loop that started, look() a
// change of still().
export function crabLoops(mark, { still, timers = globalThis, now = () => performance.now() }) {
  let loops = [], held = still(), at = now(), timer;
  const pass = () => {
    const passed = now() - at;
    at += passed;
    // Replaced by another animation, stopped (reduced motion) or off the page.
    loops = loops.filter((loop) => loop.animation.playState !== "idle");
    if (!held) for (const loop of loops) loop.time += passed;
  };
  const plan = () => {
    timers.clearTimeout(timer);
    if (held || !loops.length) return;
    // A millisecond past the keyframe, which rounding would else miss.
    timer = timers.setTimeout(step, Math.max(0, Math.ceil(Math.min(...loops.map((loop) => loop.due - loop.time)))) + 1);
  };
  // However late the timer is, a loop goes straight to where it is by now.
  const step = () => {
    pass();
    for (const loop of loops) {
      if (loop.time < loop.due) continue;
      loop.animation.currentTime = loop.time;
      loop.due = nextChange(loop.time, loop);
    }
    plan();
  };
  const hold = (animation) => {
    const time = Number(animation.currentTime) || 0;
    animation.pause();
    animation.currentTime = time;
    const { delay, duration } = animation.effect.getTiming();
    const loop = { animation, time, delay, duration, offsets: animation.effect.getKeyframes().map((frame) => frame.computedOffset) };
    return { ...loop, due: nextChange(time, loop) };
  };
  const take = (event) => {
    if (event && !LOOPS.has(event.animationName)) return;
    pass();
    const known = new Map(loops.map((loop) => [loop.animation, loop]));
    loops = (mark.getAnimations?.({ subtree: true }) || []).filter((animation) => LOOPS.has(animation.animationName))
      .map((animation) => known.get(animation) || hold(animation));
    plan();
  };
  take();
  return {
    take,
    look() {
      pass();
      held = still();
      plan();
    },
    stop() { timers.clearTimeout(timer); },
  };
}
