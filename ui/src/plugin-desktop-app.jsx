import React, { useEffect, useRef, useState } from "react";
import { Download, Monitor, Trash2 } from "lucide-react";
import { api, nativeAvailable } from "./api";
import { DesktopNameLabel, DesktopPane } from "./account-desktops";
import { BrowserDownloads } from "./browser-downloads";
import { BrowserUploads } from "./browser-uploads";
import { ProjectDialog } from "./project-dialog";
import { SafetyMessage } from "./safety-message";
import { useWindowVisibility } from "./window-visibility";
import { useTranslation } from "./interface-language.mjs";
import { localizeBackendMessage } from "./backend-message.mjs";
import { FailureCard } from "./failure-card";
import { TOOL_CANCELED, appFlow } from "./failure-flows.mjs";
import { Veil } from "./environment-veil.jsx";
import { veilDetail } from "./environment-veil.mjs";
import { DesktopNotStarted } from "./remote-screen.jsx";
import { canDesktopAction } from "./action-availability.mjs";
import { appPageJob } from "./desktop-install-job.mjs";
import {
  APP_TOOL_FLOWS, afterJob, appConfirm, appToolLabels, appWait, desktopAppKey, desktopAppPath,
} from "./plugin-desktop-app-state.mjs";
import "./claude-desktop.css";

// The job whose failure the user closed, per application, for this window.
const closedFailures = new Map();

