import React, { useEffect, useRef, useState } from "react";
import { api } from "./api";
import { ChevronRight, LoaderCircle } from "lucide-react";
import { CLAUDE_DESKTOP_UPDATE_CONFIRM } from "./account-desktop-state.mjs";
import { SafetyMessage } from "./safety-message";
import { useTranslation } from "./interface-language.mjs";
import { isRemoteClient } from "./client-context.mjs";
import { toolRowsFrom } from "./environment-tool-versions.mjs";
import { keepReading, lastReading } from "./last-reading.mjs";
import { canDesktopAction } from "./action-availability.mjs";
import { DesktopJobProgress, JobStepList, useWatchedJob } from "./job-steps.jsx";
import { ABOUT_JOBS } from "./job-steps.mjs";
import { Fold } from "./fold";
import { useHeightMotion } from "./list-motion.mjs";
import { ENVIRONMENT_TOOLS_CONFIRM } from "./failure-flows.mjs";

// 设置 › 关于 › 环境组件: the environment's components, its tools and
// Claude Desktop, each with its own update. A tool shows 可更新 only where
// its managed version is a version number; the rest show what they follow.
// Reading is silent (no 刷新版本, no 正在读取…): it happens on
// opening, as the environment starts or stops, and after a job ends
// (versions_revision); the controller keeps its last reading and reads the
// environment again only then (environment_versions.go). With no
// live answer the last one shows, and only an update's own failure is said.
// availability: the workbench's state (action-availability.mjs), for the
// Claude Desktop's 更新, which asks the Desktop page's rule.
// An update shows its progress under the row that started it:
// the button turns to 正在更新…, the steps or Desktop's bar follow; after it
// ends the result stays while the page is open (job-steps.jsx).
// The readings a running environment really answered (componentVersions.Status).
const KEPT_STATUSES = new Set(["current", "update_required", "recovery_required"]);
export function EnvironmentVersions({ status, onConfirm, availability = { job: status?.job, running: Boolean(status?.vm_running) } }) {
  const tr = useTranslation();
  const [data, setData] = useState(null), [desktop, setDesktop] = useState(null), [readFailed, setReadFailed] = useState(false), [error, setError] = useState(""), [starting, setStarting] = useState(false), [showAll, setShowAll] = useState(false);
  // A Desktop read that failed is undefined, not "not installed" (null).
  const readDesktop = () => status.vm_running ? api("/claude-desktop").catch(() => undefined) : Promise.resolve(null);
  const read = () => Promise.all([api("/environment/versions"), readDesktop()]).then(([versions, desktopState]) => {
    const installed = desktopState === undefined ? undefined : desktopState?.installed ? desktopState : null;
    // Only what a running environment answered is worth keeping: a reading
    // the guest did not answer comes back 200 with status "unknown" and empty
    // versions (environment_versions.go), and the backend does not keep it
    // either (contract audit 12-14). A failed Desktop read keeps the last one.
    if (status.vm_running && KEPT_STATUSES.has(versions?.components?.status))
      keepReading("environment-versions", { versions, desktop: installed === undefined ? lastReading("environment-versions")?.desktop ?? null : installed });
    return [versions, installed ?? null];
  });
  const refresh = async () => {
    try { const [versions, installed] = await read(); setData(versions); setDesktop(installed); setReadFailed(false); }
    catch { setReadFailed(true); }
  };
  useEffect(() => {
    let live = true;
    read()
      .then(([versions, installed]) => { if (live) { setData(versions); setDesktop(installed); setReadFailed(false); } })
      .catch(() => { if (live) setReadFailed(true); });
    return () => { live = false; };
    // A remote host on an older controller sends no versions_revision: there
    // the end of a job reads again, as before (contract audit 12-14).
  }, [status.vm_running, status.versions_revision ?? Boolean(status.job?.running)]);
  const busy = Boolean(status.job?.running) || starting;
  const watched = useWatchedJob(status.job, ABOUT_JOBS);
  const stepsOf = (kind) => watched?.kind === kind && watched.steps?.length ? watched : null;
  const toolsJob = stepsOf("environment-tools");
  const componentsJob = stepsOf("environment-update");
  const desktopJob = watched?.kind?.startsWith("claude-desktop-") ? watched : null;
  const updating = (label, job) => job?.running ? <><LoaderCircle size={14} className="spin" aria-hidden="true" />{tr("正在更新…")}</> : tr(label);
  const running = Boolean(status.vm_running);
  const update = async (tools) => {
    if (!(await onConfirm(tools ? ENVIRONMENT_TOOLS_CONFIRM : {
      ...ENVIRONMENT_TOOLS_CONFIRM,
      title: "更新环境组件？",
      confirm: "更新组件",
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
      // With a Desktop running, the update stops it and opens it again (an
      // exclusive job); with none, it is the install (管理's 修复 runs it too),
      // an install beside which the workbench goes on (audit C3).
      let job = await api(wasRunning ? "/claude-desktop/update" : "/claude-desktop/install", {});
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
  // live: what shows is the running environment's own answer; otherwise the
  // last one kept, as it was.
  const live = running && !readFailed && Boolean(data) && data.components?.status !== "stopped";
  const kept = lastReading("environment-versions");
  const shown = live ? data : kept?.versions || data;
  const shownDesktop = live ? desktop : kept?.desktop || desktop;
  const componentLabels = { current: "已同步", update_required: "需要更新", unknown: "暂时无法确认" };
  const stateLabel = !running ? tr("环境未运行")
    : live ? tr(componentLabels[data.components?.status] || "暂时无法确认")
      : readFailed ? tr("暂时无法确认") : "";
  // A kept reading shows as it was read, 最新 and → included.
  const rows = toolRowsFrom(shown?.tools, live || (Boolean(kept) && shown === kept.versions));
  const outdated = rows.filter((row) => row.outdated);
  const others = rows.filter((row) => !row.outdated);
  const toolList = useRef(null);
  useHeightMotion(toolList, showAll);
  const failure = error || (live && data?.error);
  // Three plain columns: name, installed version, where it goes. Only an
  // update is colored; the rest say 最新 or what they follow.
  const target = (row) => row.outdated ? <span className="about-tool-target about-tool-target--update">{"→ " + row.required}</span>
    : row.comparable ? <span className="about-tool-target">{tr("最新")}</span>
      : row.required ? <span className="about-tool-target">{tr(row.required)}</span> : null;
  // One next step at a time: the tools wait for the components.
  const componentsFirst = live && Boolean(data.components?.update_required);
  const toolRow = (row) => <div className="about-tool-row" key={row.key} role="row">
    <span role="cell">{tr(row.name)}</span>
    <span role="cell" className="about-tool-version" title={row.raw}>{row.current || "—"}</span>
    <span role="cell">{target(row)}</span>
  </div>;
  return (
    <section className="settings-card about-environment" aria-label={tr("环境组件")}>
      {/* The state at the row's end. */}
      <div className="settings-row">
        <div className="about-tools-title"><strong>{tr("环境组件")}</strong></div>
        <small className="about-environment-state" role="status">{stateLabel}</small>
        {(componentsFirst || componentsJob?.running) && <div className="settings-row-control">
          <button className="primary" disabled={busy || !running} onClick={() => update(false)}>{updating("更新环境组件", componentsJob)}</button>
        </div>}
      </div>
      {componentsJob && <JobStepList job={componentsJob} />}
      {isRemoteClient() && shown?.controller?.version && <div className="settings-row">
        <div className="settings-row-copy"><strong>{tr("服务器")}</strong></div>
        <span className="about-tool-version">{shown.controller.version}</span>
      </div>}
      {rows.length > 0 && <>
        {/* 详情 › in place of the count, opening the rest. */}
        <div className="settings-row about-tools-head">
          <div className="about-tools-title">
            <strong>{tr("环境工具")}</strong>
            {outdated.length > 0 && <small>{tr("{0} 项可更新", outdated.length)}</small>}
            {others.length > 0 && <button type="button" className="text-button about-tools-more" aria-expanded={showAll} onClick={() => setShowAll(!showAll)}>
              {tr("详情")}
              <ChevronRight size={14} aria-hidden="true" className={showAll ? "rotated" : undefined} />
            </button>}
          </div>
          {!componentsFirst && <div className="settings-row-control">
            <button disabled={busy || !live || !data?.tools_update_allowed} onClick={() => update(true)}>{updating("更新环境工具", toolsJob)}</button>
          </div>}
        </div>
        {toolsJob && <JobStepList job={toolsJob} />}
        <Fold open={outdated.length > 0 || showAll}><div ref={toolList} className="about-tools" role="table" aria-label={tr("环境工具")}>
          {outdated.map(toolRow)}
          {showAll && others.map(toolRow)}
        </div></Fold>
      </>}
      {shownDesktop?.installed && <div className="settings-row about-desktop">
        <div className="about-tools-title">
          <strong>Claude Desktop</strong>
          <small><span className="about-tool-version">{shownDesktop.version ? `v${shownDesktop.version}` : "—"}</span>{" · "}{tr("官方软件源")}</small>
        </div>
        <div className="settings-row-control">
          <button aria-label={desktopJob?.running ? undefined : tr("更新 Claude Desktop")} disabled={starting || !canDesktopAction(availability)} onClick={updateDesktop}>{updating("更新", desktopJob)}</button>
        </div>
      </div>}
      {shownDesktop?.installed && desktopJob && <DesktopJobProgress job={desktopJob} />}
      {failure && <p role="alert" className="error-message about-environment-error"><SafetyMessage message={failure} /></p>}
    </section>
  );
}
