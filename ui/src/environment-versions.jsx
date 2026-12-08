import React, { useEffect, useState } from "react";
import { api } from "./api";
import { ChevronRight, RefreshCw } from "lucide-react";
import { CLAUDE_DESKTOP_UPDATE_CONFIRM } from "./account-desktop-state.mjs";
import { SafetyMessage } from "./safety-message";
import { useTranslation } from "./interface-language.mjs";
import { isRemoteClient } from "./client-context.mjs";
import { toolRowsFrom } from "./environment-tool-versions.mjs";

// 设置 › 关于 › 环境组件: the environment's components, its tools and
// Claude Desktop, each with its own update. A tool shows 可更新 only where
// its managed version is a version number; the rest show what they follow.
export function EnvironmentVersions({ status, onConfirm }) {
  const tr = useTranslation();
  const [data, setData] = useState(null), [desktop, setDesktop] = useState(null), [error, setError] = useState(""), [loading, setLoading] = useState(false), [starting, setStarting] = useState(false), [showAll, setShowAll] = useState(false);
  const readDesktop = () => status.vm_running ? api("/claude-desktop").catch(() => null) : Promise.resolve(null);
  const refresh = async () => {
    setLoading(true);
    try {
      const [versions, desktopState] = await Promise.all([api("/environment/versions"), readDesktop()]);
      setData(versions);
      setDesktop(desktopState?.installed ? desktopState : null);
      setError("");
    } catch (e) { setError(e.message); }
    finally { setLoading(false); }
  };
  useEffect(() => {
    let live = true;
    setLoading(true);
    Promise.all([api("/environment/versions"), readDesktop()])
      .then(([next, desktopState]) => {
        if (!live) return;
        setData(next);
        setDesktop(desktopState?.installed ? desktopState : null);
        setError("");
      })
      .catch((e) => { if (live) setError(e.message); })
      .finally(() => { if (live) setLoading(false); });
    return () => { live = false; };
  }, [status.vm_running, status.job?.running]);
  const busy = Boolean(status.job?.running) || starting;
  const running = Boolean(status.vm_running);
  const update = async (tools) => {
    if (!(await onConfirm({
      title: tools ? "更新环境工具？" : "更新环境组件？",
      body: "请先保存浏览器和编辑器中的内容。浏览器、编辑器会短暂重启，编辑器内的终端可能结束；工作台终端、项目文件和登录状态会保留。",
      confirm: tools ? "更新工具" : "更新组件",
    }))) return;
    setStarting(true); setError("");
    try { await api(tools ? "/environment/tools" : "/environment/update", {}); }
    catch (e) { setError(e.message); }
    finally { setStarting(false); }
  };
  const updateDesktop = async () => {
    const wasRunning = Boolean(desktop?.any_running ?? desktop?.running);
    if (wasRunning && !(await onConfirm(CLAUDE_DESKTOP_UPDATE_CONFIRM))) return;
    setStarting(true); setError("");
    try {
      let job = await api("/claude-desktop/update", {});
      while (job?.running) {
        await new Promise((resolve) => setTimeout(resolve, 500));
        job = await api("/agent/jobs/" + job.id);
      }
      if (job?.error || job?.canceled) throw new Error(job.error || tr("操作已取消"));
      await refresh();
    } catch (e) {
      setError(e.message);
      const latest = await readDesktop();
      setDesktop(latest?.installed ? latest : null);
    } finally {
      setStarting(false);
    }
  };
  const componentLabels = { current: "已同步", update_required: "需要更新", stopped: "需要环境运行", unknown: "暂时无法确认" };
  const componentState = data?.components?.status;
  const stateLabel = componentLabels[componentState] ? tr(componentLabels[componentState]) : loading ? tr("正在读取…") : tr("暂时无法确认");
  const rows = toolRowsFrom(data?.tools, running);
  const outdated = rows.filter((row) => row.outdated);
  const others = rows.filter((row) => !row.outdated);
  const failure = error || data?.error;
  // Three plain columns: name, installed version, where it goes. Only an
  // update is colored; the rest say 最新 or what they follow.
  const target = (row) => row.outdated ? <span className="about-tool-target about-tool-target--update">{"→ " + row.required}</span>
    : row.comparable ? <span className="about-tool-target">{tr("最新")}</span>
      : row.required ? <span className="about-tool-target">{tr(row.required)}</span> : null;
  // One next step at a time: the tools wait for the components.
  const componentsFirst = Boolean(data?.components?.update_required);
  const toolRow = (row) => <div className="about-tool-row" key={row.key} role="row">
    <span role="cell">{tr(row.name)}</span>
    <span role="cell" className="about-tool-version" title={row.raw}>{row.current || "—"}</span>
    <span role="cell">{target(row)}</span>
  </div>;
  return (
    <section className="settings-card about-environment" aria-label={tr("环境组件")}>
      <div className="settings-row">
        <div className="about-tools-title">
          <strong>{tr("环境组件")}</strong>
          <small role="status">{stateLabel}</small>
        </div>
        {data?.components?.update_required && <div className="settings-row-control">
          <button className="primary" disabled={busy || !running} onClick={() => update(false)}>{tr("更新环境组件")}</button>
        </div>}
      </div>
      {isRemoteClient() && data?.controller?.version && <div className="settings-row">
        <div className="settings-row-copy"><strong>{tr("服务器")}</strong></div>
        <span className="about-tool-version">{data.controller.version}</span>
      </div>}
      {rows.length > 0 && <>
        <div className="settings-row about-tools-head">
          <div className="about-tools-title">
            <strong>{tr("环境工具")}</strong>
            <small>{outdated.length ? tr("{0} 项可更新", outdated.length) : tr("{0} 项", rows.length)}</small>
          </div>
          {!componentsFirst && <div className="settings-row-control">
            <button disabled={busy || !data?.tools_update_allowed} onClick={() => update(true)}>{tr("更新环境工具")}</button>
          </div>}
        </div>
        <div className="about-tools" role="table" aria-label={tr("环境工具")}>
          {outdated.map(toolRow)}
          {others.length > 0 && <>
            <button type="button" className="text-button about-tools-more" aria-expanded={showAll} onClick={() => setShowAll(!showAll)}>
              {outdated.length ? tr("其余 {0} 项", others.length) : tr("全部 {0} 项", others.length)}
              <ChevronRight size={14} aria-hidden="true" className={showAll ? "rotated" : undefined} />
            </button>
            {showAll && others.map(toolRow)}
          </>}
        </div>
      </>}
      {desktop?.installed && <div className="settings-row about-desktop">
        <div className="about-tools-title">
          <strong>Claude Desktop</strong>
          <small><span className="about-tool-version">{desktop.version ? `v${desktop.version}` : "—"}</span>{" · "}{tr("官方软件源")}</small>
        </div>
        <div className="settings-row-control">
          <button aria-label={tr("更新 Claude Desktop")} disabled={busy || !running} onClick={updateDesktop}>{tr("更新")}</button>
        </div>
      </div>}
      {failure && <p role="alert" className="error-message about-environment-error"><SafetyMessage message={failure} /></p>}
      <div className="about-environment-foot">
        {/* A fixed label keeps the button in place while reading. */}
        <button type="button" className="text-button" disabled={loading || busy} aria-busy={loading} onClick={refresh}>
          <RefreshCw size={13} className={loading ? "spin" : undefined} aria-hidden="true" />{tr("刷新版本")}
        </button>
      </div>
    </section>
  );
}
