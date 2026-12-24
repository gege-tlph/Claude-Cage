import React, { useEffect, useLayoutEffect, useRef, useState } from "react";
import { AppWindow, RefreshCw } from "lucide-react";
import RFB from "../.generated/novnc/core/rfb.js";
import { releaseCapture } from "../.generated/novnc/core/util/events.js";
import { Veil, veilContinues } from "./environment-veil.jsx";
import { screenConnection, watchAway } from "./screen-connection.mjs";
import { blankFrame, freezeFrame, heldPointer, onFirstFrame, releaseFrame, releasePointer } from "./screen-frame.mjs";
import { hasFiles } from "./image-transfer";
import { useTranslation } from "./interface-language.mjs";
import { afterDialogs, modalOpen } from "./modal";
import { useAfterUnlock } from "./account-lock.js";
import { native, nativeAvailable } from "./api";
import { getClientContext } from "./client-context.mjs";
import { gpuHead, takeGpuStill, trackGpuHead } from "./gpu-head.mjs";
import "./screen-connection.css";

// One remote screen (noVNC) as the viewer sees it while its connection comes
// and goes: the browser and Claude Desktop pages (RemoteView, views.jsx) and
// the other accounts' Desktop panels (DesktopPane, account-desktops.jsx), one
// design in all three. screen-connection.mjs decides what shows:
// nothing for a quick connection, the last frame under 正在重新连接 through a
// blip, the veil 画面连接已断开 when the screen stays away.
//
// The caller keeps its own RFB client and input; per attempt it reports
// through link(): connected(client) when noVNC connects, drop() when the
// connection ends, fail() when no connection was made.
//
// rfb: the caller's ref to its client. visible: the screen is on view (page,
// window); focused: its pane has the keyboard. keepsFocus: focus there stays
// when a picture shows. While a dialog is open the focus stays there, and
// goes to the screen when it closes. onDisconnect: a connection that worked
// dropped.
export function useRemoteScreen({ rfb, visible, focused = true, keepsFocus = ".chrome", onStatus, onDisconnect }) {
  const view = useRef(), frozen = useRef(), frozenFrame = useRef();
  const [attempt, setAttempt] = useState(0),
    [state, setState] = useState(null),
    [nudged, setNudged] = useState(false),
    // The output whose window this computer's shell did not find, or -1
    // (gpu-head.mjs).
    [headMissing, setHeadMissing] = useState(-1),
    // The connection is to a GPU output this computer's shell shows: it
    // carries input only.
    [onHead, setOnHead] = useState(false);
  const machine = useRef(null);
  if (!machine.current) machine.current = screenConnection({ onChange: setState, onAttempt: setAttempt });
  const shown = state || machine.current.state();
  const latest = useRef(shown);
  latest.current = shown;
  const props = useRef();
  props.current = { onStatus, onDisconnect, keepsFocus, visible };
  // The focus asked for while a dialog is open.
  const asked = useRef(null);
  useEffect(() => () => asked.current?.(), []);
  // A drop since the picture last showed (focus goes back only if it stayed),
  // and the mouse button held at the drop (released on the next connection).
  const afterDrop = useRef(false), heldAtDrop = useRef(null);
  useAfterUnlock(() => machine.current.retryNow({ quiet: true }));
  useEffect(() => {
    const frame = frozenFrame.current;
    return () => {
      machine.current.dispose();
      releaseFrame(frame);
    };
  }, []);
  // The last frame leaves with the frozen layer; the label's pulse with the label.
  useEffect(() => {
    if (!shown.frozen && shown.leaving !== "frozen") releaseFrame(frozenFrame.current);
  }, [shown.frozen, shown.leaving]);
  useEffect(() => { if (!shown.label) setNudged(false); }, [shown.label]);
  useEffect(() => {
    if (!shown.shown) return;
    const reconnected = afterDrop.current;
    afterDrop.current = false;
    if (!focused || !visible) return;
    let callOff;
    const t = setTimeout(() => {
      callOff = afterDialogs(() => {
        const active = document.activeElement;
        // After a drop the keyboard goes back to the screen only if it stayed
        // with it (on the frozen frame or the veil's button), not from the
        // address bar or wherever else the user went meanwhile.
        if (reconnected ? view.current?.contains(active) : !active?.closest(props.current.keepsFocus)) rfb.current?.focus();
      });
    }, 80);
    return () => { clearTimeout(t); callOff?.(); };
  }, [focused, visible, shown.shown]);

  // While the screen is away nothing reaches the guest, and nothing waits to
  // be sent later. A key on the frozen frame makes its label pulse once; a
  // paste or a dropped file is told the state, not a reason that is not so.
  const nudge = () => {
    if (latest.current.label) setNudged(true);
  };
  const away = () => {
    const now = machine.current.state();
    return now.phase === "lost" ? "画面连接已断开" : now.frozen ? "正在重新连接画面" : "正在连接画面";
  };
  const refuse = (event) => {
    if (latest.current.shown) return;
    event.preventDefault();
    event.stopPropagation();
    nudge();
    props.current.onStatus?.(away());
  };

  return {
    attempt,
    shown,
    machine: machine.current,
    refs: { frozen, frozenFrame },
    nudged,
    nudge,
    headMissing,
    onHead,
    // An attempt this screen still waits on (others are late news).
    wants: (id) => Boolean(id) && machine.current.current(id),
    // Without a picture the keyboard waits on the frozen layer, and goes to
    // the screen when it shows.
    focus: () => {
      const take = () => latest.current.shown ? rfb.current?.focus() : frozen.current?.focus({ preventScroll: true });
      asked.current?.();
      if (modalOpen()) asked.current = afterDialogs(() => { if (props.current.visible) take(); });
      else take();
    },
    // Spread on the element that holds the screen and its cover.
    rootProps: {
      ref: view,
      onDragOver: (event) => { if (!latest.current.shown && hasFiles(event.dataTransfer)) event.preventDefault(); },
      onDrop: refuse,
      onPaste: refuse,
    },
    // One attempt's connection, for the caller's RFB client in container.
    link(id, container) {
      const connection = machine.current;
      let closed = false, connected = false, canvas, pointer, stopFrame, stopHead;
      return {
        connected(client) {
          if (closed) return;
          connected = true;
          canvas = container.querySelector("canvas");
          connection.connected(id);
          stopFrame = onFirstFrame(client, () => { if (!closed) connection.framed(id); });
          // A display on its own GPU output: only the Windows shell of the
          // computer the environment runs on can show it, over the canvas
          // (gpu-head.mjs).
          const context = getClientContext();
          if (gpuHead(client._fbName) >= 0 && nativeAvailable() && context.mode === "local" && !context.client_only) {
            const head = gpuHead(client._fbName);
            stopHead = trackGpuHead(client, container, {
              post: (report) => native("gpuHead", report).then(
                (placed) => { if (!closed && !report.hide) setHeadMissing(placed === false ? report.head : -1); },
                () => {}),
              isShown: () => Boolean(props.current.visible && latest.current.shown),
              takeStill: () => takeGpuStill(head, { native }),
            });
            setOnHead(true);
          }
          // A drag cut off by the last drop ends where it was (screen-frame.mjs).
          releasePointer(client, heldAtDrop.current, RFB.messages);
          heldAtDrop.current = null;
          pointer = heldPointer(container);
        },
        // A first picture shows at once, and the keyboard goes to it; one
        // that waits for its first frame gets it then (the effect above).
        focusNow: () => connection.state().shown && !afterDrop.current && !modalOpen() &&
          !document.activeElement?.closest(props.current.keepsFocus),
        // The connection ended. Everything held is let go here: keys and their
        // repeat (the caller's release: guest-keys, remote-input), and a drag
        // noVNC still captures. Nothing typed or clicked meanwhile is kept.
        drop({ inputFocused = false, release } = {}) {
          if (closed) return;
          stopFrame?.();
          // On a GPU output the canvas has only the picture last taken
          // from the shell, which can be minutes old.
          const staleOnHead = Boolean(stopHead) && !stopHead.pictureFresh?.();
          stopHead?.(); stopHead = null;
          setHeadMissing(-1);
          setOnHead(false);
          const hadFocus = inputFocused || container.contains(document.activeElement);
          if (connected) heldAtDrop.current = pointer?.held() || null;
          pointer?.dispose();
          pointer = null;
          if (document.captureElement && !document.captureElement.isConnected) releaseCapture();
          release?.();
          if (connected) {
            afterDrop.current = true;
            // The picture that showed stays as the frozen frame; on a GPU
            // output without a recent one, a plain frame does.
            if (connection.state().shown) {
              if (staleOnHead) blankFrame(canvas);
              freezeFrame(canvas, frozenFrame.current);
            }
          }
          connection.failed(id);
          if (hadFocus) frozen.current?.focus({ preventScroll: true });
          if (connected) props.current.onDisconnect?.();
        },
        fail() { if (!closed) connection.failed(id); },
        // The caller let go of this attempt (cleanup): nothing more is reported.
        close() {
          closed = true;
          stopFrame?.();
          stopHead?.(); stopHead = null;
          setOnHead(false);
          pointer?.dispose();
        },
      };
    },
  };
}

