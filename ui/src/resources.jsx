import React, { useEffect, useRef, useState } from "react";
import { api } from "./api";
import { SafetyMessage } from "./safety-message";
import { useTranslation } from "./interface-language.mjs";
import { useWindowVisibility } from "./window-visibility";
import { resourceOutOfRange, resourceRestart } from "./settings-pending.mjs";
import { keepReading, lastReading } from "./last-reading.mjs";
import { patient } from "./failure-flows.mjs";
import { PageWait } from "./page-wait.jsx";
import { useWait } from "./page-wait.mjs";
import { getClientContext } from "./client-context.mjs";

// resourceNames names what the draft changes, for 「待应用：」.
function resourceNames(draft, data, preallocate) {
  const names = [];
  if (!draft.automatic) {
    if (draft.cpus !== data.cpus) names.push("CPU 上限");
    if (draft.memory_gib !== data.memory_gib) names.push("内存上限");
    if (draft.disk_gib !== data.disk_gib) names.push("硬盘上限");
  }
  if (preallocate !== Boolean(data.preallocate)) names.push("启动时分配全部内存");
  if (!names.length) names.push("计算资源");
  return names;
}

const gib = (bytes) => `${(bytes / 1073741824).toFixed(1)} GiB`;

const allocationFrom = (data) => ({
  automatic: data.automatic,
  memory_gib: data.memory_gib,
  cpus: data.cpus,
  disk_gib: data.disk_gib,
  // 启动时分配全部内存: undefined until switched here, so the saved value shows.
  preallocate: undefined,
});

// The settings page commits these through its one submit bar (onPending):
// while the environment runs, 应用并重启 or 下次启动生效 (design 2026-12-07).
// One measure of the running environment: its name, the value, the limit
// this start runs with, and a bar when the value is a share. With no
// reading (stopped, or no sample yet) the tile stays, a dash and an empty
// bar, so nothing moves when one comes; waiting, the bar
// breathes.
function ResourceTile({ name, value, limit, ratio, bar = false, waiting = false }) {
  const share = Number.isFinite(ratio) ? Math.max(0, Math.min(1, ratio)) : null;
  return <div className="resource-tile">
    <span className="resource-tile-name">{name}</span>
    {value == null ? <strong className="resource-tile-none" aria-label={waiting ? undefined : name}>—</strong> : <strong>{value}</strong>}
    {share !== null ? <span className="resource-tile-bar" role="meter" aria-label={name} aria-valuemin={0} aria-valuemax={100} aria-valuenow={Math.round(share * 100)}><span style={{ width: `${share * 100}%` }} /></span>
      : bar && <span className={`resource-tile-bar${waiting ? " waiting" : ""}`} aria-hidden="true" />}
    {limit && <small>{limit}</small>}
  </div>;
}

