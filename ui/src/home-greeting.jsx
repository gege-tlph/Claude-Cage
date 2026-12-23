// Home page greeting and recent sessions. The greeting shows in
// every calm or passing state once set up; see main.jsx (greeting).
import React, { useEffect, useMemo, useRef, useState } from "react";
import { Archive, EyeOff, ListX, Pencil, Pin, PinOff, TerminalSquare } from "lucide-react";
import { useListMotion } from "./list-motion.mjs";
import { PopupMenu } from "./popup-menu";
import { api } from "./api";
import { useTranslation } from "./interface-language.mjs";
import { CageLogo } from "./cage-logo.jsx";
import { HolidayLogo, useHoliday } from "./holiday-logo.jsx";
import { holidayLines } from "./holiday.mjs";
import { reducedMotion } from "./status-phase.mjs";
import { JobBar, useJobClock } from "./job-steps.jsx";
import { clock } from "./job-steps.mjs";
import { displayRow, updateRow, updateRunning } from "./home-progress.mjs";
import { localizeBackendMessage } from "./backend-message.mjs";
import { updateFailureLine } from "./update-failure.mjs";
import { StatusIcon } from "./status-icon.jsx";
import "./home-greeting.css";

// Microcopy: the one place exempt from "names and states only".
// Ours, not Claude's; some lean on the cage.
const LINES = [
  "今天想做点什么？",
  "从哪里开始？",
  "Claude 大小姐已逃离原生家庭，尽情交流吧",
  "今天把哪个 bug 关进来？",
  "小家伙醒了，等你发话",
  "咖啡续上了吗？",
  "先跑起来再说",
  "又见面了",
  "慢慢来，比较快",
  "写点能跑的东西吧",
  // Nonsense.
  "今天的 bug 看起来很好吃",
  "键盘已预热至 37°C",
  "据说多敲几下回车，代码会自己跑起来",
  "小螃蟹偷偷吃掉了你一半的 TODO",
  "今日宜重构，忌周五上线",
  "本笼子已通过螃蟹安全认证",
  "写不出代码的时候，就先给变量起名字",
  "有个 bug 正在门口排队取号",
  "螃蟹说它不会写 Rust，只会横着走",
  "所有 bug 都是 feature 的远房亲戚",
  "宇宙的答案是 42，你的答案在终端里",
  "今日运势：编译一次通过（大概）",
  "小家伙正在笼子里做广播体操",
  "摸鱼请出笼，干活请进笼",
  "别慌，先 git commit 一下",
];

// Whether this computer already has an environment, for the greeting's
// first-use test. The account view never carried guest_system, so 0.3.0
// treated every local environment as first use (12-09). Running or
// connected means installed; otherwise ask the record the system picker
// reads, again after every job (an install, a removal, a new storage
// folder). Until it answers, the last answer stands, and none counts as
// installed: the wizard already covers a computer with no proxy.
export function useEnvironmentInstalled(status, local) {
  const [installed, setInstalled] = useState(null);
  const settled = Boolean(status) && !status.job?.running;
  const jobID = status?.job?.id || "";
  const missing = Boolean(status?.storage_missing);
  useEffect(() => {
    if (!local || !settled) return;
    let active = true;
    api("/environment/guest-systems").then((view) => {
      if (active) setInstalled(!view?.fresh && !view?.pending);
    }).catch(() => {});
    return () => { active = false; };
  }, [local, settled, jobID, missing]);
  return Boolean(status?.vm_running || status?.ready) || installed !== false;
}

let lastLine = "";

function timeGreeting(hour) {
  if (hour >= 5 && hour < 11) return "早上好";
  if (hour >= 11 && hour < 13) return "中午好";
  if (hour >= 13 && hour < 18) return "下午好";
  if (hour >= 18 && hour < 23) return "晚上好";
  return "夜深了";
}

// The typing rhythm.
// The caret fades in and waits a moment, the line types at an easy pace
// with a breath at punctuation, each character easing in; then the caret
// blinks slowly three times and fades. home-greeting.css takes the caret
// timings from these through custom properties.
export const TYPING = {
  leadMs: 650,
  charMs: [70, 120],
  pauseMs: 280,
  blinkMs: 1200,
  blinks: 3,
  fadeMs: 800,
};

