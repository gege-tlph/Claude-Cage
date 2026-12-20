import React from "react";
import { StatusIcon } from "./status-icon";

// The state at the end of a window's row in the sidebar, the same for every
// kind of window: … while it opens or closes, the failure's circle once it
// did not open or ended by itself, ● while it runs.
export function DesktopRowStatus({ working = false, failed = false, running = false }) {
  if (working) return <span className="account-desktop-status" aria-hidden="true">…</span>;
  if (failed) return <StatusIcon state="fail" size={14} className="account-desktop-failed" />;
  return running ? <span className="account-desktop-status" aria-hidden="true">●</span> : null;
}

// rowState names that state for the row's label, after its name.
export const rowState = (tr, { working = false, failed = false, crashed = false, running = false }) =>
  working ? " " + tr("· 处理中") : failed ? " " + tr(crashed ? "· 意外退出" : "· 打开失败") : running ? " " + tr("· 运行中") : "";