// PluginDesktopApp is a vendor's application that a plugin installs in the
// environment from the vendor's own source and shows in a display of its
// own, as the Claude Desktop page does Claude Desktop: 下载并安装, then
// 未启动 with 打开, 更新应用 and 卸载, then its screen. Opening the page starts
// nothing; 打开 alone does.
export function PluginDesktopApp({
  plugin,
  app,
  status,
  uploads = [],
  downloads = [],
  visible = true,
  keyboard,
  systemClipboard = true,
  onStatus,
  onFallback,
  onConfirm,
  onProjectOpened,
  onTool,
  offline = false,
  availability,
}) {
  const tr = useTranslation();
  const title = app.title || app.id;
  const path = desktopAppPath(plugin, app.id);
  const key = desktopAppKey(plugin, app.id);
  const windowVisible = useWindowVisibility();
  const screenVisible = visible && windowVisible;
  const [state, setState] = useState(null);
  const [statusError, setStatusError] = useState("");
  const [error, setError] = useState("");
  const [failure, setFailure] = useState(null);
  const [submitting, setSubmitting] = useState(false);
  const [jobID, setJobID] = useState("");
  const [startSent, setStartSent] = useState(false);
  const [closedChooser, setClosedChooser] = useState("");
  const [closedFailure, setClosedFailureState] = useState(() => closedFailures.get(key) || "");
  const setClosedFailure = (id) => {
    closedFailures.set(key, id);
    setClosedFailureState(id);
  };
  const priorJob = useRef("");
  const settling = useRef("");
  const revision = useRef(0);
  const job = status.job;
  const ownJob = appPageJob(job, key);
  const busy = submitting || Boolean(job?.running) || Boolean(jobID);
  const held = busy || offline;
  const canRun = !held && canDesktopAction(availability);
  const jobFailed = !jobID && !error && ownJob && !job.running && Boolean(job.error) && !job.canceled && job.id !== closedFailure;
  const shownError = error || (jobFailed ? job.error : "");
  const shownFailure = error ? failure : jobFailed ? job.failure || null : null;
  const wait = appWait(job, key);
  const waitTitle = wait ? tr(wait, title) : !state && !statusError && status.vm_running ? title : "";
  const environmentUp = Boolean(status.vm_running && status.ready);
  const running = Boolean(state?.running && environmentUp);
  const notStarted = Boolean(state?.installed && !state.running && environmentUp && !waitTitle);
  const opening = startSent && (submitting || Boolean(jobID));
  const instance = state?.id || "";
  const ownUploads = instance ? uploads.filter((item) => item.desktop === instance) : [];
  const directoryRequest = ownUploads.find((item) => item.directory && item.id !== closedChooser);

  const refresh = async (valid = () => true) => {
    const asked = revision.current;
    try {
      const value = await api(path + "/status");
      if (!valid() || asked !== revision.current) return null;
      setState(value);
      setStatusError("");
      return value;
    } catch (e) {
      if (valid() && asked === revision.current) setStatusError(e.message);
      return null;
    }
  };
  const run = async (action, anchor = null) => {
    const question = action === "start" ? null : appConfirm(action, title, Boolean(state?.running));
    if (question && onConfirm && !(await onConfirm({ ...question, anchor }))) return;
    revision.current++;
    setSubmitting(true);
    setStartSent(action === "start");
    settling.current = "";
    setError("");
    setFailure(null);
    priorJob.current = status.job?.id || "";
    try {
      const accepted = await api(`${path}/${action}`, {});
      setJobID(accepted.id);
    } catch (e) {
      setError(e.message);
      setFailure(e.failure || null);
    } finally {
      setSubmitting(false);
    }
  };
  // The failure card's tools: each ends with the application open (the
  // restart and settings tools belong to the workbench, onTool).
  const appTool = async (name) => {
    const flow = APP_TOOL_FLOWS[name];
    if (!flow) return onTool?.(name);
    const question = name === "install-app" ? appConfirm("install", title)
      : name === "update-app" ? appConfirm("update", title, Boolean(state?.running)) : null;
    if (question && onConfirm && !(await onConfirm(question))) return TOOL_CANCELED;
    setError("");
    setFailure(null);
    try {
      await appFlow(api, path, ...flow);
    } finally {
      await refresh();
    }
  };

  // Another application, or the environment going down: read afresh.
  useEffect(() => {
    revision.current++;
    setState(null);
    setStatusError("");
    setError("");
    setFailure(null);
    setJobID("");
    setClosedFailureState(closedFailures.get(key) || "");
  }, [key, environmentUp]);
  useEffect(() => {
    if (!screenVisible || !environmentUp || job?.running) return;
    let disposed = false, timer;
    const poll = async () => {
      await refresh(() => !disposed);
      if (!disposed) timer = setTimeout(poll, 5000);
    };
    poll();
    return () => { disposed = true; clearTimeout(timer); };
  }, [screenVisible, environmentUp, job?.running, path]);
  // The status shows no job while ours is awaited: read it afresh; with still
  // none there ours is gone and the buttons come back.
  useEffect(() => {
    if (!jobID || status.job?.id) return;
    let live = true;
    api("/status").then((current) => {
      if (!live || current?.job?.id) return;
      setJobID("");
      refresh();
    }).catch(() => {});
    return () => { live = false; };
  }, [status.job, jobID]);
  useEffect(() => {
    if (!jobID || !status.job?.id) return;
    if (status.job.id !== jobID) {
      if (status.job.id !== priorJob.current) {
        setJobID("");
        refresh();
      }
      return;
    }
    if (status.job.running) return;
    if (status.job.error) {
      setJobID("");
      setError(status.job.error);
      setFailure(status.job.failure || null);
      return;
    }
    if (afterJob(status.job) === "start") {
      setJobID("");
      run("start");
      return;
    }
    const done = status.job.id;
    if (settling.current === done) return;
    settling.current = done;
    revision.current++;
    refresh().finally(() => setJobID((current) => current === done ? "" : current));
  }, [status.job, jobID]);

  const closeFailure = () => { setError(""); setFailure(null); setClosedFailure(status.job?.id || ""); };
  const banner = !shownFailure && (shownError || statusError || state?.failed)
    ? shownError || statusError || (state?.failure_reason === "oom-kill"
      ? tr("环境内存不足，{0} 已被系统关闭。请在设置中检查计算资源后重新打开。", title)
      : tr("{0} 未能启动，可重试打开或更新应用。", title))
    : "";
  const appActions = <>
    <button type="button" className="quiet-button" disabled={!canRun} onClick={(event) => run("update", event.currentTarget)}>
      <Download size={15} aria-hidden="true" />{tr("更新应用")}
    </button>
    <button type="button" className="quiet-button" disabled={!canRun} onClick={(event) => run("remove", event.currentTarget)}>
      <Trash2 size={15} aria-hidden="true" />{tr("卸载")}
    </button>
  </>;
  return (
    <section className="claude-desktop-view plugin-desktop-app" aria-label={title}>
      {!nativeAvailable() && <BrowserUploads requests={ownUploads} onStatus={onStatus} />}
      {directoryRequest && <ProjectDialog
        key={directoryRequest.id}
        status={status}
        activate={false}
        onClose={() => {
          setClosedChooser(directoryRequest.id);
          void api("/input/files/cancel", { target: "desktop", id: directoryRequest.id, desktop: instance }).catch((e) => onStatus?.(e.message, "error"));
        }}
        onOpened={async (workspace) => {
          await api("/input/files/directory", { target: "desktop", id: directoryRequest.id, desktop: instance, multiple: !!directoryRequest.multiple, workspace });
          setClosedChooser(directoryRequest.id);
          await onProjectOpened?.(workspace);
        }}
      />}
      {shownError && shownFailure && <div className="desktop-failure">
        <FailureCard compact failure={shownFailure} labels={appToolLabels(title)} onTool={appTool} busy={held} onClose={closeFailure} />
      </div>}
      {banner && (
        <div className="connection-banner" role="alert">
          <SafetyMessage message={banner} />
          {shownError && <button onClick={closeFailure}>{tr("关闭")}</button>}
        </div>
      )}
      <div className="desktop-screen">
        {waitTitle && <Veil waiting title={waitTitle}
          detail={wait ? veilDetail(waitTitle, localizeBackendMessage(job.message, tr)) : ""} />}
        {running ? (
          <div className="account-desktop-panes">
            <DesktopPane
              account={{ id: instance, running: true }}
              path={path}
              name={title}
              inputLabel={tr("{0} 输入", title)}
              closeLabel="关闭应用"
              heading={(close) => <DesktopNameLabel name={title} close={close} />}
              downloadActions={<BrowserDownloads desktop={instance} always label="下载" prompt="desktop" ready={environmentUp}
                downloads={downloads.filter((item) => item.desktop === instance)} onStatus={onStatus} />}
              visible={visible && !(job?.running && ownJob && job.kind === "desktop-app-update")}
              windowVisible={windowVisible}
              focused
              onFocus={() => {}}
              keyboard={keyboard}
              systemClipboard={systemClipboard}
              onStatus={onStatus}
              onFallback={onFallback}
              onControl={() => {}}
              busy={!canRun}
              close={(anchor) => run("stop", anchor)}
            />
          </div>
        ) : notStarted ? (
          <DesktopNotStarted name={title} opening={opening} disabled={!canRun} onOpen={() => run("start")}
            control={appActions} />
        ) : !state?.installed && !waitTitle && (
          <div className="desktop-empty">
            <Monitor size={36} />
            <h2>{title}</h2>
            <div className="desktop-actions">
              {state ? (
                <button className="primary" disabled={!canRun} onClick={(event) => run("install", event.currentTarget)}>
                  <Download size={16} />{tr("下载并安装")}
                </button>
              ) : (
                <button className="quiet-button" disabled={held || !environmentUp} onClick={() => refresh()}>
                  {tr("重新读取状态")}
                </button>
              )}
            </div>
          </div>
        )}
      </div>
    </section>
  );
}