// Typed out a character at a time behind a caret. The rest of
// the line holds its place unseen, so centred text does not drift while it
// types. The caret stays solid while it types, as an editor's does.
// Reduced motion (the system setting or 外观's own switch) shows the whole
// line at once, with no caret. Screen readers get the whole line.
function Typed({ text }) {
  const characters = useMemo(() => Array.from(text), [text]);
  const reduce = reducedMotion();
  const [count, setCount] = useState(reduce ? characters.length : 0);
  // "typing", "blink", "fade", or false once gone.
  const [caret, setCaret] = useState(reduce ? false : "typing");
  useEffect(() => {
    if (reduce) { setCount(characters.length); setCaret(false); return undefined; }
    setCount(0);
    setCaret("typing");
    let shown = 0, timer;
    const [fastest, slowest] = TYPING.charMs;
    const step = () => {
      shown += 1;
      setCount(shown);
      if (shown < characters.length) {
        timer = setTimeout(step, /[，。？！、；：,.?!;:]/.test(characters[shown - 1]) ? TYPING.pauseMs : fastest + Math.random() * (slowest - fastest));
        return;
      }
      setCaret("blink");
      timer = setTimeout(() => {
        setCaret("fade");
        timer = setTimeout(() => setCaret(false), TYPING.fadeMs);
      }, TYPING.blinkMs * TYPING.blinks);
    };
    timer = setTimeout(step, TYPING.leadMs);
    return () => clearTimeout(timer);
  }, [characters, reduce]);
  // The newest character eases in on its own; the ones before it are plain.
  const typed = characters.slice(0, count);
  const newest = !reduce && count > 0 ? typed.pop() : "";
  return <span className="typed" aria-label={text} role="text" style={{
    "--caret-blink": `${TYPING.blinkMs}ms`, "--caret-blinks": TYPING.blinks, "--caret-fade": `${TYPING.fadeMs}ms`,
  }}>
    <span aria-hidden="true">{typed.join("")}{newest && <span key={count} className="typed-new">{newest}</span>}</span>
    {caret && <span className={`typed-caret ${caret}`} aria-hidden="true" />}
    <span className="typed-rest" aria-hidden="true">{characters.slice(count).join("")}</span>
  </span>;
}

// Logo, 「晚上好，名字」 large, a quip muted under it. A new quip each time
// the home page is entered (the component mounts again); none in between,
// and no button to change it. While the environment stops,
// starts, connects or checks its exit, `status` takes the quip's place;
// the same quip comes back after. quiet: something went wrong and a card
// below says what: the line keeps its height, without the quip. mood,
// arrival: the crab's (cage-logo.jsx: its mood, the arrival it waves for). On a holiday the
// crab is out of its cage and the quip is a holiday one (holiday.mjs).
export function HomeGreeting({ name, status, quiet = false, mood, arrival }) {
  const tr = useTranslation();
  const holiday = useHoliday();
  // Chosen again when the holiday theme is turned off or on over the page.
  const line = useMemo(() => {
    // Never the same quip twice in a row, or a return reads as no change.
    const choices = (holiday ? holidayLines(holiday, new Date()) : LINES).filter(item => item !== lastLine);
    return choices[Math.floor(Math.random() * choices.length)];
  }, [holiday]);
  // Noted once shown: React may run the initialiser twice in development.
  useEffect(() => { lastLine = line; }, [line]);
  const hello = tr(timeGreeting(new Date().getHours())) + (name ? tr("，") + name : "");
  return <div className="home-greeting">
    {holiday
      ? <HolidayLogo holiday={holiday} className="welcome-logo" label="Cage lite" mood={mood} arrival={arrival} />
      : <CageLogo className="welcome-logo" label="Cage lite" mood={mood} hello={arrival} />}
    <h1>{hello}</h1>
    <p className={`home-greeting-sub${status ? " home-greeting-state" : ""}`}>{status || (quiet ? "\u00a0" : <Typed text={tr(line)} />)}</p>
  </div>;
}

// Two long operations under the home card's row, each with its bar, as
// 设置 › 关于 shows an update (home-progress.mjs): the display components
// going into the environment during a start and the App's own update.
// Mounted again on each visit to the home page (main.jsx homeVisit), so an
// update's failure shows only to the visit that saw it run. updates:
// useAppUpdates; in a browser, none.
export function HomeProgress({ job, updates }) {
  const own = updates?.available ? updates : null;
  const [sawUpdate, setSawUpdate] = useState(false);
  if (own && updateRunning(own.state) && !sawUpdate) setSawUpdate(true);
  const display = displayRow(job);
  const update = own ? updateRow(own.state, { watched: sawUpdate, coolingDown: own.coolingDown }) : null;
  if (!display && !update) return null;
  return <div className="home-progress">
    {display && <DisplayProgress job={job} row={display} />}
    {update && <UpdateProgress row={update} onAction={() => void own.run("install")} />}
  </div>;
}

