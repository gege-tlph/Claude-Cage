// What a paste says. The text shows where it went, so a paste that worked is
// only heard, and one that takes a second says 正在粘贴… until it ends.

export const PASTE_WAIT_MS = 1000;

// pasteNotice begins with the paste. say is the workbench's notify
// (notice.jsx useNotices), which gives back what takes its card away again.
// The end is told to the function it returns: done(text, tone), once; without
// a text the card only goes.
export function pasteNotice(say, { setTimer = setTimeout, clearTimer = clearTimeout } = {}) {
  let withdraw = null;
  const timer = setTimer(() => { withdraw = say("正在粘贴…", "busy", { stays: true }); }, PASTE_WAIT_MS);
  return (text = "", tone = "quiet") => {
    clearTimer(timer);
    // First the result: it takes the card's place without a gap.
    if (text) say(text, tone);
    withdraw?.();
  };
}