// startWay: what a start does now (startRoute, settings.jsx): the apply below
// starts the environment, so it goes only when that is "start"; "network"
// (no proxy yet) leads there by onStartRoute, as home's 启动环境 does.
export function ResourceSettings({ status, onConfirm, onPending, startWay = "start", onStartRoute }) {
  const tr = useTranslation();
  const windowVisible = useWindowVisibility();
  const [data, setData] = useState(null);
  const [error, setError] = useState("");
  const [readError, setReadError] = useState(null);
  const [starting, setStarting] = useState(false);
  const [draft, setDraft] = useState(null);
  const shown = useRef(null);
  useEffect(() => {
    if (data && data.runtime !== "container") {
      const previous = shown.current;
      shown.current = data;
      // A draft nobody edited follows the saved allocation, also when it
      // changed elsewhere (放弃修改 in the status bar's 待重启).
      const untouched = (current) => previous && current.preallocate === undefined &&
        ["automatic", "memory_gib", "cpus", "disk_gib"].every((key) => current[key] === previous[key]);
      setDraft((current) => !current || (current.automatic && data.automatic) || untouched(current) ? { ...allocationFrom(data), preallocate: current?.preallocate } : current);
    }
  }, [data]);
  // save stores the allocation without a restart, and answers as a step of
  // the apply (settings-apply.mjs). A value out of range is not sent: the
  // submit bar waits (ready below) and the field says so (aria-invalid), its
  // help text naming the range.
  const alive = useRef(true);
  useEffect(() => { alive.current = true; return () => { alive.current = false; }; }, []);
  const save = async () => {
    if (outOfRange.length) return { canceled: true };
    setStarting(true);
    try {
      await api("/environment/resources", { allocation: draft });
      // Stored: a moment without the backend now is waited out, no failure.
      const next = await patient(api)("/environment/resources");
      setData(next);
      setDraft(allocationFrom(next));
      setError("");
      return { ok: true };
    } catch (e) { setError(e.message); return { step: "resources", error: e, shown: alive.current }; }
    finally { setStarting(false); }
  };
  const read = async (live = () => alive.current) => {
    try {
      const next = await api("/environment/resources");
      if (live()) { setData(next); setReadError(null); }
      return true;
    } catch (e) {
      if (live()) setReadError(e);
      return false;
    }
  };
  useEffect(() => {
    if (!windowVisible) return;
    let live = true;
    let timer;
    const refresh = async () => {
      await read(() => live);
      if (live) timer = setTimeout(refresh, 4000);
    };
    refresh();
    return () => { live = false; clearTimeout(timer); };
  }, [status.vm_running, status.job?.running, windowVisible]);
  const shrinkingDisk = Boolean(
    data?.configured_disk_bytes > 0 &&
      data?.disk_gib > 0 &&
      data.disk_gib * 1073741824 < data.configured_disk_bytes,
  );
  const apply = async () => {
    if (!(await onConfirm(shrinkingDisk ? {
      title: tr("应用配置并缩小虚拟硬盘？"),
      body: tr("停止环境时终端里正在运行的命令和 Claude Code 会话、浏览器、编辑器、Claude Desktop 将结束运行，请确认你的工作已保存。应用配置并调整虚拟硬盘，如果失败将自动恢复原硬盘大小。"),
      confirm: tr("确认并调整硬盘"),
    } : {
      title: "重启并应用已保存的资源配置？",
      body: "停止环境时终端里正在运行的命令和 Claude Code 会话、浏览器、编辑器、Claude Desktop 将结束运行，请确认你的工作已保存。",
      confirm: "重启并应用",
    }))) return;
    setStarting(true);
    try { await api("/environment/resources", {}); setError(""); }
    catch (e) { setError(e.message); }
    finally { setStarting(false); }
  };
  const observation = data?.observation;
  const guest = observation?.guest;
  const fresh = Boolean(data?.running && observation && Date.now() - Date.parse(observation.observed_at) < 10000);
  // The environment's disk keeps its contents while stopped: its last
  // reading still holds then.
  const freshDisk = fresh && guest?.disk_total_bytes ? { used: guest.disk_used_bytes, total: guest.disk_total_bytes } : null;
  useEffect(() => { if (freshDisk) keepReading("environment-disk", freshDisk); }, [freshDisk?.used, freshDisk?.total]);
  const disk = freshDisk || (!data?.running && lastReading("environment-disk")) || null;
  // A backend out of reach the workbench says itself.
  const resourceError = error || (!readError?.unreachable && readError?.message) || data?.resource_error;
  const resourcesVerified = data?.resources_verified === true && !resourceError;
  const busy = starting || status.job?.running;
  const preallocate = Boolean(draft?.preallocate ?? data?.preallocate);
  const minMemory = Math.max(data?.min_memory_gib || 2, preallocate ? data?.min_preallocated_gib || 0 : 0);
  // No bubble of the browser's own for a value out of range (UI scan 12-14).
  const outOfRange = draft && data ? resourceOutOfRange(draft, data, preallocate) : [];
  const invalid = (key) => outOfRange.includes(key) || undefined;
  const switchPreallocate = (on) => {
    setDraft((current) => ({
      ...current,
      preallocate: on,
      ...(on && !current.automatic ? { memory_gib: Math.max(current.memory_gib || 0, data.min_preallocated_gib || 0) } : {}),
    }));
  };
  const dirty = draft && data && (preallocate !== Boolean(data.preallocate) || draft.automatic !== data.automatic || (!draft.automatic && (draft.memory_gib !== data.memory_gib || draft.cpus !== data.cpus || draft.disk_gib !== data.disk_gib)));
  const saveRef = useRef(save);
  saveRef.current = save;
  const names = dirty ? resourceNames(draft, data, preallocate) : [];
  // Whether the draft differs from what the running environment uses: set
  // back to that, it is saved without a restart.
  const restart = Boolean(dirty && data.running && resourceRestart(draft, data, preallocate));
  useEffect(() => {
    if (!onPending) return;
    onPending(dirty ? { names, restart, ready: !outOfRange.length, save: () => saveRef.current(), undo: () => setDraft(allocationFrom(data)) } : null);
  }, [onPending, dirty, restart, names.join(), data, outOfRange.join()]);
  useEffect(() => () => onPending?.(null), [onPending]);
  const edit = (key, value) => {
    setDraft((current) => ({ ...current, automatic: false, [key]: value === "" ? "" : Number(value) }));
  };
  const reset = () => {
    const defaultDisk = data.configured_disk_bytes > 0
      ? Math.round(data.configured_disk_bytes / 1073741824)
      : Math.round((data.recommended_disk_bytes || 24 * 1073741824) / 1073741824);
    setDraft({
      automatic: true,
      memory_gib: data.recommended_memory_bytes / 1073741824,
      cpus: data.recommended_cpus,
      disk_gib: defaultDisk,
      preallocate: false,
    });
    setError("");
  };
  // Until the resources are read, and while they cannot be, the page keeps
  // their height (settings.css): what is below them does not move.
  const unread = !data || (data.runtime !== "container" && !draft);
  const wait = useWait(unread && !readError);
  if (unread || wait) return <section className="environment-versions resource-settings is-unread" aria-label={tr("计算资源")}
    data-preallocate={getClientContext().server_platform === "windows" || undefined}>
    <div className="resource-unread">
      <PageWait wait={wait} error={readError} path="/environment/resources" failed="读取资源配置失败，原因是{0}" onRetry={() => read()} />
    </div>
  </section>;
  if (data.runtime === "container") return <section className="environment-versions" aria-label={tr("计算资源")}>
    <h4>{tr("服务器容器资源上限")}</h4>
    <div className="setting-summary-row"><span>{tr("资源限制核验")}</span><strong>{data.running ? resourcesVerified ? tr("已核验") : tr("未通过核验") : tr("环境未运行")}</strong></div>
    <div className="setting-summary-row"><span>{tr("容器 CPU 上限")}</span><strong>{data.running ? resourcesVerified ? tr("{0} 个逻辑核心", (data.configured_cpus)) : tr("未核验") : tr("{0} 个逻辑核心", (data.recommended_cpus))}</strong></div>
    <div className="setting-summary-row"><span>{tr("容器内存上限")}</span><strong>{data.running ? resourcesVerified ? gib(data.configured_memory_bytes) : tr("未核验") : gib(data.recommended_memory_bytes)}</strong></div>
    <div className="setting-summary-row"><span>{tr("进程与线程总数上限")}</span><strong>{data.running ? resourcesVerified ? data.pids_limit : tr("未核验") : tr("运行后核验")}</strong></div>
    <p className="field-help">{data.running ? resourcesVerified ? tr("已从服务器核验容器所属资源组的实际限制。实时内存与 CPU 用量尚未提供。") : tr("无法确认运行中容器的实际资源限制，请查看下方错误或等待重新核验。") : tr("环境尚未运行，当前显示部署配置中的资源上限。")}</p>
    {resourceError && <p role="alert" className="error-message"><SafetyMessage message={resourceError} /></p>}
  </section>;
  return <section className="environment-versions resource-settings" aria-label={tr("计算资源")}>
    {/* 当前运行 first and always: the same four tiles stopped
        or running, the limits it starts with. */}
    {/* Stopped, the limits are what it starts with next: the saved ones. */}
    <div className="resource-runtime">
      <div className="resource-runtime-heading"><h5>{tr("当前运行")}</h5>{!data.running && <small>{tr("环境未运行")}</small>}</div>
      {/* Four tiles instead of eight rows: what is used, of what,
          and the limit this start runs with. CPU first, as in the form. */}
      <div className="resource-tiles">
        <ResourceTile name="CPU" limit={tr("上限 {0}", tr("{0} 个逻辑核心", data.running ? data.configured_cpus : data.cpus))}
          value={fresh && Number.isFinite(observation.cpu_percent) ? `${observation.cpu_percent.toFixed(0)}%` : null}
          ratio={fresh && Number.isFinite(observation.cpu_percent) ? observation.cpu_percent / 100 : null} bar waiting={data.running && !fresh} />
        <ResourceTile name={tr("内存")} limit={tr("上限 {0}", gib(data.running ? data.configured_memory_bytes : data.memory_gib * 1073741824))}
          value={fresh && guest ? `${gib(guest.total_bytes - guest.available_bytes)} / ${gib(guest.total_bytes)}` : null}
          ratio={fresh && guest ? (guest.total_bytes - guest.available_bytes) / guest.total_bytes : null} bar waiting={data.running && !fresh} />
        {(data.configured_disk_bytes > 0 || data.disk_gib > 0) && <ResourceTile name={tr("环境硬盘")} limit={tr("上限 {0}", gib(data.running || !data.disk_gib ? data.configured_disk_bytes : data.disk_gib * 1073741824))}
          value={disk ? `${gib(disk.used)} / ${gib(disk.total)}` : null}
          ratio={disk ? disk.used / disk.total : null} bar waiting={data.running && !fresh} />}
        <ResourceTile name={tr("本机占用")} value={data.host_disk_allocated_bytes > 0 ? gib(data.host_disk_allocated_bytes) : null} />
      </div>
      {fresh && guest?.oom_kills > 0 && <p className="field-help" role="status">{tr("本次环境启动后，系统因内存不足终止过") + " "}{guest.oom_kills}{" " + tr("个进程。请降低重任务的并行数量，或使用内存更多的主机。")}</p>}
      {fresh && observation?.preallocated && observation.pressure && <p className="field-help" role="status">{tr("环境内存紧张")}</p>}
      {fresh && !observation?.preallocated && (observation?.pressure || observation?.host_pressure) && <p className="field-help" role="status">{observation.host_pressure ? tr("主机内存紧张，暂缓扩大分配。") : tr("环境内存紧张，正在上限内增加可用内存。达到上限后请减少同时运行的任务。")}</p>}
    </div>
    {/* 恢复默认 sits on the heading: one row less. */}
    <div className="resource-heading">
      <h4>{tr("计算资源")}</h4>
      <button className="text-button" type="button" disabled={busy || (draft.automatic && !preallocate)} onClick={reset}>{tr("恢复默认")}</button>
    </div>
    <form className="resource-allocation" noValidate onSubmit={(event) => event.preventDefault()}>
      <fieldset disabled={busy} className="resource-fields">
        <legend className="sr-only">{tr("资源配置")}</legend>
        <label><span>{tr("CPU 上限")}</span>
          <span className="resource-input"><input aria-label={tr("CPU 逻辑核心数")} aria-describedby="resource-cpu-help" type="number" min={data.min_cpus || 1} max={data.max_cpus} step="1" aria-invalid={invalid("cpus")} value={draft.cpus} onChange={(e) => edit("cpus", e.target.value)} /><span aria-hidden="true">{tr("逻辑核心")}</span></span>
          <small id="resource-cpu-help">{tr("默认") + " "}{data.recommended_cpus}{" " + tr("个 · 可调") + " "}{data.min_cpus || 1}–{data.max_cpus}{" " + tr("个")}</small>
        </label>
        <label><span>{tr("内存上限")}</span>
          <span className="resource-input"><input aria-label={tr("内存上限（GiB）")} aria-describedby="resource-memory-help" type="number" min={minMemory} max={data.max_memory_gib} step="1" aria-invalid={invalid("memory_gib")} value={draft.memory_gib} onChange={(e) => edit("memory_gib", e.target.value)} /><span aria-hidden="true">GiB</span></span>
          <small id="resource-memory-help">{tr("默认") + " "}{gib(data.recommended_memory_bytes)}{" " + tr("· 可调") + " "}{minMemory}–{data.max_memory_gib} GiB</small>
        </label>
        <label><span>{tr("硬盘上限")}</span>
          <span className="resource-input"><input aria-label={tr("硬盘上限（GiB）")} aria-describedby="resource-disk-help" type="number" min={data.min_disk_gib || 16} max={data.max_disk_gib || 256} step="1" aria-invalid={invalid("disk_gib")} value={draft.disk_gib ?? ""} onChange={(e) => edit("disk_gib", e.target.value)} /><span aria-hidden="true">GiB</span></span>
          <small id="resource-disk-help">{tr("默认") + " "}{gib(data.recommended_disk_bytes || 24 * 1073741824)}{" " + tr("· 可调") + " "}{data.min_disk_gib || 16}–{data.max_disk_gib || 256} GiB</small>
        </label>
      </fieldset>
      {data.preallocate_available && <label className="toggle-row resource-preallocate">
        <span>{tr("启动时分配全部内存")}</span>
        <input type="checkbox" role="switch" checked={preallocate} disabled={busy}
          onChange={(e) => switchPreallocate(e.target.checked)} />
      </label>}
      {!data.running && data.disk_change_pending && !dirty && (
        <div className="resource-actions">
          <button className="text-button" type="button" disabled={busy || !["start", "network"].includes(startWay)}
            onClick={startWay === "start" ? apply : () => onStartRoute?.(startWay)}>
            {shrinkingDisk ? tr("立即应用并缩小硬盘") : tr("立即应用并启动环境")}
          </button>
        </div>
      )}
    </form>
    {(resourceError || observation?.error) && <p role="alert" className="error-message"><SafetyMessage message={resourceError || observation.error} /></p>}
  </section>;
}
