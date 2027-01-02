import React, { useCallback, useEffect, useRef, useState } from "react";
import { Download, RefreshCw, Settings2 } from "lucide-react";
import { api, nativeAvailable } from "./api";
import { DesktopNameLabel, DesktopPane } from "./account-desktops";
import { BrowserDownloads } from "./browser-downloads";
import { BrowserUploads } from "./browser-uploads";
import { ProjectDialog } from "./project-dialog";
import { useWindowVisibility } from "./window-visibility";
import { useTranslation } from "./interface-language.mjs";
import { localizeBackendMessage } from "./backend-message.mjs";
import { FailureCard } from "./failure-card";
import { TOOL_CANCELED, appFlow } from "./failure-flows.mjs";
import { Veil } from "./environment-veil.jsx";
import { appInstallProgress, veilDetail } from "./environment-veil.mjs";
import { DesktopNotStarted } from "./remote-screen.jsx";
import { AppPage, AppPageHeader } from "./app-page-header.jsx";
import { canAppSession, canDesktopAction } from "./action-availability.mjs";
import { appPageJob, appSessionAllowed } from "./desktop-install-job.mjs";
import {
  APP_TOOL_FLOWS, afterJob, appConfirm, appDataChecks, appHasData, appOpFailure, appPollInterval, appToolLabels, appWait,
  desktopAppKey, desktopAppPath,
} from "./plugin-desktop-app-state.mjs";
import { APP_PAGE_TOOLS, failurePlace, jobAction, requestFailure, runFailed, runFailure, runID, windowOpening } from "./app-page-failure.mjs";
import { closeFailures, closedFailure, useClosedFailures } from "./closed-failures.js";
import { iconAccent } from "./icon-accent.mjs";
import { AppDataMenu } from "./app-data-menu";
import { AppManageMenu, UpdateBadge } from "./app-manage-menu";
import { useStopInstall } from "./stop-install";
import "./claude-desktop.css";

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
  // onRunning(key, running, opening): the application's state as this page
  // reads it, for its entry in the sidebar.
  onRunning,
  // closing: a close sent from the sidebar is under way.
  closing: closingElsewhere = false,
  offline = false,
  availability,
  // header: of the page's header (app-page-header.jsx), what the workbench
  // knows: 展开侧栏, the page, whether the application runs and onAway.
  header = {},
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
  // What the failed request or job was to do (app-page-failure.mjs).
  const [failedAction, setFailedAction] = useState("start");
  const [submitting, setSubmitting] = useState(false);
  const [jobID, setJobID] = useState("");
  // The action the page sent last, and the one a failure's tool is at: the
  // page waits under its name at once, until the status shows it.
  const [sent, setSent] = useState("");
  const [flow, setFlow] = useState("");
  // The job of a failed flow, which the status may still show running.
  const [endedJob, setEndedJob] = useState("");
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
  const closed = closedFailure(useClosedFailures(), key);
  const priorJob = useRef("");
  const settling = useRef("");
  const revision = useRef(0);
  const job = status.job;
  const ownJob = appPageJob(job, key);
  const sessionBusy = Boolean(state?.busy);
  const busy = submitting || Boolean(job?.running) || Boolean(jobID) || Boolean(flow) || sessionBusy;
  const held = busy || offline;
  const canRun = !held && canDesktopAction(availability);
  const canSession = !submitting && !jobID && !flow && !sessionBusy && !offline && canAppSession(availability, key);
  const jobFailed = !jobID && !flow && !error && ownJob && !job.running && Boolean(job.error) && !job.canceled && job.id !== closed.job;
  const opFailure = !error && !flow && !jobFailed ? appOpFailure(state, closed.op) : null;
  const closing = closingElsewhere || Boolean(stopSent) || Boolean(state?.busy && state.action === "stop" || state?.ending);
  const shownJob = job?.running && job.id === endedJob ? null : job;
  const wait = appWait(shownJob, key, state, closing, submitting || jobID ? sent : flow);
  const waitMessage = ownJob && shownJob?.running ? job.message : state?.message;
  // An install or update shows its bar, the step under the title.
  const installBar = appInstallProgress(shownJob, key);
  const reading = !state && !statusError && Boolean(status.vm_running);
  const stopInstall = useStopInstall({
    job, installing: Boolean(ownJob && job.running && job.kind === "desktop-app-install"),
    cancel: (id) => { closeFailure(); return api(path + "/cancel", { id }); }, onFail: (e, action) => fail(e, action),
  });
  const waitTitle = stopInstall.stopping ? tr("正在停止安装") : wait ? tr(wait, title) : reading ? title : "";
  const environmentUp = Boolean(status.vm_running && status.ready);
  const running = Boolean(state?.running && environmentUp);
  const notStarted = Boolean(state?.installed && !state.running && environmentUp && !waitTitle);
  // What went wrong, in one card: a request or job of the page, its opening
  // or closing, or the application, ended by itself (app-page-failure.mjs).
  const card = error ? requestFailure({ error, failure, action: failedAction }, title, APP_PAGE_TOOLS)
    : jobFailed ? requestFailure({ error: job.error, failure: job.failure, action: jobAction(job) }, title, APP_PAGE_TOOLS)
    : opFailure ? requestFailure({ ...opFailure, action: state.action || "start" }, title, APP_PAGE_TOOLS)
    : runFailed(state, closed.run) && !wait ? runFailure(state, title, APP_PAGE_TOOLS) : null;
  const place = failurePlace(card, { running, working: Boolean(wait), reading });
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
  // 关闭 on the card: the page shows the state there is, 未启动 with 打开 for
  // an application that does not run. A job that still runs has no failure
  // yet: the one it may end with shows. endedJob is one that has ended
  // although the status does not say so yet.
  const closeFailure = () => {
    setError("");
    setFailure(null);
    closeFailures(key, { job: status.job?.running && status.job.id !== endedJob ? closed.job : status.job?.id || "", op: state?.op || "", run: state?.failed ? runID(state) : closed.run });
  };
  const fail = (error, action) => {
    setError(error.message);
    setFailure(error.failure || null);
    setFailedAction(action);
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
    setSent(action);
    setStopSent(action === "stop" ? "sent" : "");
    settling.current = "";
    closeFailure();
    priorJob.current = status.job?.id || "";
    try {
      const accepted = await api(`${path}/${action}`, body);
      if (accepted?.local) {
        // Opening or closing: followed through the status, read at once.
        setState((prev) => prev ? { ...prev, busy: true, action, op: accepted.id, message: accepted.message || "", error: "", failure: null } : prev);
        setPollRevision((n) => n + 1);
      } else setJobID(accepted.id);
    } catch (e) {
      fail(e, action);
      if (action === "stop") setStopSent("");
    } finally {
      setSubmitting(false);
    }
  };
  // The failure card's tools: each ends with the application open (the
  // restart and settings tools belong to the workbench, onTool). The card
  // goes and the page waits; a failure brings it back once the application's
  // state is read.
  const appTool = async (name) => {
    const actions = APP_TOOL_FLOWS[name];
    if (!actions) return onTool?.(name);
    const question = name === "install-app" ? appConfirm("install", title)
      : name === "update-app" ? appConfirm("update", title, Boolean(state?.running)) : null;
    if (question && onConfirm && !(await onConfirm(question))) return TOOL_CANCELED;
    closeFailure();
    let at = "", failed = null;
    try {
      for (const action of actions) {
        at = action;
        setFlow(action);
        await appFlow(api, path, action);
      }
    } catch (e) {
      failed = e;
    }
    revision.current++;
    await refresh();
    setFlow("");
    if (!failed) return;
    setEndedJob(failed.jobId || "");
    if (!failed.canceled) fail(failed, at);
    throw failed;
  };

  useEffect(() => {
    if (state) onRunning?.(key, running, windowOpening(state));
  }, [key, Boolean(state), running, state?.busy, state?.action, state?.op, Boolean(state?.error)]);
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
    const done = status.job.id;
    // The wait stays until the state the job left is read: a failure's card
    // is put where that state wants it.
    const settle = (then) => {
      if (settling.current === done) return;
      settling.current = done;
      revision.current++;
      refresh().finally(() => {
        then?.();
        setJobID((current) => current === done ? "" : current);
      });
    };
    if (status.job.error) {
      const { error: message, failure: parts } = status.job;
      settle(() => fail({ message, failure: parts }, jobAction(status.job)));
      return;
    }
    if (afterJob(status.job) === "start") {
      setJobID("");
      run("start");
      return;
    }
    settle();
  }, [status.job, jobID]);

  const appActions = (
    <button type="button" className="quiet-button" disabled={held} aria-haspopup="menu" aria-expanded={Boolean(manageMenu)}
      onClick={(event) => { const anchor = event.currentTarget; setManageMenu((current) => current ? null : anchor); }}>
      <Settings2 size={15} aria-hidden="true" />{tr("管理")}
    </button>
  );
  const updateBadge = updateInfo?.update && updateInfo.latest ? <UpdateBadge latest={updateInfo.latest} disabled={!canRun}
    onUpdate={(anchor) => run("update", anchor)} /> : null;
  const failureCard = place && <FailureCard compact={place === "top"} failure={card} labels={appToolLabels(title)} onTool={appTool} busy={held} onClose={closeFailure} />;
  const appDownloads = instance ? <BrowserDownloads desktop={instance} always label="下载" prompt="desktop" ready={environmentUp}
    downloads={downloads.filter((item) => item.desktop === instance)} onStatus={onStatus} /> : null;
  return (
    <AppPage {...header} name={title} running={state ? running : header.running} downloads={appDownloads}>
      <section className="claude-desktop-view plugin-desktop-app" aria-label={title}
        style={accent ? { "--veil-accent": accent } : undefined}>
        <AppPageHeader />
        {!nativeAvailable() && <BrowserUploads requests={ownUploads} onStatus={onStatus} />}
        {manageMenu && <AppManageMenu anchor={manageMenu} title={title} update={updateInfo} checking={checkingNow} checked={checkedNow}
          disabled={!canRun} onClose={() => setManageMenu(null)}
          {...(state?.installed ? {
            onCheck: checkUpdate, onRepair: (anchor) => run("repair", anchor), onUpdate: (anchor) => run("update", anchor), onRemove: (anchor) => run("remove", anchor),
          } : { update: null, noData: Boolean(dataSizes) && !appHasData(dataSizes) })}
          onData={(anchor) => setDataMenu(anchor)} />}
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
        {/* A failure while the screen runs, or beside a step under way, is
            above it; any other takes the place of 未启动 below. */}
        {place === "top" && <div className="desktop-failure">{failureCard}</div>}
        <div className="desktop-screen">
          {/* One veil from 未启动 over the wait to the card, so its picture stays. */}
          {(waitTitle || place === "veil" || notStarted) && <DesktopNotStarted name={title} icon={icon}
            wait={waitTitle ? {
              title: waitTitle,
              detail: stopInstall.stopping ? "" : installBar ? tr(installBar.label) : wait ? veilDetail(waitTitle, localizeBackendMessage(waitMessage || "", tr)) : "",
              progress: installBar,
              control: stopInstall.button,
            } : null}
            card={place === "veil" ? failureCard : null}
            disabled={!canSession} onOpen={() => run("start")} control={appActions} note={updateBadge} />}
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
          ) : !state?.installed && !waitTitle && place !== "veil" && (
            // Not installed, or its status unread: the same veil as 未启动.
            <Veil className="desktop-not-started" title={state ? tr("{0} 未安装", title) : title} icon={icon}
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
              // Removed, its data may stay: 管理 is there as on 未启动.
              control={state && appActions} />
          )}
        </div>
      </section>
    </AppPage>
  );
}