// Whether a screen stays connected while the window is minimized or in the
// tray. A GPU output's connection carries no picture (the shell shows it), so
// after a short absence the picture is back as soon as the window is. But a
// connected screen is one somebody looks at: the guest's browser goes on
// drawing its page. After KEPT_AFTER_WINDOW the connection ends, as it does
// when another page shows, and the browser rests until the window is back.
// rests: whether what the screen shows does stop drawing once nobody is
// connected; one that goes on keeps its connection, which costs nothing.
export function useKeptOnHead(screen, visible, windowVisible, rests = true) {
  const [away, setAway] = useState(false);
  useEffect(() => watchAway(windowVisible, setAway), [windowVisible]);
  return visible && !windowVisible && !(away && rests) && screen.onHead && screen.shown.connected;
}

// The screen is wanted (on view, or kept warm). session: what the screen
// shows; a new one (another app instance) starts over with a new connection.
export function useScreenWanted(screen, wanted, session = "") {
  const { machine } = screen;
  const shownSession = useRef(session);
  // A layout effect: it runs after a veil removed in the same commit is gone,
  // so veilContinues() sees it (environment-veil.jsx).
  useLayoutEffect(() => {
    if (!wanted) { machine.pause(); return; }
    if (shownSession.current !== session) {
      shownSession.current = session;
      machine.pause();
    }
    machine.resume({ immediate: veilContinues() });
  }, [machine, wanted, session]);
}

