import React from "react";
import { CircleArrowUp, DatabaseZap, LoaderCircle, RefreshCw, Trash2, Wrench } from "lucide-react";
import { PopupMenu } from "./popup-menu";
import { useTranslation } from "./interface-language.mjs";
import "./app-manage-menu.css";

// 管理 of a desktop application (a plugin's, or Claude Desktop), under the
// button that opened it: 修复, 检查更新 (更新 once the vendor offers a newer
// release), 数据管理 and 卸载. update: the check's answer (version, latest,
// update, checking); checked: 检查更新 was pressed here and found none. Each
// action but 检查更新 closes the popup first; 数据管理 opens its own popup
// under the same button. A missing handler leaves its item out.
export function AppManageMenu({ anchor, title, update = null, checking = false, checked = false, disabled = false, noData = false,
  onClose, onRepair, onUpdate, onCheck, onData, onRemove }) {
  const tr = useTranslation();
  const then = (action) => () => { onClose(); action(anchor); };
  const newer = Boolean(update?.update && update.latest);
  const waiting = checking || Boolean(update?.checking);
  return (
    <PopupMenu anchor={anchor} label={tr("{0} 管理", title)} onClose={onClose} className="app-manage-menu">
      {onRepair && <button type="button" role="menuitem" className="popup-menu-item" disabled={disabled} onClick={then(onRepair)}>
        <Wrench size={15} aria-hidden="true" /><span>{tr("修复")}</span>
      </button>}
      {newer ? (
        <button type="button" role="menuitem" className="popup-menu-item app-manage-update" disabled={disabled} onClick={then(onUpdate)}>
          <CircleArrowUp size={15} aria-hidden="true" /><span>{tr("更新")}</span>
          <small className="popup-menu-hint">{update.latest}</small>
        </button>
      ) : onCheck && (
        <button type="button" role="menuitem" className="popup-menu-item" disabled={disabled} aria-disabled={waiting || undefined}
          onClick={() => { if (!waiting) onCheck(); }}>
          {waiting ? <LoaderCircle size={15} className="spin" aria-hidden="true" /> : <RefreshCw size={15} aria-hidden="true" />}
          <span>{tr(waiting ? "正在检查更新" : "检查更新")}</span>
          {!waiting && checked && update?.version && <small className="popup-menu-hint">{tr("已是最新 · {0}", update.version)}</small>}
        </button>
      )}
      {onData && <button type="button" role="menuitem" className="popup-menu-item" disabled={disabled || noData} onClick={then(onData)}>
        <DatabaseZap size={15} aria-hidden="true" /><span>{tr("数据管理")}</span>
        {noData && <small className="popup-menu-hint">{tr("暂无数据")}</small>}
      </button>}
      {onRemove && <>
        <div className="popup-menu-separator" role="separator" />
        <button type="button" role="menuitem" className="popup-menu-item app-manage-danger" disabled={disabled} onClick={then(onRemove)}>
          <Trash2 size={15} aria-hidden="true" /><span>{tr("卸载")}</span>
        </button>
      </>}
    </PopupMenu>
  );
}

// 有新版本 and the version, under the title of 未启动 while the vendor offers a
// newer release: the update, after its question.
export function UpdateBadge({ latest, disabled = false, onUpdate }) {
  const tr = useTranslation();
  return (
    <button type="button" className="app-update-badge" disabled={disabled} title={tr("更新到 {0}", latest)}
      onClick={(event) => onUpdate(event.currentTarget)}>
      <CircleArrowUp size={14} aria-hidden="true" />
      <span>{tr("有新版本 {0}", latest)}</span>
    </button>
  );
}
