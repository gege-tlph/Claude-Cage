import React, { useEffect, useState, useSyncExternalStore } from "react";
import { CageLogo } from "./cage-logo.jsx";
import { HELLO_MS, splashShown, subscribeSplash } from "./crab-motion.mjs";
import { BURSTS, DUST, ESCAPE_MS, FLAKES, HATS, SHOW_MS, SNOW_CAP, burstFrames } from "./holiday.mjs";
import { reducedMotion } from "./status-phase.mjs";
import "./holiday.css";

// Whether the crab has escaped its cage in this session: it escapes once,
// at the first arrival the splash no longer covers; after that it is
// already out when the home page opens.
let escaped = false;
// The arrival whose show last played, so a logo mounted again within the
// same visit does not play it twice.
let shownArrival;

// The home page's mark on a holiday (holiday.mjs): the crab in its hat. At
// the first arrival it waves (cage-logo.jsx hello), then breaks out of the
// cage (holiday.mjs ESCAPE_MS) and stands beside it; then snow falls
// (christmas) or fireworks go off (newyear), at every arrival. Without
// motion the crab is simply out and nothing falls or bursts.
export function HolidayLogo({ holiday, className = "", label, mood, arrival }) {
  const covered = useSyncExternalStore(subscribeSplash, splashShown);
  const [phase, setPhase] = useState(() => escaped || reducedMotion() ? "out" : "in");
  const [show, setShow] = useState(false);
  useEffect(() => {
    if (arrival === undefined || covered || arrival === shownArrival) return;
    shownArrival = arrival;
    if (reducedMotion()) { escaped = true; setPhase("out"); return; }
    if (escaped) { setShow(true); return; }
    escaped = true;
    setPhase("wave");
  }, [arrival, covered]);
  useEffect(() => {
    if (phase !== "wave" && phase !== "escape") return undefined;
    const timer = setTimeout(() => {
      if (phase === "wave") { setPhase("escape"); return; }
      setPhase("out");
      setShow(true);
    }, phase === "wave" ? HELLO_MS : ESCAPE_MS);
    return () => clearTimeout(timer);
  }, [phase]);
  useEffect(() => {
    if (!show) return undefined;
    const timer = setTimeout(() => setShow(false), SHOW_MS[holiday]);
    return () => clearTimeout(timer);
  }, [show, holiday]);
  const classes = [className, "holiday-mark", `holiday-${holiday}`, `holiday-${phase}`, show && "holiday-show"];
  return <CageLogo className={classes.filter(Boolean).join(" ")} label={label} mood={mood} hello={arrival}
    wear={<g className="holiday-hat">{HATS[holiday].map(([x, y, width, height, part], index) =>
      <rect key={index} className={`holiday-${part}`} x={x} y={y} width={width} height={height} />)}</g>}
    scene={<>
      {holiday === "christmas" && <g className="holiday-on-cage holiday-snow-cap">
        {SNOW_CAP.map(([x, y, width, height], index) => <rect key={index} x={x} y={y} width={width} height={height} />)}
      </g>}
      {phase === "escape" && <g className="holiday-dust">
        {DUST.map(([x, y, width, height], index) => <rect key={index} x={x} y={y} width={width} height={height} />)}
      </g>}
      {show && holiday === "christmas" && <g className="holiday-flakes">
        {FLAKES.map(([x, y, size, at], index) =>
          <rect key={index} className="holiday-flake" x={x} y={y} width={size} height={size} style={{ animationDelay: `${at}s` }} />)}
      </g>}
      {show && holiday === "newyear" && <g className="holiday-fireworks">
        {BURSTS.map((burst, index) => <g key={index} className={`holiday-burst holiday-${burst.color}`}>
          {burstFrames(burst.x, burst.y).map((frame, step) =>
            <g key={step} className={`holiday-burst-frame holiday-burst-frame-${step + 1}`} style={{ animationDelay: `${burst.at}s` }}>
              {frame.map((rect, cell) => <rect key={cell} {...rect} />)}
            </g>)}
        </g>)}
      </g>}
    </>} />;
}