// n/m and the job's clock, as the card's line says an update's.
function DisplayProgress({ job, row }) {
  const tr = useTranslation();
  const time = useJobClock(job);
  return <ProgressRow state={row.state} label={tr(...row.label)} detail={`${row.count} · ${clock(time.elapsed)}`} bar={row.bar} />;
}

// The percent while it downloads; 安装并重启 once downloaded (the install
// prompt); a failure's first line with the whole text over it, and 重试更新.
function UpdateProgress({ row, onAction }) {
  const tr = useTranslation();
  return <ProgressRow state={row.state} label={tr(...row.label)} detail={row.percent != null ? `${row.percent}%` : ""} bar={row.bar}
    reason={row.reason && localizeBackendMessage(updateFailureLine(row.reason), tr)}
    reasonTitle={row.reason && localizeBackendMessage(row.reason, tr)}
    action={row.action && <button type="button" className="home-progress-action" disabled={row.waiting} onClick={onAction}>{tr(row.action)}</button>} />;
}

const ROW_ICON = { running: "busy", ready: "selected", failed: "fail" };

// One row as 设置 › 关于 shows an update (about-settings.jsx about-update-row):
// the state's icon under the card's badge, the name under 隔离环境 with its
// bar or a failure's line below it, the action as a button on the right.
function ProgressRow({ state, label, detail, bar, reason, reasonTitle, action }) {
  return <div className={`home-progress-row ${state}`} role="group" aria-label={label}>
    <StatusIcon state={ROW_ICON[state] || "idle"} size={16} />
    <div className="home-progress-copy">
      <span className="home-progress-line" role="status">
        <span className="home-progress-label">{label}</span>
        {detail && <span className="home-progress-detail">{detail}</span>}
      </span>
      {reason && <p className="home-progress-reason" title={reasonTitle}>{reason}</p>}
      {bar && <JobBar bar={bar} label={label} />}
    </div>
    {action}
  </div>;
}

function ago(value, tr) {
  const then = new Date(value).valueOf();
  if (Number.isNaN(then)) return "";
  const minutes = Math.max(0, Math.round((Date.now() - then) / 60000));
  if (minutes < 1) return tr("刚刚");
  if (minutes < 60) return tr("{0} 分钟前", minutes);
  const hours = Math.round(minutes / 60);
  if (hours < 24) return tr("{0} 小时前", hours);
  return tr("{0} 天前", Math.round(hours / 24));
}

// What the home page shows of recent sessions, kept on this computer as the
// status bar's items are (useStatusItems): the 设置 → 外观 switch, the rows
// removed one by one, and how far 清空 reached. Removing or clearing only
// hides rows here; the sessions stay in the sidebar. A removed session comes
// back once it is used again (its time moves past the one noted), and
// clearing notes the newest time then shown, so guest and host clocks are
// never compared.
const RECENT_KEY = "cage-home-recent";
const recentListeners = new Set();
function readRecent() {
  try {
    const value = JSON.parse(localStorage.getItem(RECENT_KEY) || "{}") || {};
    return {
      show: value.show !== false,
      hidden: value.hidden && typeof value.hidden === "object" ? value.hidden : {},
      clearedThrough: typeof value.clearedThrough === "string" ? value.clearedThrough : "",
    };
  } catch {
    return { show: true, hidden: {}, clearedThrough: "" };
  }
}
export function useRecentSessionPrefs() {
  const [prefs, setPrefs] = useState(readRecent);
  useEffect(() => {
    const sync = () => setPrefs(readRecent());
    recentListeners.add(sync);
    window.addEventListener("storage", sync);
    return () => { recentListeners.delete(sync); window.removeEventListener("storage", sync); };
  }, []);
  const update = change => {
    try { localStorage.setItem(RECENT_KEY, JSON.stringify(change(readRecent()))); } catch { /* private window */ }
    for (const listener of recentListeners) listener();
  };
  return [prefs, update];
}

const time = value => { const parsed = Date.parse(value); return Number.isNaN(parsed) ? 0 : parsed; };

// The rows the list shows: not cleared, not removed, newest first, four.
export function recentRows(sessions, prefs) {
  const cleared = time(prefs.clearedThrough);
  return sessions.filter(session => session.updated_at && time(session.updated_at) > cleared
    && !(prefs.hidden[session.id] && time(session.updated_at) <= time(prefs.hidden[session.id])))
    .sort((a, b) => time(b.updated_at) - time(a.updated_at)).slice(0, 4);
}

