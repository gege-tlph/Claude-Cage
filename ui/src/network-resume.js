import { useEffect, useRef, useState } from "react";
import { api } from "./api";
import { usePhase } from "./action-button";
import { TOOL_CANCELED } from "./failure-flows.mjs";
import { activeInterfaceLanguage, useTranslation } from "./interface-language.mjs";
import { stepFailure } from "./error-message.mjs";
import { checkNamed, checkRequest, followCheck, pausedTime, untilTomorrow } from "./network-pause.mjs";
import { SHOW_WAIT_AFTER } from "./screen-connection.mjs";
import { usePress } from "./use-press.js";

// How long a sent check may stay out of the status before it counts as gone
// (a backend that restarted on it): several status reads.
const UNSEEN_MS = 15000;

// useNetworkResume is 恢复外网, the one action behind every button of that
// name: the home card, the status bar's popup, an address opened in the
// browser and 网络与隔离检查. status and network are the last read ones,
// confirm the page's dialog, refresh reads the status again, onSilence(name,
// say) is called for a check that nothing answers (press-once.mjs).
//
// phase is the check's on all of them: "busy" once a status has it, or
// SHOW_WAIT_AFTER after the click, so that one refused at once shows nothing;
// "done" for a moment when the network opened, "idle" when it did not (the
// job's failure card then says why). A check of a paused network that this
// page did not send counts as well. sending: the request of any check, of a
// network that is not paused too, has no answer yet for as long.
//
// run sends the check, once: a second click while it is sent or runs does
// nothing. It throws what the backend answered, as the failure of the button
// that asked, and returns TOOL_CANCELED for a restart that was not confirmed.
// again: a check that carries on a resume (重新检测 after one that did not
// pass) although the network is no longer paused; any other check of a network
// that is not paused is only sent. say: for onSilence.
export function useNetworkResume({ status, network, confirm, refresh, onSilence }) {
  const tr = useTranslation();
  const { phase, start, finish, reset } = usePhase();
  const send = usePress();
  const check = useRef({ asked: false, active: false, shown: false, seen: false, id: "", paused: false, timer: 0, wait: 0 }).current;
  const stopTimers = () => { clearTimeout(check.timer); clearTimeout(check.wait); };
  const begin = () => {
    stopTimers();
    Object.assign(check, { active: true, shown: false, seen: false, id: "" });
  };
  const show = () => {
    clearTimeout(check.wait);
    if (!check.shown) start();
    check.shown = true;
  };
  const seen = () => { check.seen = true; show(); };
  const end = (passed) => {
    stopTimers();
    check.active = false;
    if (passed && check.shown) finish(true);
    else reset();
  };
  useEffect(() => stopTimers, []);
  useEffect(() => {
    const step = followCheck(check, status, network);
    if (step === "begin") { begin(); seen(); }
    else if (step === "seen") seen();
    else if (step) end(step === "passed");
    // Paused again while 完成 still shows: the pause is the state.
    else if (network.paused && !check.active && !check.paused) reset();
    check.paused = Boolean(network.paused);
  }, [status, network.mode]);
  const run = async ({ again = false, say } = {}) => {
    if (check.asked || check.active || status?.job?.running) return undefined;
    check.asked = true;
    const request = checkRequest(status), named = checkNamed(status, network);
    // Given up without an answer: what check holds may be another press's.
    let silent = false;
    try {
      if (request.confirm && !(await confirm(request.confirm))) return TOOL_CANCELED;
      return await send.run(async (answered) => {
        if (network.paused || again) {
          begin();
          check.wait = setTimeout(show, SHOW_WAIT_AFTER);
        }
        const job = await api(request.path, {});
        answered();
        if (check.active && !silent) {
          check.id = job?.id || "";
          check.timer = setTimeout(() => { if (!check.seen) end(false); }, UNSEEN_MS);
        }
        // Until the status has the check, a click would send another.
        await refresh();
        return job;
      }, "", () => {
        silent = true;
        check.asked = false;
        // One that a status has already shown is followed to its end.
        if (check.active && !check.seen) end(false);
        return onSilence?.(named.name, say);
      });
    } catch (error) {
      if (check.active && !silent) end(false);
      throw new Error(stepFailure(named.failed, request.path, error.message, tr), { cause: error });
    } finally {
      if (!silent) check.asked = false;
    }
  };
  // From the very render with the status that has the check: one without it
  // would show another job at work, and the home page would let go of its list.
  const runs = check.active && followCheck(check, status, network) === "seen";
  return { phase: runs && phase === "idle" ? "busy" : phase, sending: send.phase === "busy", run };
}

// usePausedTime is the pause's time in words (network-pause.mjs pausedTime)
// and the line that says it, both "" when it is not known. They change at
// midnight, also after the computer slept through it.
export function usePausedTime(pausedAt, clock12Hour, said = "{0} 手动暂停") {
  const tr = useTranslation();
  const [, setDay] = useState("");
  useEffect(() => {
    if (!pausedAt) return undefined;
    let timer;
    const update = () => {
      clearTimeout(timer);
      setDay(new Date().toDateString());
      timer = setTimeout(update, untilTomorrow());
    };
    update();
    window.addEventListener("focus", update);
    document.addEventListener("visibilitychange", update);
    return () => {
      clearTimeout(timer);
      window.removeEventListener("focus", update);
      document.removeEventListener("visibilitychange", update);
    };
  }, [pausedAt]);
  const time = pausedTime(pausedAt, { language: activeInterfaceLanguage(), clock12Hour, tr });
  return { time, note: time && tr(said, time) };
}
