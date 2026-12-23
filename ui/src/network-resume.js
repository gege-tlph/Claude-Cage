import { useEffect, useRef, useState } from "react";
import { api } from "./api";
import { usePhase } from "./action-button";
import { TOOL_CANCELED } from "./failure-flows.mjs";
import { activeInterfaceLanguage, useTranslation } from "./interface-language.mjs";
import { checkRequest, followCheck, pausedTime, untilTomorrow } from "./network-pause.mjs";

// How long a sent check may stay out of the status before it counts as gone
// (a backend that restarted on it): several status reads.
const UNSEEN_MS = 15000;

// useNetworkResume is 恢复外网, the one action behind every button of that
// name: the home card, the status bar's popup, an address opened in the
// browser and 网络与隔离检查. status and network are the last read ones,
// confirm the page's dialog, refresh reads the status again.
//
// phase is the check's on all of them: "busy" from the click to its end,
// "done" for a moment when the network opened, "idle" when it did not (the
// job's failure card then says why). A check of a paused network that this
// page did not send counts as well.
//
// run sends the check, once: a second click while it is sent or runs does
// nothing. It throws what the backend answered, and returns TOOL_CANCELED for
// a restart that was not confirmed. again: a check that carries on a resume
// (重新检测 after one that did not pass) although the network is no longer
// paused; any other check of a network that is not paused is only sent.
export function useNetworkResume({ status, network, confirm, refresh }) {
  const { phase, start, finish, reset } = usePhase();
  const check = useRef({ sending: false, active: false, seen: false, id: "", paused: false, timer: 0 }).current;
  const begin = (seen) => {
    clearTimeout(check.timer);
    Object.assign(check, { active: true, seen, id: "" });
    start();
  };
  const end = (passed) => {
    clearTimeout(check.timer);
    check.active = false;
    if (passed) finish(true);
    else reset();
  };
  useEffect(() => () => clearTimeout(check.timer), []);
  useEffect(() => {
    const step = followCheck(check, status, network);
    if (step === "begin") begin(true);
    else if (step === "seen") check.seen = true;
    else if (step) end(step === "passed");
    // Paused again while 完成 still shows: the pause is the state.
    else if (network.paused && !check.active && !check.paused) reset();
    check.paused = Boolean(network.paused);
  }, [status, network.mode]);
  const run = async ({ again = false } = {}) => {
    if (check.sending || status?.job?.running) return undefined;
    check.sending = true;
    try {
      const request = checkRequest(status);
      if (request.confirm && !(await confirm(request.confirm))) return TOOL_CANCELED;
      if (network.paused || again) begin(false);
      const job = await api(request.path, {});
      if (check.active) {
        check.id = job?.id || "";
        check.timer = setTimeout(() => { if (!check.seen) end(false); }, UNSEEN_MS);
      }
      void refresh();
      return job;
    } catch (error) {
      if (check.active) end(false);
      throw error;
    } finally {
      check.sending = false;
    }
  };
  return { phase, run };
}

// usePausedTime is the pause's time in words (network-pause.mjs pausedTime)
// and the line that says it, both "" when it is not known. They change at
// midnight, also after the computer slept through it.
export function usePausedTime(pausedAt, clock12Hour) {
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
  return { time, note: time && tr("{0} 手动暂停", time) };
}
