import React, { useEffect, useRef, useState, useSyncExternalStore } from "react";
import { crabCovered, crabLoops } from "./crab-loops.mjs";
import { ALARM_MARK, HELLO_MS, SLEEP_ZS, WAKE_MS, splashShown, subscribeSplash } from "./crab-motion.mjs";
import { isWindowVisible, subscribeWindowVisibility } from "./window-visibility";
import "./cage-logo.css";
import "./crab-motion.css";

// The Cage mark drawn on the pixel grid of the app icon. The tile takes the
// theme's paper colour and the cage its strongest ink, so the mark follows
// light and dark themes; the crab keeps its own colours.
// mood: how the crab moves (crab-motion.mjs): sleep, work, idle or alarm;
// none for a still mark. Leaving sleep, it wakes first, unless for alarm. intro: the cage shuts as the
// mark appears (the splash, a veil that does not follow another). hello:
// the arrival it greets (main.jsx homeVisit); it waves once per arrival,
// unless asleep. inside: drawn with the crab, behind the cage's frame and
// bars; scene: drawn over the cage, under the z's (both for the holiday
// egg, holiday-logo.jsx).
export function CageLogo({ className = "", label, mood = "", intro = false, hello, inside, scene }) {
  const shown = useCrabMood(mood);
  const waving = useHello(hello, shown);
  const mark = useRef(null);
  useCrabLoops(mark, Boolean(shown));
  const a11y = label ? { role: "img", "aria-label": label } : { "aria-hidden": "true" };
  const classes = ["cage-mark", shown && `crab-${shown}`, waving && "crab-hello", intro && "cage-mark-intro", className];
  return (
    <svg ref={mark} className={classes.filter(Boolean).join(" ")} viewBox="0 0 100 100" data-crab-mood={shown || undefined} {...a11y}>
      <g className="cage-mark-crab">
        <g className="cage-mark-body">
          <rect x="20.5" y="29.5" width="59.2" height="37" />
          <rect className="cage-mark-claw cage-mark-claw-left" x="12.5" y="47.5" width="8.5" height="10" />
          <rect className="cage-mark-claw cage-mark-claw-right" x="79.2" y="47.5" width="8.3" height="10" />
          <g className="cage-mark-gaze">
            <g className="cage-mark-eyes">
              <rect x="36.5" y="37.2" width="5.6" height="10.3" />
              <rect x="58" y="37.2" width="5.6" height="10.3" />
            </g>
          </g>
        </g>
        <g className="cage-mark-legs-a">
          <rect x="24.8" y="66" width="4.6" height="9" />
          <rect x="57.3" y="66" width="5.9" height="9" />
        </g>
        <g className="cage-mark-legs-b">
          <rect x="36.5" y="66" width="5.8" height="9" />
          <rect x="70.6" y="66" width="4.6" height="9" />
        </g>
      </g>
      {inside}
      <rect className="cage-mark-frame" x="7.3" y="12.3" width="85.4" height="73.6" pathLength="100" />
      <rect className="cage-mark-bar cage-mark-bar-1" x="29" y="12" width="5.8" height="74" />
      <rect className="cage-mark-bar cage-mark-bar-2" x="65.2" y="12" width="5.8" height="74" />
      {scene}
      {(shown === "sleep" || shown === "wake") && (
        <g className="cage-mark-zzz">
          {SLEEP_ZS.map((rects, index) => (
            <g key={index} className={`cage-mark-z cage-mark-z-${index + 1}`}>
              {rects.map((rect, cell) => <rect key={cell} {...rect} />)}
            </g>
          ))}
        </g>
      )}
      {shown === "alarm" && (
        <g className="cage-mark-alarm">
          {ALARM_MARK.map((rect, cell) => <rect key={cell} {...rect} />)}
        </g>
      )}
    </svg>
  );
}

// The mood shown: the one asked for, except that leaving sleep plays wake
// first (the z's go, the eyes open, a hop); a failure startles it awake at
// once (alarm). A change during the wake ends it.
function useCrabMood(mood) {
  const [state, setState] = useState({ mood, waking: false });
  if (state.mood !== mood) setState({ mood, waking: state.mood === "sleep" && Boolean(mood) && mood !== "sleep" && mood !== "alarm" });
  useEffect(() => {
    if (!state.waking) return undefined;
    const timer = setTimeout(() => setState(current => current === state ? { ...current, waking: false } : current), WAKE_MS);
    return () => clearTimeout(timer);
  }, [state]);
  return state.waking ? "wake" : state.mood;
}

// The moods that repeat without end move by a timer (crab-loops.mjs), and
// stand still while the window is minimized or in the tray, or the page is
// covered.
function useCrabLoops(mark, moves) {
  useEffect(() => {
    if (!moves) return undefined;
    const node = mark.current;
    const loops = crabLoops(node, { still: () => !isWindowVisible() || crabCovered(node) });
    const unsubscribe = subscribeWindowVisibility(loops.look);
    const covers = new MutationObserver(loops.look);
    covers.observe(document.body, { subtree: true, attributes: true, attributeFilter: ["inert"] });
    node.addEventListener("animationstart", loops.take);
    return () => {
      loops.stop();
      unsubscribe();
      covers.disconnect();
      node.removeEventListener("animationstart", loops.take);
    };
  }, [mark, moves]);
}

// The arrival last greeted, so a logo mounted again within the same visit
// (the greeting taking the plain logo's place) does not wave twice.
let greetedArrival;

// Whether the claws wave now: once per arrival, as soon as the crab has a
// mood and the startup splash no longer covers it; not while asleep.
function useHello(arrival, shown) {
  const covered = useSyncExternalStore(subscribeSplash, splashShown);
  const [waving, setWaving] = useState(false);
  useEffect(() => {
    if (arrival === undefined || !shown || covered || arrival === greetedArrival) return;
    greetedArrival = arrival;
    if (shown !== "sleep") setWaving(true);
  }, [arrival, shown, covered]);
  useEffect(() => {
    if (!waving) return undefined;
    const timer = setTimeout(() => setWaving(false), HELLO_MS);
    return () => clearTimeout(timer);
  }, [waving]);
  return waving;
}
