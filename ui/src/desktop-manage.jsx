import React, { useEffect, useState } from "react";
import { Settings2 } from "lucide-react";
import { api } from "./api";
import { AppManageMenu } from "./app-manage-menu";
import { claudeDesktopConfirm } from "./desktop-install-confirm.mjs";
import { useTranslation } from "./interface-language.mjs";

// 管理 of Claude Desktop where its own page does not offer it: on the title
// bar of a Desktop that runs (bar), and beside 打开 of a numbered one that
// does not. It holds 修复 and 检查更新 (更新 once a newer release is known).
// The package is one for all Desktops: either action closes those that run
// and opens them again (replaceClaudeDesktop). 数据管理 and 卸载 need them
// closed and stay on the default Desktop's page.
export function DesktopManage({ bar = false, disabled = false, onConfirm, onStatus, onSubmitted }) {
  const tr = useTranslation();
  const [anchor, setAnchor] = useState(null);
  const [update, setUpdate] = useState(null);
  const [checking, setChecking] = useState(false);
  const [checked, setChecked] = useState(false);
  const open = Boolean(anchor);
  // The check's last answer, read as the menu opens, and again while a check
  // runs beside.
  useEffect(() => {
    if (!open) return undefined;
    let live = true, timer;
    const read = () => api("/claude-desktop/update").then((value) => {
      if (!live) return;
      setUpdate(value);
      if (value?.checking) timer = setTimeout(read, 3000);
    }, () => {});
    setChecked(false);
    read();
    return () => { live = false; clearTimeout(timer); };
  }, [open]);
  const check = async () => {
    setChecking(true);
    try {
      setUpdate(await api("/claude-desktop/check", {}));
      setChecked(true);
    } catch (e) {
      onStatus?.(e.message, "error");
    } finally {
      setChecking(false);
    }
  };
  // The job's steps and its failure show where every Desktop job's do.
  const run = async (action, button) => {
    try {
      // Unread, a Desktop is taken to run: the question then names the closing.
      const running = bar || await api("/claude-desktop").then((value) => value?.any_running ?? value?.running ?? true, () => true);
      if (!(await onConfirm({ ...claudeDesktopConfirm(action, Boolean(running)), anchor: button }))) return;
      await api("/claude-desktop/" + action, {});
      await onSubmitted?.();
    } catch (e) {
      onStatus?.(e.message, "error");
    }
  };
  return <>
    <button type="button" className={bar ? "icon-button desktop-manage" : "quiet-button"} disabled={disabled}
      aria-label={bar ? tr("管理") : undefined} title={bar ? tr("管理") : undefined} aria-haspopup="menu" aria-expanded={open}
      onClick={(event) => { const next = event.currentTarget; setAnchor((current) => current ? null : next); }}>
      <Settings2 size={15} aria-hidden="true" />{!bar && tr("管理")}
    </button>
    {open && <AppManageMenu anchor={anchor} title="Claude Desktop" update={update} checking={checking} checked={checked} disabled={disabled}
      onClose={() => setAnchor(null)} onCheck={check} onRepair={(button) => run("repair", button)} onUpdate={(button) => run("update", button)} />}
  </>;
}
