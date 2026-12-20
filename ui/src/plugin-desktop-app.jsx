import React, { useCallback, useEffect, useRef, useState } from "react";
import { DatabaseZap, Download, RefreshCw, Settings2 } from "lucide-react";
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
import { appInstallProgress, veilDetail } from "./environment-veil.mjs";
import { DesktopNotStarted } from "./remote-screen.jsx";
import { canAppSession, canDesktopAction } from "./action-availability.mjs";
import { appPageJob, appSessionAllowed } from "./desktop-install-job.mjs";
import {
  APP_TOOL_FLOWS, afterJob, appConfirm, appDataChecks, appDataSize, appFailureCause, appHasData, appOpFailure, appPollInterval, appToolLabels, appWait,
  desktopAppKey, desktopAppPath,
} from "./plugin-desktop-app-state.mjs";
import { iconAccent } from "./icon-accent.mjs";
import { AppDataMenu } from "./app-data-menu";
import { AppManageMenu, UpdateBadge } from "./app-manage-menu";
import "./claude-desktop.css";

// The job or opening whose failure the user closed, per application, for this
// window.
const closedFailures = new Map();

// PluginDesktopApp is a vendor's application that a plugin installs in the
// environment from the vendor's own source and shows in a display of its
// own, as the Claude Desktop page does Claude Desktop: 下载并安装, then
// 未启动 with 打开 and 管理 (修复, 检查更新 or 更新, 数据管理, 卸载; 有新版本
// under the title while the vendor offers a newer release), then its screen. Opening the page starts
// nothing; 打开 alone does. Install, update and remove are jobs; opening and
// closing are no jobs (desktop_app_ops.go): the page follows them, and their
// failure, through the application's status. icon: the plugin's picture,
// on every veil of the page in place of the crab.
export function PluginDesktopApp({
  plugin,
  app,
  icon = "",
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
  // onControl(control): the display's edit and paste controls, null once it
  // is gone.
  onControl,
  // onRunning(key, running): the application's state as this page reads it,
  // for its entry in the sidebar.
  onRunning,
  // closing: a close sent from the sidebar is under way.
  closing: closingElsewhere = false,
  offline = false,
  availability,
}) {
  const tr = useTranslation();
  const title = app.title || app.id;
  const path = desktopAppPath(plugin, app.id);
  const key = desktopAppKey(plugin, app.id);
  const windowVisible = useWindowVisibility();
  const screenVisible = visible && windowVisible;
  // DesktopPane reports (id, control), and null when it unmounts.
  const handleDesktopControl = useCallback((_id, control) => onControl?.(control), [onControl]);
  const [state, setState] = useState(null);
  const [statusError, setStatusError] = useState("");
  const [error, setError] = useState("");
  const [failure, setFailure] = useState(null);
  const [submitting, setSubmitting] = useState(false);
  const [jobID, setJobID] = useState("");
  const [startSent, setStartSent] = useState(false);
  // A close sent ("sent") and then seen in the status ("seen"), until it ends.
  const [stopSent, setStopSent] = useState("");
  // What of the application's data the environment keeps (desktop_apps.go
  // dataPaths), read while it is not running; null until read.
  const [dataSizes, setDataSizes] = useState(null);
  // The 数据管理 popup's button, while it is open.
  const [dataMenu, setDataMenu] = useState(null);
  // The 管理 popup's button, while it is open.
  const [manageMenu, setManageMenu] = useState(null);
  // The update check's last answer (desktop_app_update.go), read while the
  // application is installed and closed; checkingNow while 检查更新 runs,
  // checkedNow once it answered here.
  const [updateInfo, setUpdateInfo] = useState(null);
  const [checkingNow, setCheckingNow] = useState(false);
  const [checkedNow, setCheckedNow] = useState(false);
  const [pollRevision, setPollRevision] = useState(0);
  const [closedChooser, setClosedChooser] = useState("");
  const [accent, setAccent] = useState("");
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
  const sessionBusy = Boolean(state?.busy);
  const busy = submitting || Boolean(job?.running) || Boolean(jobID) || sessionBusy;
  const held = busy || offline;
  const canRun = !held && canDesktopAction(availability);
  const canSession = !submitting && !jobID && !sessionBusy && !offline && canAppSession(availability, key);
  const jobFailed = !jobID && !error && ownJob && !job.running && Boolean(job.error) && !job.canceled && job.id !== closedFailure;
  const opFailure = !error && !jobFailed ? appOpFailure(state, closedFailure) : null;
  const shownError = error || (jobFailed ? job.error : opFailure?.error || "");
  const shownFailure = error ? failure : jobFailed ? job.failure || null : opFailure?.failure || null;
  const closing = closingElsewhere || Boolean(stopSent) || Boolean(state?.busy && state.action === "stop");
  const wait = appWait(job, key, state, closing);
  const waitMessage = ownJob && job.running ? job.message : state?.message;
  // An install or update shows its bar, the step under the title.
  const installBar = appInstallProgress(job, key);
  const waitTitle = wait ? tr(wait, title) : !state && !statusError && status.vm_running ? title : "";
  const environmentUp = Boolean(status.vm_running && status.ready);
  const running = Boolean(state?.running && environmentUp);
  const notStarted = Boolean(state?.installed && !state.running && environmentUp && !waitTitle);
  const opening = startSent && (submitting || Boolean(jobID) || sessionBusy);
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
    // 卸载 and 清除数据 ask what of the data goes, with its sizes.
    const checks = action === "remove" || action === "clear" ? appDataChecks(dataSizes, { clearing: action === "clear" }) : null;
    const answer = question && onConfirm ? await onConfirm({ ...question, ...(checks ? { checks } : {}), anchor }) : true;
    if (!answer) return;
    const body = checks ? { data: Boolean(answer.checks?.data), records: Boolean(answer.checks?.records) } : {};
    if (action === "clear" && !body.data && !body.records) return;
    revision.current++;
    setSubmitting(true);
    setStartSent(action === "start");
    setStopSent(action === "stop" ? "sent" : "");
    settling.current = "";
    setError("");
    setFailure(null);
    priorJob.current = status.job?.id || "";
    try {
      const accepted = await api(`${path}/${action}`, body);
      if (accepted?.local) {
        // Opening or closing: followed through the status, read at once.
        setState((prev) => prev ? { ...prev, busy: true, action, op: accepted.id, message: accepted.message || "", error: "", failure: null } : prev);
        setPollRevision((n) => n + 1);
      } else setJobID(accepted.id);
    } catch (e) {
      setError(e.message);
      setFailure(e.failure || null);
      if (action === "stop") setStopSent("");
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

  useEffect(() => {
    if (state) onRunning?.(key, running);
  }, [key, Boolean(state), running]);
  const dataKey = `${environmentUp}:${state?.installed}:${state?.running}:${Boolean(job?.running && ownJob)}`;
  useEffect(() => {
    if (!environmentUp || !state || state.running || (job?.running && ownJob)) return undefined;
    let live = true;
    api(path + "/data").then((value) => { if (live) setDataSizes(value); }, () => { if (live) setDataSizes(null); });
    return () => { live = false; };
  }, [dataKey, path]);
  // The update's answer is read once the page shows the application closed,
  // and again while a check runs beside.
  const updateKey = `${notStarted}:${state?.version || ""}:${Boolean(job?.running && ownJob)}`;
  useEffect(() => {
    if (!notStarted || (job?.running && ownJob)) return undefined;
    let live = true, timer;
    const read = () => api(path + "/update").then((value) => {
      if (!live) return;
      setUpdateInfo(value);
      if (value?.checking) timer = setTimeout(read, 3000);
    }, () => {});
    read();
    return () => { live = false; clearTimeout(timer); };
  }, [updateKey, path]);
  const checkUpdate = async () => {
    setCheckingNow(true);
    try {
      setUpdateInfo(await api(path + "/check", {}));
      setCheckedNow(true);
    } catch (e) {
      onStatus?.(e.message, "error");
    } finally {
      setCheckingNow(false);
    }
  };
  useEffect(() => {
    if (!stopSent) return;
    if (state?.busy && state.action === "stop") {
      if (stopSent !== "seen") setStopSent("seen");
    } else if (stopSent === "seen" || !state?.running) setStopSent("");
  }, [stopSent, state]);
  // A close from the sidebar: once sent, the status says whether it runs.
  useEffect(() => {
    if (closingElsewhere) setStopSent("sent");
    else if (stopSent === "sent") {
      let live = true;
      void refresh().then((value) => {
        if (live && !(value?.busy && value.action === "stop")) setStopSent("");
      });
      return () => { live = false; };
    }
    return undefined;
  }, [closingElsewhere]);
  useEffect(() => {
    let live = true;
    setAccent("");
    iconAccent(icon).then((value) => { if (live) setAccent(value); });
    return () => { live = false; };
  }, [icon]);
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
  // Read while no job runs, or one the application opens and closes beside;
  // often while it opens or closes.
  const pollHeld = Boolean(job?.running) && (ownJob || !appSessionAllowed(job, key));
  useEffect(() => {
    if (!screenVisible || !environmentUp || pollHeld) return;
    let disposed = false, timer;
    const poll = async () => {
      const value = await refresh(() => !disposed);
      if (!disposed) timer = setTimeout(poll, appPollInterval(value));
    };
    poll();
    return () => { disposed = true; clearTimeout(timer); };
  }, [screenVisible, environmentUp, pollHeld, path, pollRevision]);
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

  const closeFailure = () => {
    setError("");
    setFailure(null);
    setClosedFailure(opFailure ? opFailure.op : status.job?.id || "");
  };
  // Why the application is not running: its last start failed. Shown in
  // the line under 未启动.
  const failedDetail = !state?.failed ? "" : state.failure_reason === "oom-kill"
    ? tr("因内存不足被关闭 · 环境内存 {0}", appDataSize((state.memory_mib || 0) * 1024 * 1024))
    : tr("未能启动 · {0}", appFailureCause(state, tr));
  const appActions = (
    <button type="button" className="quiet-button" disabled={held} aria-haspopup="menu" aria-expanded={Boolean(manageMenu)}
      onClick={(event) => { const anchor = event.currentTarget; setManageMenu((current) => current ? null : anchor); }}>
      <Settings2 size={15} aria-hidden="true" />{tr("管理")}
    </button>
  );
  const updateBadge = updateInfo?.update && updateInfo.latest ? <UpdateBadge latest={updateInfo.latest} disabled={!canRun}
    onUpdate={(anchor) => run("update", anchor)} /> : null;
  return (
    <section className="claude-desktop-view plugin-desktop-app" aria-label={title}
      style={accent ? { "--veil-accent": accent } : undefined}>
      {!nativeAvailable() && <BrowserUploads requests={ownUploads} onStatus={onStatus} />}
      {manageMenu && <AppManageMenu anchor={manageMenu} title={title} update={updateInfo} checking={checkingNow} checked={checkedNow}
        disabled={!canRun} onClose={() => setManageMenu(null)} onCheck={checkUpdate}
        onRepair={(anchor) => run("repair", anchor)} onUpdate={(anchor) => run("update", anchor)}
        onData={(anchor) => setDataMenu(anchor)} onRemove={(anchor) => run("remove", anchor)} />}
      {dataMenu && <AppDataMenu anchor={dataMenu} plugin={plugin} app={app} title={title} running={Boolean(state?.running)}
        onClose={() => { setDataMenu(null); setPollRevision((n) => n + 1); }} onConfirm={onConfirm} onNotify={onStatus} />}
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
      <div className="desktop-screen">
        {waitTitle && <Veil waiting title={waitTitle} icon={icon}
          detail={installBar ? tr(installBar.label) : wait ? veilDetail(waitTitle, localizeBackendMessage(waitMessage || "", tr)) : ""}
          progress={installBar} />}
        {/* Closing takes the screen away first, before its connection ends. */}
        {running && !closing ? (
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
              visible={visible && !(job?.running && ownJob && (job.kind === "desktop-app-update" || job.kind === "desktop-app-repair"))}
              windowVisible={windowVisible}
              focused
              keepsFullscreen={Boolean(state?.fullscreen)}
              icon={icon}
              // Closed from another window, or ended: its status says which.
              onDrop={() => setPollRevision((n) => n + 1)}
              onFocus={() => {}}
              keyboard={keyboard}
              systemClipboard={systemClipboard}
              onStatus={onStatus}
              onFallback={onFallback}
              onControl={handleDesktopControl}
              busy={!canSession}
              close={(anchor) => run("stop", anchor)}
            />
          </div>
        ) : notStarted ? (
          <DesktopNotStarted name={title} icon={icon} opening={opening} disabled={!canSession} onOpen={() => run("start")}
            control={appActions} note={updateBadge} detail={failedDetail} />
        ) : !state?.installed && !waitTitle && (
          // Not installed, or its status unread: the same veil as 未启动.
          <Veil title={state ? tr("{0} 未安装", title) : title} icon={icon}
            detail={!state && statusError ? localizeBackendMessage(statusError, tr) : ""}
            trouble={Boolean(!state && statusError)}
            action={state ? (
              <button type="button" className="primary" disabled={!canRun} onClick={(event) => run("install", event.currentTarget)}>
                <Download size={16} aria-hidden="true" />{tr("下载并安装")}
              </button>
            ) : (
              <button type="button" className="primary" disabled={held || !environmentUp} onClick={() => refresh()}>
                <RefreshCw size={16} aria-hidden="true" />{tr("重新读取状态")}
              </button>
            )}
            // Removed, its data may stay: 数据管理 under 下载并安装.
            control={state && appHasData(dataSizes) && <button type="button" className="quiet-button" disabled={!canRun}
              aria-expanded={Boolean(dataMenu)} onClick={(event) => { const anchor = event.currentTarget; setDataMenu((current) => current ? null : anchor); }}>
              <DatabaseZap size={15} aria-hidden="true" />{tr("数据管理")}
            </button>} />
        )}
        {/* A failure without a card of its own (FailureCard above): named
            over the screen until 关闭. */}
        {shownError && !shownFailure && <Veil key="failed" title={tr("操作失败")} icon={icon} trouble
          note={<SafetyMessage message={shownError} />}
          action={<button type="button" className="primary" onClick={closeFailure}>{tr("关闭")}</button>} />}
      </div>
    </section>
  );
}
