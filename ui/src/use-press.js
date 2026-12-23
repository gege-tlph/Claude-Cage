import { useEffect, useRef, useState } from "react";
import { createPress, IDLE } from "./press-once.mjs";

// usePress holds an action from its press until its end (press-once.mjs):
// { phase, key } to draw it by, run(action, key, onSilence) to send it, and
// pressed() to ask at once whether one is under way, before a dialog or a
// menu opens.
export function usePress() {
  const [state, setState] = useState(IDLE);
  const press = useRef(null);
  if (!press.current) press.current = createPress(setState);
  useEffect(() => () => press.current.dispose(), []);
  return { ...state, run: press.current.run, pressed: () => press.current.phase !== "idle" };
}
