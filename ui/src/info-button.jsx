import React, { useState } from "react";
import { CircleHelp } from "lucide-react";
import { PopupMenu } from "./popup-menu";

// InfoButton: a 「?」 beside a heading that floats what used to sit on the
// page for good (受保护资料, what a listing reads), so the page carries names
// and states only. It opens under the button, one at a time,
// and closes on a click outside or Esc, as the other popups do.
export function InfoButton({ label, children, className = "", popupClassName = "", align = "start", size = 15 }) {
  const [anchor, setAnchor] = useState(null);
  return <>
    <button type="button" className={`icon-button info-button ${className}`} aria-label={label} title={label}
      aria-haspopup="dialog" aria-expanded={Boolean(anchor)}
      onClick={(event) => setAnchor(anchor ? null : event.currentTarget)}>
      <CircleHelp size={size} aria-hidden="true" />
    </button>
    {anchor && <PopupMenu anchor={anchor} role="dialog" label={label} className={`info-popover ${popupClassName}`} align={align} onClose={() => setAnchor(null)}>
      <div className="info-popover-body" tabIndex={-1} data-autofocus="">{children}</div>
    </PopupMenu>}
  </>;
}
