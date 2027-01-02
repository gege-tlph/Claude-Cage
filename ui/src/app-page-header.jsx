import React, { createContext, useCallback, useContext, useEffect, useLayoutEffect, useRef, useState } from "react";
import { CLOSED_UP, headerForm, headerHolds, screenSettled, turned } from "./app-page-header.mjs";
import { reducedMotion } from "./status-phase.mjs";
import "./app-page-header.css";

// The header of an application's page (Claude Desktop, an account's, a
// plugin's) while there is no picture: as high as the other pages' and with
// the same name as its entry in the sidebar. It lies over the page, so nothing
// under it moves. Once the picture shows, it closes up into the small form of
// the page's own title bar (desktop-title-bar.jsx): the handle, in a split the
// name, or the bar itself where that is down. Once the application closes, it
// opens out of it again. In a split each half has its own.
//
// AppPage goes around the page, AppPageHeader is the header's place in it, and
// AppScreen stands beside each screen there.
const Page = createContext(null);

// A page that gives way to another one of the same application in one step (the
// environment's veil, main.jsx): the header opens there, out of what it was.
let handed = null;

const HANDLE = { width: 44, height: 9, radius: 8, form: "handle" };

// The title bar's small form as it stands on the page now.
function smallForm(node) {
  const float = node?.parentElement?.querySelector(".desktop-title-float");
  const down = float?.hasAttribute("data-shown");
  const small = float?.querySelector(down ? ":scope > header" : ":scope > .desktop-title-tag");
  const box = small?.getBoundingClientRect();
  if (!box?.width) return null;
  return { width: box.width, height: box.height, radius: parseFloat(getComputedStyle(small).borderBottomLeftRadius) || 0,
    form: down ? "bar" : small.matches(".desktop-title-handle") ? "handle" : "name" };
}

function setSmall(node, { width, height, radius, form }) {
  for (const [name, value] of Object.entries({ width, height, radius })) node.style.setProperty(`--small-${name}`, `${value}px`);
  node.dataset.small = form;
}

// Changes the header without its transitions and those of what it holds.
function atOnce(node, change) {
  node.dataset.still = "";
  change();
  void node.offsetWidth;
  delete node.dataset.still;
}

// name: as its entry in the sidebar has it. button: 展开侧栏, on the leftmost
// page. running: the application runs as far as is known, so its page starts
// without the header. downloads: the 下载 button, in the header or in the title
// bar (BarDownloads). actions: what both have (向右拆分). page: names the page
// across two that replace each other. onAway: told whether the header is away.
export function AppPage({ name, button = null, running = false, downloads = null, actions = null, page = "", onAway, children }) {
  const [form, setForm] = useState(() => headerForm(running));
  const header = useRef(null);
  const now = useRef(form);
  const small = useRef(HANDLE);
  const settled = useRef(false);
  const measure = useCallback(() => { small.current = smallForm(header.current) || small.current; }, []);
  const turn = useCallback((away) => {
    const node = header.current;
    const next = turned(now.current, away, reducedMotion());
    // Without the header the page itself is going, and its screen with it.
    if (!node || next === now.current) return;
    if (away) measure();
    // Turned round on its way, it goes on from where it is.
    if (now.current.moving || away) setSmall(node, small.current);
    else atOnce(node, () => setSmall(node, small.current));
    now.current = next;
    setForm(next);
  }, []);
  // What AppScreen says: about to go, gone, and showing.
  const screen = useRef({
    leaving: measure,
    gone: () => { settled.current = false; turn(false); },
    settled: () => { settled.current = true; turn(true); },
  }).current;
  // It turned out not to run. While its picture shows, that says more.
  useLayoutEffect(() => { if (!running && !settled.current) turn(false); }, [running]);
  useEffect(() => {
    if (!form.moving) return undefined;
    const timer = setTimeout(() => { now.current = { ...now.current, moving: false }; setForm(now.current); }, CLOSED_UP);
    return () => clearTimeout(timer);
  }, [form]);
  useLayoutEffect(() => { onAway?.(form.away); }, [form.away]);
  useLayoutEffect(() => {
    const node = header.current;
    if (page && handed?.page === page && !now.current.away && !reducedMotion()) {
      atOnce(node, () => { setSmall(node, handed.small); node.dataset.away = ""; });
      delete node.dataset.away;
      now.current = { away: false, moving: true };
      setForm(now.current);
    }
    return () => {
      if (!page || !now.current.away) return;
      // Its title bar is still on the page here.
      measure();
      handed = { page, small: small.current };
      queueMicrotask(() => { handed = null; });
    };
  }, []);
  return <Page.Provider value={{ name, button, downloads, actions, form, header, screen }}>{children}</Page.Provider>;
}

// No header element: the title bars' rules are for those in a pane.
export function AppPageHeader() {
  const { name, button, downloads, actions, form, header } = useContext(Page);
  return <div ref={header} className="chrome management-header app-page-header" inert={form.away}
    data-away={form.away ? "" : undefined} data-moving={form.moving ? "" : undefined}>
    {button}
    <h1>{name}</h1>
    <div className="app-page-header-actions">{headerHolds(form) && downloads}{actions}</div>
  </div>;
}

// 下载 in the title bar. While the header has it the bar, out of sight, keeps
// its place: it is as wide as it will be once the header has become it.
export function BarDownloads() {
  const { downloads, form } = useContext(Page);
  return downloads && headerHolds(form) ? <span className="browser-download-button" aria-hidden="true" /> : downloads;
}

// Beside a screen (useRemoteScreen): tells the page's header when the picture
// shows and when the screen goes. on: there is a screen, its application runs.
// A class, as no hook runs before a commit changes the page: the title bar is
// measured as it stood, before 管理 and 关闭 leave it with the application.
export class AppScreen extends React.Component {
  static contextType = Page;
  settled = false;
  getSnapshotBeforeUpdate(before) {
    if (before.on && !this.props.on) this.context?.screen.leaving();
    return null;
  }
  componentDidMount() { this.tell(false); }
  componentDidUpdate(before) { this.tell(before.on); }
  componentWillUnmount() {
    if (!this.props.on) return;
    this.context?.screen.leaving();
    this.context?.screen.gone();
  }
  tell(wasOn) {
    const settled = this.props.on && screenSettled(this.props.shown);
    if (settled && !this.settled) this.context?.screen.settled();
    else if (wasOn && !this.props.on) this.context?.screen.gone();
    this.settled = settled;
  }
  render() { return null; }
}