// A Claude Desktop that does not run, on the Desktop page and on the other
// accounts' panels alike: 未启动 and 打开. Showing a Desktop
// never starts it; 打开 here does. This is the one place that draws the
// state, so its crab (resting: asleep) is set here. opening: the start was
// sent; the same veil waits under the Desktop page's own words for it, so
// only the crab and the title change. disabled: action-availability.mjs
// canDesktopAction, or a request of this page still on its way. control: a
// second button beside 打开 (the page's 管理). note: a button under the
// title (the page's 有新版本); like control, gone while it opens.
// name: the application, Claude Desktop unless a plugin desktop application.
// browser: an account's browser instead. card: the failure of the last
// opening, in place of 未启动 and 打开; one veil throughout, so the crab stays.
// wait: the page's own wait in its place, { title, detail, progress, control }
// (installing, updating, 正在打开 while its job runs).
export function DesktopNotStarted({ opening = false, disabled = false, onOpen, control = null, note = null, name = "", icon = "", browser = false, card = null, wait = null }) {
  const tr = useTranslation();
  // Not tr("打开"): that key is a switch's 「Turn on」 in en.json, and one key
  // has one translation; 「打开 {0}」 with an empty {0} reads 「打开」 / 「Open」.
  const openLabel = tr("打开 {0}", "").trim();
  if (wait) return <Veil waiting {...wait} icon={icon} />;
  return <Veil waiting={opening} title={name ? (opening ? tr("正在打开 {0}", name) : tr("{0} 未启动", name))
    : browser ? (opening ? tr("正在打开账号浏览器") : tr("账号浏览器未启动"))
    : opening ? tr("正在打开 Claude Desktop") : tr("Claude Desktop 未启动")} className="desktop-not-started" icon={icon} card={opening ? null : card}
    action={<button type="button" className="primary" disabled={disabled || opening} onClick={onOpen}>
      <AppWindow size={16} aria-hidden="true" />{openLabel}
    </button>}
    control={opening ? null : control} note={opening ? null : note} />;
}

