import React, { useState } from "react";
import { ChevronDown } from "lucide-react";
import { InfoButton } from "./info-button";
import { Fold } from "./fold";
import { api } from "./api";
import "./environment-cache.css";
import { FailureCard } from "./failure-card";
import { localizeBackendMessage } from "./backend-message.mjs";
import { activeInterfaceLanguage, translate, useTranslation } from "./interface-language.mjs";

function size(bytes) {
  if (bytes < 1024) return `${bytes} B`;
  if (bytes < 1024 * 1024) return `${(bytes / 1024).toFixed(1)} KiB`;
  if (bytes < 1024 ** 3) return `${(bytes / (1024 * 1024)).toFixed(1)} MiB`;
  return `${(bytes / 1024 ** 3).toFixed(1)} GiB`;
}

export function EnvironmentCache({ status, onConfirm }) {
  const tr = useTranslation();
  const [disk, setDisk] = useState(null);
  const [diskError, setDiskError] = useState("");
  const [diskFailure, setDiskFailure] = useState(null);
  const [inventory, setInventory] = useState(null);
  const [selected, setSelected] = useState([]);
  const [working, setWorking] = useState(false);
  const [error, setError] = useState("");
  const [result, setResult] = useState(null);
  const disabled = working || !status.ready || status.job?.running;

  async function inspect() {
    const next = await api("/environment/cache/inventory", {});
    setInventory(next);
    setSelected([]);
  }

  async function readDisk(input) {
    setDiskError("");
    setDiskFailure(null);
    try {
      setDisk(await api("/environment/disk-space", input));
    } catch (failure) {
      setDisk(null);
      if (failure.failure) setDiskFailure(failure.failure);
      else setDiskError(failure.message);
    }
  }

  async function cleanPackages() {
    setWorking(true);
    try {
      if (await onConfirm({
        title: "清理 APT 安装包缓存",
        body: "已下载的 APT 安装包将删除，需要时会重新下载。",
        confirm: "清理",
      })) await readDisk({ action: "clean-packages", plan_id: disk.plan_id });
    } finally { setWorking(false); }
  }

  async function refresh() {
    setWorking(true);
    setError("");
    setResult(null);
    try {
      if (status.vm_running) await readDisk({ action: "inspect" });
      if (status.ready) await inspect();
    }
    catch (failure) { setInventory(null); setSelected([]); setError(failure.message); }
    finally { setWorking(false); }
  }

  async function mutate(action, batch) {
    setWorking(true);
    setError("");
    try {
      const cleaning = action === "clean";
      const choices = inventory.items.filter(item => selected.includes(item.id));
      const confirmed = await onConfirm({
        title: cleaning ? "清理所选缓存？" : "恢复这批缓存？",
        body: cleaning
          ? translate("将移动 {0} 项缓存（{1}）到恢复批次。\n{2}。\n账户、登录、会话、项目和持久磁盘保留。恢复副本仍占用空间，客户端下次使用时可能重新生成缓存。", choices.length, size(choices.reduce((total, item) => total + item.bytes, 0)), choices.map(item => translate(item.title)).join(translate("、")))
          : "只恢复这批缓存。正在使用的缓存和原位置新生成的数据都会保留，恢复不会覆盖它们。",
        confirm: cleaning ? "清理缓存" : "恢复缓存",
      });
      if (!confirmed) return;
      const outcome = await api(`/environment/cache/${action}`, cleaning
        ? { plan_id: inventory.plan_id, items: selected }
        : { batch });
      setResult({ ...outcome, action, titles: Object.fromEntries(inventory.items.map(item => [item.id, item.title])) });
      // Refresh only as part of the explicit user operation, never on mount or a timer.
      await inspect();
    } catch (failure) {
      setInventory(null);
      setSelected([]);
      setError(failure.message);
    } finally { setWorking(false); }
  }

  return <section className="environment-cache" aria-label={tr("环境清理")} aria-busy={working}>
    <div className="env-block-head">
      <h4>{tr("环境清理")}</h4>
      {inventory && <InfoButton label={tr("受保护资料")}>
        <strong>{tr("以下资料保留")}</strong>
        {inventory.protected.map(item => <p key={item.title}>{localizeBackendMessage(item.title, tr)}{tr("：发现") + " "}{item.present}{" " + tr("处")}{item.unknown ? tr("，{0} 处无法确认", (item.unknown)) : ""}</p>)}
        {inventory.notice && <p className="info-popover-note">{localizeBackendMessage(inventory.notice, tr)}</p>}
      </InfoButton>}
    </div>
    <div className="environment-version-actions">
      {(status.vm_running || status.ready) && <button disabled={working || status.job?.running} onClick={refresh}>
        {working ? tr("正在处理…") : disk || inventory ? tr("重新盘点") : status.ready ? tr("只读盘点") : tr("查看环境磁盘用量")}
      </button>}
      {status.vm_running && disk?.plan_id && <button disabled={working || status.job?.running} onClick={cleanPackages}>{tr("清理 APT 安装包缓存")}</button>}
      {inventory && <button disabled={disabled || !selected.length} onClick={() => mutate("clean")}>{tr("清理所选缓存")}{selected.length ? `（${selected.length}）` : ""}</button>}
    </div>
    {status.vm_running && disk && <p role="status">{disk.available < Math.min(disk.total * 0.05, 1024 ** 3) && <><strong>{tr("环境磁盘空间不足")}</strong>{" · "}</>}{tr("可用空间 {0} / {1}；APT 安装包缓存 {2}", size(disk.available), size(disk.total), size(disk.packages))}</p>}
    {diskFailure && <FailureCard compact failure={diskFailure} />}
    {diskError && <p role="alert" className="error-message">{localizeBackendMessage(diskError, tr)}</p>}
    {!status.ready && !status.vm_running && <p className="field-help">{tr("请先启动环境")}</p>}
    {error && <p role="alert" className="error-message">{tr(error)}</p>}
    <Fold open={Boolean(result)}>{result && <div role="status" className="cache-result">
      <strong>{result.status === "partial" ? tr("部分项目未完成，请查看原因") : result.action === "clean" ? tr("缓存清理完成，恢复副本已保留") : tr("缓存恢复完成")}</strong>
      {result.outcomes.map(item => <p key={item.id}>{localizeBackendMessage(result.titles[item.id] || item.id, tr)}{tr("：")}{localizeBackendMessage(item.reason, tr)}</p>)}
    </div>}</Fold>
    {inventory && <>
      <div className="cache-items">
        {inventory.items.filter(item => item.state !== "absent").map(item => <label className="check-line cache-item" key={item.id}>
          <input type="checkbox" aria-label={localizeBackendMessage(item.title, tr)} checked={selected.includes(item.id)} disabled={disabled || item.state !== "ready"}
            onChange={event => setSelected(previous => event.target.checked ? [...previous, item.id] : previous.filter(id => id !== item.id))} />
          <span><strong>{localizeBackendMessage(item.title, tr)}</strong><small>{item.location}</small><small>{localizeBackendMessage(item.reason, tr)}</small></span>
          <span className="cache-size">{size(item.bytes)}<small>{item.files}{" " + tr("个文件")}</small></span>
        </label>)}
      </div>
      {!inventory.items.some(item => item.state !== "absent") && <p>{tr("未发现允许清单中的缓存。")}</p>}
      <details className="cache-recovery env-fold" aria-label={tr("缓存恢复批次")}>
        <summary className="fold-summary"><ChevronDown size={15} className="fold-chevron" aria-hidden="true" />{tr("缓存恢复批次")}<span className="env-fold-count">{inventory.batches.length}</span></summary>
        {!inventory.batches.length && <p className="field-help">{tr("暂无可恢复批次。")}</p>}
        {inventory.batches.map(batch => <div className="setting-summary-row" key={batch.id}>
          <span>{new Date(batch.created_at * 1000).toLocaleString(activeInterfaceLanguage())} · {batch.count}{" " + tr("项缓存")}</span>
          <button disabled={disabled} onClick={() => mutate("restore", batch.id)}>{tr("恢复此批缓存")}</button>
        </div>)}
      </details>
    </>}
  </section>;
}
