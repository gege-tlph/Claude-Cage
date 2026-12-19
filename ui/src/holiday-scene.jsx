import React, { useEffect, useRef, useState, useSyncExternalStore } from "react";
import { showCount, subscribeShows, useHoliday } from "./holiday-logo.jsx";
import { LIVELY_MS, PIXEL, STEP_MS, createScene, drawScene, palette, resizeScene, stepScene } from "./holiday-scene.mjs";
import { reducedMotion } from "./status-phase.mjs";
import "./holiday-scene.css";

// The home page dressed for today's holiday (holiday-scene.mjs), behind
// the page's content; nothing on an ordinary day or with the holiday theme
// off. Lively for LIVELY_MS
// from each show of the mark (holiday-logo.jsx), calm otherwise; still
// without motion.
export function HolidayScene() {
  const holiday = useHoliday();
  return holiday ? <Scene holiday={holiday} /> : null;
}

function Scene({ holiday }) {
  const canvas = useRef(null);
  const count = useSyncExternalStore(subscribeShows, showCount);
  // Only shows from now on: one that played on an earlier visit does not
  // liven the page up again.
  const [seen] = useState(showCount);
  const lively = useRef(false);
  const [livelyNow, setLivelyNow] = useState(false);
  // While the scene is up the status bar below it wears its trim
  // (holiday.css).
  useEffect(() => {
    const root = document.documentElement;
    root.dataset.holidayScene = holiday;
    return () => { delete root.dataset.holidayScene; };
  }, [holiday]);
  useEffect(() => {
    if (count <= seen) return undefined;
    lively.current = true;
    setLivelyNow(true);
    const timer = setTimeout(() => { lively.current = false; setLivelyNow(false); }, LIVELY_MS);
    return () => clearTimeout(timer);
  }, [count, seen]);
  useEffect(() => {
    const node = canvas.current;
    const context = node.getContext("2d");
    const still = reducedMotion();
    let scene, px, frame, last = performance.now(), owed = 0;
    const dark = () => document.documentElement.dataset.theme === "dark";
    const draw = () => drawScene(context, scene, px, palette(dark()), still ? "still" : lively.current ? "lively" : "calm");
    const size = () => {
      const ratio = window.devicePixelRatio || 1;
      const box = node.getBoundingClientRect();
      px = Math.max(1, Math.round(PIXEL * ratio));
      node.width = Math.max(1, Math.round(box.width * ratio));
      node.height = Math.max(1, Math.round(box.height * ratio));
      const width = Math.ceil(node.width / px), height = Math.ceil(node.height / px);
      scene = scene ? resizeScene(scene, width, height) : createScene(holiday, width, height);
      draw();
    };
    const observer = new ResizeObserver(size);
    observer.observe(node);
    size();
    if (still) return () => observer.disconnect();
    const tick = now => {
      owed += Math.min(now - last, 250);
      last = now;
      if (owed >= STEP_MS && !document.hidden) {
        while (owed >= STEP_MS) { stepScene(scene, STEP_MS / 1000, lively.current); owed -= STEP_MS; }
        draw();
      }
      frame = requestAnimationFrame(tick);
    };
    frame = requestAnimationFrame(tick);
    return () => { cancelAnimationFrame(frame); observer.disconnect(); };
  }, [holiday]);
  return <div className={`holiday-scene holiday-scene-${holiday}${livelyNow ? " holiday-scene-lively" : ""}`} aria-hidden="true">
    <canvas ref={canvas} />
  </div>;
}
