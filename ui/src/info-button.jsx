import React, { useState } from "react";
import { CircleHelp } from "lucide-react";
import { PopupMenu } from "./popup-menu";

// InfoButton: a 「?」 beside a heading that floats what used to sit on the
// page for good (受保护资料, what a listing reads), so the page carries names
// and states only (user 12-08). It opens under the button, one at a time,
// and closes on a click outside or Esc, as the other popups do.
export function InfoButton({ label, children }) {
  const [anchor, setAnchor] = useState(null);
  return <>
    <button type="button" className="icon-button info-button" aria-label={label} title={label}
      aria-haspopup="dialog" aria-expanded={Boolean(anchor)}
      onClick={(event) => setAnchor(anchor ? null : event.currentTarget)}>
      <CircleHelp size={15} aria-hidden="true" />
    </button>
    {anchor && <PopupMenu anchor={anchor} role="dialog" label={label} className="info-popover" align="start" onClose={() => setAnchor(null)}>
      <div className="info-popover-body">{children}</div>
    </PopupMenu>}
  </>;
}
