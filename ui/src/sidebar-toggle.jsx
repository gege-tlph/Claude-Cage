import React, { useLayoutEffect, useRef, useState } from "react";
import "./sidebar-toggle.css";

// The sidebar's one icon, the same wherever its button is: a window whose
// left bar is wide while the sidebar stands beside the page ("docked"),
// narrow while it is hidden ("collapsed"), and wide but faint while it only
// floats over the page ("floating").
//
// Hiding and showing the sidebar replaces the button (it moves between the
// sidebar and the page's header). The new one starts from the state the last
// one showed, so the bar moves on instead of starting over; a header mounted
// again in the same state stays still.
let shown = "";

export function SidebarToggleIcon({ state, size = 18 }) {
  const [from] = useState(() => (shown && shown !== state ? shown : undefined));
  useLayoutEffect(() => { shown = state; }, [state]);
  return (
    <svg className="sidebar-toggle-icon" data-state={state} data-from={from} width={size} height={size} viewBox="0 0 24 24" aria-hidden="true">
      <rect x="3" y="4" width="18" height="16" rx="3.2" />
      <rect className="sidebar-toggle-bar" x="5.7" y="6.7" width="5.2" height="10.6" rx="1.1" />
    </svg>
  );
}

// A key press on the button that is about to go hands the focus to the one
// that takes its place, so the same key works again. A click leaves the focus
// to the page.
let handOver = false;

export function SidebarToggle({ state, onClick, label, size, className, children, ...rest }) {
  const button = useRef(null);
  // Clicked, the button before this one was under the pointer: so is this one.
  const [clicked] = useState(() => Boolean(shown) && shown !== state && !handOver);
  // The sidebar's own button stays in the page while the sidebar is out of
  // sight, where nothing can have the focus.
  useLayoutEffect(() => {
    if (!handOver || button.current.closest("[inert]")) return;
    handOver = false;
    button.current.focus();
  }, [state]);
  return (
    <button type="button" ref={button} data-clicked={clicked ? "" : undefined} aria-label={label} className={className} {...rest}
      onClick={(event) => { handOver = event.detail === 0; onClick?.(event); }}>
      <SidebarToggleIcon state={state} size={size} />
      {children}
    </button>
  );
}