// The frozen frame and the screen's veils, over the screen in rootProps'
// element. onReopen: offered on the veil after REOPEN_AFTER, when the screen
// has an app to reopen. icon: the application's picture in place of the crab.
export function ScreenCover({ screen, onReopen, icon = "" }) {
  const tr = useTranslation();
  const { shown, machine, refs, nudged, nudge, headMissing } = screen;
  const [reopening, setReopening] = useState(false);
  const reopen = () => {
    if (reopening || !onReopen) return;
    setReopening(true);
    Promise.resolve().then(onReopen).catch(() => {}).finally(() => setReopening(false));
  };
  const veil = shown.veil || (shown.leaving === "waiting" || shown.leaving === "resting" ? shown.leaving : "");
  const leaving = shown.veil ? "" : " screen-leaving";
  return <>
    <div ref={refs.frozen} tabIndex={-1}
      className={`remote-frozen${shown.frozen ? " shown" : ""}${shown.leaving === "frozen" ? " leaving" : ""}`}
      onKeyDown={event => { if (!["Shift", "Control", "Alt", "Meta"].includes(event.key) && !event.repeat) nudge(); }}>
      <div ref={refs.frozenFrame} className="remote-frozen-frame" />
      {shown.label && <div className={`remote-reconnecting${nudged ? " pulse" : ""}`} role="status">{tr("正在重新连接")}</div>}
    </div>
    {!veil && shown.shown && headMissing >= 0 && (
      <Veil key="gpu" trouble title={tr("未找到画面窗口 cage-head-{0}", headMissing)} icon={icon} className="screen-veil" />
    )}
    {veil === "waiting" && (
      // The first connection is a wait like the environment's: the same
      // veil and animation (environment-veil.jsx), shown only when the
      // connection takes longer than a moment.
      <Veil key="waiting" waiting title={tr("正在连接画面")} icon={icon}
        className={`screen-veil${shown.pending ? " screen-pending" : ""}${leaving}`} />
    )}
    {veil === "resting" && (
      // Retries, automatic or from the button, only spin its icon: the
      // title and the button stay as they are.
      <Veil key="resting" trouble title={tr("画面连接已断开")} icon={icon} className={`screen-veil${leaving}`}
        action={<button type="button" className="primary" aria-busy={shown.retrying || undefined}
          onClick={() => machine.retryNow()}>
          <RefreshCw size={16} className={shown.retrying ? "spin" : undefined} aria-hidden="true" />{tr("重新连接画面")}
        </button>}
        control={shown.reopen && onReopen && <button type="button" className="quiet-button" aria-busy={reopening || undefined} onClick={reopen}>
          {reopening ? <RefreshCw size={14} className="spin" aria-hidden="true" /> : <AppWindow size={14} aria-hidden="true" />}
          {tr("重新打开 Claude Desktop")}
        </button>} />
    )}
  </>;
}
