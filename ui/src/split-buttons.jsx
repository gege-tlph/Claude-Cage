import React from "react";
import { Maximize2, Minimize2 } from "lucide-react";
import { useTranslation } from "./interface-language.mjs";

// A split pane's two ways out, the same on terminals, web pages and Claude
// Desktop (user 12-13): 退出分屏 shows this pane on its own across the
// workspace; 移出分屏 takes only this pane out, the others keep theirs.
export const ExpandPane = ({ onClick }) => { const tr = useTranslation(); return <button type="button" className="icon-button expand-pane"
  aria-label={tr("退出分屏")} title={tr("在整个工作区显示此页")} onClick={onClick}><Maximize2 size={14} /></button>; };

export const LeavePane = ({ onClick }) => { const tr = useTranslation(); return <button type="button" className="icon-button leave-pane"
  aria-label={tr("移出分屏")} title={tr("移出分屏")} onClick={onClick}><Minimize2 size={14} /></button>; };
