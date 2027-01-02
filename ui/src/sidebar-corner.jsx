import React, { useEffect, useRef, useState } from "react";
import { useTranslation } from "./interface-language.mjs";
import { ExpandSidebar } from "./pane-headers";
import { shownMark } from "./session-attention.mjs";
import "./sidebar-corner.css";

// 展开侧栏 on a page whose header is away: Claude Desktop's and a plugin desktop
// application's while their picture shows (app-page-header.jsx). The button has the same place in the window as everywhere
// else, but a program's own menu or tabs are there, so it only comes when it
// is wanted: at rest a short tab at the window's left edge stands for it. The
// pointer on the tab brings the button out in its corner, and resting there
// floats the sidebar as resting on the button does; both go once the pointer
// has left. The first moment on such a page it is out, so that a
// click on 收起侧栏 can be taken back on the spot and one sees where it goes.

// The pointer rests this long on the tab before the button comes; it stays
// this long after the pointer has left, and this long at first.
export const COME_AFTER = 80, GO_AFTER = 400, FIRST = 900;

export function SidebarCorner({ mark, peek, floating, onClick }) {
  const tr = useTranslation();
  const own = useRef(null), timer = useRef(0);
  const [out, setOut] = useState(true);
  const later = (action, delay) => { clearTimeout(timer.current); timer.current = setTimeout(action, delay); };
  // The keyboard in it keeps it, and a pointer that was there before it came.
  const go = () => {
    if (own.current?.querySelector(":hover, :focus-visible")) later(go, GO_AFTER);
    else setOut(false);
  };
  useEffect(() => { later(go, FIRST); return () => clearTimeout(timer.current); }, []);
  // Under the floating sidebar, whose own button is over it, it stays: there
  // it is when the sidebar goes.
  const shown = out || floating;
  // A click counts anywhere on the two, also from the one to the other: the
  // corner slides over the tab while the pointer rests there.
  return (
    <div className="sidebar-corner" ref={own} data-shown={shown ? "" : undefined}
      data-sidebar-peek="" onClick={onClick}
      onPointerDown={(event) => { peek.onPointerDown(event); if (event.button === 0) clearTimeout(timer.current); }}
      onPointerEnter={(event) => { peek.onPointerEnter(event); if (event.pointerType === "mouse") later(() => setOut(true), COME_AFTER); }}
      onPointerLeave={(event) => { peek.onPointerLeave(event); later(go, GO_AFTER); }}
      onFocus={(event) => { if (event.target.matches(":focus-visible")) { clearTimeout(timer.current); setOut(true); } }}
      onBlur={() => later(go, GO_AFTER)}>
      <button type="button" className={`sidebar-corner-tab ${mark ? shownMark(mark) : ""}`} tabIndex={-1} aria-hidden="true" title={tr("展开侧栏")} />
      <div className="sidebar-corner-panel"><ExpandSidebar mark={mark} floating={floating} /></div>
    </div>
  );
}
