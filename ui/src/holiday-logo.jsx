import React, { useEffect, useState, useSyncExternalStore } from "react";
import { CageLogo } from "./cage-logo.jsx";
import { HELLO_MS, splashShown, subscribeSplash } from "./crab-motion.mjs";
import { BURSTS, BURST_COLORS, DUST, ESCAPE_MS, FLAKES, SHOW_MS, SNOW_CAP, WEAR, burstFrames, holidayProps, todaysHoliday } from "./holiday.mjs";
import { reducedMotion } from "./status-phase.mjs";
import { useAppearance } from "./appearance";
import "./holiday.css";

// Today's holiday (holiday.mjs todaysHoliday) as the page opened, or none
// while the holiday theme is off (外观 › 节日主题).
export function useHoliday() {
  const [today] = useState(todaysHoliday);
  return useAppearance()?.appearance?.holidayTheme === false ? "" : today;
}

// How many shows have started, for the page's scene (holiday-scene.jsx),
// which livens up with each.
let shows = 0;
const showWatchers = new Set();
export function subscribeShows(watcher) {
  showWatchers.add(watcher);
  return () => showWatchers.delete(watcher);
}
export const showCount = () => shows;

// Whether the crab has escaped its cage in this session: it escapes once,
// at the first arrival the splash no longer covers; after that it is
// already out when the home page opens.
let escaped = false;
// The arrival whose show last played, so a logo mounted again within the
// same visit does not play it twice.
let shownArrival;

const cells = rects => rects.map(([x, y, width, height, part], index) =>
  <rect key={index} className={`holiday-${part}`} x={x} y={y} width={width} height={height} />);

// The hat, and on the Spring Festival the red envelope in the right claw;
// holiday.css moves them with the crab. Pressed: the hat squashed under the
// cage's roof, drawn in the cage behind its frame and bars; otherwise as
// worn, drawn over the cage.
function Wear({ holiday, pressed = false }) {
  const { hat, held } = WEAR[holiday];
  return <g className={`holiday-wear holiday-wear-${pressed ? "pressed" : "worn"}`}>
    <g className="holiday-follows">
      <g className="holiday-hat">{cells(pressed ? WEAR[holiday].pressed : hat)}</g>
      {held && <g className="holiday-held">{cells(held)}</g>}
    </g>
  </g>;
}

// What stands beside the cage once the crab is out (holiday.mjs
// holidayProps).
function Props({ holiday }) {
  const [props] = useState(() => holidayProps(holiday));
  return <g className="holiday-props">
    <g className="holiday-prop">{cells(props.left)}</g>
    <g className="holiday-prop">{cells(props.right)}</g>
  </g>;
}

// The home page's mark on a holiday (holiday.mjs): the crab in its hat,
// pressed under the cage's roof. At the first arrival it waves
// (cage-logo.jsx hello), then breaks out of the cage (holiday.mjs
// ESCAPE_MS), its hat springing up as it clears the roof, and stands beside
// it, the holiday's things set out beside them (holidayProps); then snow falls
// (christmas) or fireworks go off (newyear, springfestival), at every
// arrival. Without motion the crab is simply out and nothing falls or
// bursts.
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
    shows += 1;
    showWatchers.forEach(watcher => watcher());
    const timer = setTimeout(() => setShow(false), SHOW_MS[holiday]);
    return () => clearTimeout(timer);
  }, [show, holiday]);
  const classes = [className, "holiday-mark", `holiday-${holiday}`, `holiday-${phase}`, show && "holiday-show"];
  const colors = BURST_COLORS[holiday];
  const pressed = phase !== "out";
  const worn = phase === "escape" || phase === "out";
  return <CageLogo className={classes.filter(Boolean).join(" ")} label={label} mood={mood} hello={arrival}
    inside={pressed && <Wear holiday={holiday} pressed />}
    scene={<>
      {holiday === "christmas" && <g className="holiday-on-cage holiday-snow-cap">
        {SNOW_CAP.map(([x, y, width, height], index) => <rect key={index} x={x} y={y} width={width} height={height} />)}
      </g>}
      {phase === "out" && <Props holiday={holiday} />}
      {worn && <Wear holiday={holiday} />}
      {phase === "escape" && <g className="holiday-dust">
        {DUST.map(([x, y, width, height], index) => <rect key={index} x={x} y={y} width={width} height={height} />)}
      </g>}
      {show && holiday === "christmas" && <g className="holiday-flakes">
        {FLAKES.map(([x, y, size, at], index) =>
          <rect key={index} className="holiday-flake" x={x} y={y} width={size} height={size} style={{ animationDelay: `${at}s` }} />)}
      </g>}
      {show && colors && <g className="holiday-fireworks">
        {BURSTS.map((burst, index) => <g key={index} className={`holiday-burst holiday-${colors[index]}`}>
          {burstFrames(burst.x, burst.y).map((frame, step) =>
            <g key={step} className={`holiday-burst-frame holiday-burst-frame-${step + 1}`} style={{ animationDelay: `${burst.at}s` }}>
              {frame.map((rect, cell) => <rect key={cell} {...rect} />)}
            </g>)}
        </g>)}
      </g>}
    </>} />;
}