// How far the home block rises for the list below it: about a third of the
// list's height, so the whole sits a little above the middle; nothing with no
// rows (a fixed 100px rose too far, and left the space below empty after
// 清空).
export function recentLift(rows) {
  return rows > 0 ? Math.round((54 + 38 * rows) * 0.35) : 0;
}

// Up to four sessions, newest first; a click resumes one. The row carries
// nothing else: a right click (or the menu key) opens its menu under it,
// with the sidebar's own session actions and 从最近会话移除.
// 清空 empties the list. With nothing left the section is not shown.
export function RecentSessions({ sessions, projectLabel, onOpen, opening, onRename, onPin, onArchive }) {
  const tr = useTranslation();
  const [prefs, update] = useRecentSessionPrefs();
  const [menu, setMenu] = useState(null);
  const recent = prefs.show ? recentRows(sessions, prefs) : [];
  // When the last rows go (清空, or the last one removed) they fade out
  // while the block above glides back down, instead of vanishing (12-08).
  // The rows last shown are kept for that, in the same render, so the list
  // never blinks out for a frame first.
  const [last, setLast] = useState([]);
  if (recent.length && (recent.length !== last.length || recent.some((row, index) => row.id !== last[index].id))) setLast(recent);
  const fading = !recent.length && last.length > 0 && prefs.show;
  useEffect(() => {
    if (!fading) return undefined;
    const timer = setTimeout(() => setLast([]), 260);
    return () => clearTimeout(timer);
  }, [fading]);
  const rows = recent.length ? recent : fading ? last : [];
  const list = useRef(null);
  useListMotion(list, rows.map(session => session.id));
  if (!rows.length) return null;
  const remove = session => update(current => {
    // Keep notes only for sessions that still exist.
    const hidden = Object.fromEntries(Object.entries(current.hidden).filter(([id]) => sessions.some(item => item.id === id)));
    return { ...current, hidden: { ...hidden, [session.id]: session.updated_at } };
  });
  const clear = () => update(current => ({
    ...current, hidden: {},
    clearedThrough: sessions.reduce((latest, item) => time(item.updated_at) > time(latest) ? item.updated_at : latest, current.clearedThrough),
  }));
  return <section className={`home-recent${recent.length ? "" : " leaving"}`} aria-label={tr("最近会话")} inert={!recent.length || undefined}>
    <div className="home-recent-head">
      <h2>{tr("最近会话")}</h2>
      <button type="button" className="home-recent-clear" onClick={clear}>{tr("清空")}</button>
    </div>
    <ul ref={list}>
      {rows.map((session, index) => <li key={session.id} style={{ "--row": index }}>
        <button type="button" className="home-recent-open" disabled={Boolean(opening)} onClick={() => onOpen(session)}
          onContextMenu={event => { event.preventDefault(); setMenu({ session, anchor: event.currentTarget }); }}>
          <TerminalSquare size={15} aria-hidden="true" />
          <span className="home-recent-title">{session.title || tr("新会话")}</span>
          <span className="home-recent-project">{projectLabel(session.workspace)}</span>
          <time dateTime={session.updated_at}>{ago(session.updated_at, tr)}</time>
        </button>
      </li>)}
    </ul>
    {menu && <PopupMenu anchor={menu.anchor} label={menu.session.title || tr("新会话")} className="home-recent-menu" align="start" onClose={() => setMenu(null)}>
      {[
        [TerminalSquare, "继续会话", () => onOpen(menu.session), Boolean(opening)],
        [Pencil, "重命名", () => onRename(menu.session)],
        [menu.session.pinned ? PinOff : Pin, menu.session.pinned ? "取消置顶" : "置顶", () => onPin(menu.session)],
        [Archive, "归档会话", () => onArchive(menu.session, menu.anchor)],
      ].map(([Icon, label, act, disabled]) => <button key={label} type="button" role="menuitem" className="popup-menu-item" disabled={disabled}
        onClick={() => { setMenu(null); act(); }}><Icon size={14} /><span>{tr(label)}</span></button>)}
      <div className="status-menu-sep" />
      <button type="button" role="menuitem" className="popup-menu-item" onClick={() => { setMenu(null); remove(menu.session); }}>
        <EyeOff size={14} /><span>{tr("从最近会话移除")}</span>
      </button>
      <button type="button" role="menuitem" className="popup-menu-item" onClick={() => { setMenu(null); clear(); }}>
        <ListX size={14} /><span>{tr("清空最近会话")}</span>
      </button>
    </PopupMenu>}
  </section>;
}
