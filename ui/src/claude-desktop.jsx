import React, { useEffect, useRef, useState } from "react";
import {
  DatabaseZap,
  Download,
  Monitor,
  RefreshCw,
  Settings2,
  Square,
} from "lucide-react";
import { BrowserUploads } from "./browser-uploads";
import { ProjectDialog } from "./project-dialog";
import { api, nativeAvailable } from "./api";
import { RemoteView } from "./views";
import { useWindowVisibility } from "./window-visibility";
import "./claude-desktop.css";
import { useTranslation } from "./interface-language.mjs";
import { DESKTOP_MIN_WIDTH } from "./remote-display.mjs";
import { localizeBackendMessage } from "./backend-message.mjs";
import { FailureCard } from "./failure-card";
import { TOOL_CANCELED, desktopFlow } from "./failure-flows.mjs";
import { claudeDesktopConfirm, desktopInstallConfirm } from "./desktop-install-confirm.mjs";
import { desktopInstallProgress, veilDetail } from "./environment-veil.mjs";
import { Veil } from "./environment-veil.jsx";
import { DesktopNotStarted } from "./remote-screen.jsx";
import { canDesktopAction } from "./action-availability.mjs";
import { desktopPageJob } from "./desktop-install-job.mjs";
import { AppDataMenu } from "./app-data-menu";
import { AppManageMenu, UpdateBadge } from "./app-manage-menu";
import { appDataChecks, appHasData, appPollInterval } from "./plugin-desktop-app-state.mjs";
import { DESKTOP_PAGE_TOOLS, failurePlace, jobAction, requestFailure, runFailed, runFailure, runID } from "./app-page-failure.mjs";
import { closeFailures, closedFailure, useClosedFailures } from "./closed-failures.js";

// The failure card's tools the page runs itself, each ending with the window
// open: the actions they send in turn.
const TOOL_FLOWS = { "open-desktop": ["start"], "reopen-desktop": ["stop", "start"], "install-desktop": ["install", "start"], "update-desktop": ["update", "start"], "repair-desktop": ["repair", "start"] };
// On the window's own page its tools open it again.
const TOOL_LABELS = { "open-desktop": "重新打开" };
const WAITS = {
  install: "正在安装 Claude Desktop",
  update: "正在更新 Claude Desktop",
  repair: "正在修复 Claude Desktop",
  start: "正在打开 Claude Desktop",
  remove: "正在卸载 Claude Desktop",
  clear: "正在清除 Claude Desktop 的数据",
};

export function ClaudeDesktop({
  uploads = [],
  status,
  onProjectOpened,
  visible,
  remoteRef,
  focused = true,
  // Beside another pane: the guest keeps its minimum width (remote-display.mjs).
  split = false,
  onStatus,
  onFallback,
  refreshSignal = 0,
  // How many times Claude Desktop was asked for, on this page too.
  openSignal = 0,
  onRunningChange,
  onTool,
  // Asks before an install or repair starts (desktop-install-confirm.mjs).
  onConfirm,
  // The workbench cannot reach the backend: the page's buttons wait
  // (button audit A7).
  offline = false,
  // The workbench's state (action-availability.mjs): 打开 and 管理's actions
  // start a job of their own (canDesktopAction).
  availability,
}) {
  const tr = useTranslation();
  const [closedChooser, setClosedChooser] = useState("");
  const defaultUploads = uploads.filter((item) => !item.desktop || item.desktop === "default");
  const directoryRequest = defaultUploads.find((item) => item.directory && item.id !== closedChooser);
  const windowVisible = useWindowVisibility();
  const screenVisible = visible && windowVisible;
  const [desktop, setDesktop] = useState(null);
  const [error, setError] = useState("");
  const [failure, setFailure] = useState(null);
  // What the failed request or job was to do (app-page-failure.mjs).
  const [failedAction, setFailedAction] = useState("start");
  const [statusError, setStatusError] = useState("");
  const [submitting, setSubmitting] = useState(false);
  const [jobID, setJobID] = useState("");
  // A Desktop job that failed while this page was not open (from home's
  // failure tools, 关于, another page): its failure shows here, as one that
  // failed on the page does, and nowhere else.
  // Closed stays closed for that job when the page is left and opened again
  // (live test L41, 12-12).
  const closed = closedFailure(useClosedFailures(), "default");
  // The action the page sent last, and the one a failure's tool is at: the
  // page waits under its name at once, until the status shows the job and
  // then the state it left.
  const [sent, setSent] = useState("");
  const [flow, setFlow] = useState("");
  const jobFailed = !jobID && !flow && !error && desktopPageJob(status.job) && !status.job.running && Boolean(status.job.error) &&
    !status.job.canceled && status.job.id !== closed.job;
  // The job of a failed flow, which the status may still show running.
  const [endedJob, setEndedJob] = useState("");
  // The install 停止安装 was asked for: its id until the job ends.
  const [stopping, setStopping] = useState("");
  // The job the status showed when ours was submitted: any other id there
  // later means ours is over (#1613).
  const priorJob = useRef("");
  // The ended job whose state is being read (below): read once.
  const settling = useRef("");
  const statusRequest = useRef(null);
  const statusRevision = useRef(0);
  const lastRunning = useRef(null);
  // 管理 and 数据管理: the button each popup is open under.
  const [manageMenu, setManageMenu] = useState(null);
  const [dataMenu, setDataMenu] = useState(null);
  // What the default instance keeps (claude_desktop_manage.go), read while
  // it is closed; the update check's last answer; 检查更新 under way and
  // answered here.
  const [dataSizes, setDataSizes] = useState(null);
  const [updateInfo, setUpdateInfo] = useState(null);
  const [checkingNow, setCheckingNow] = useState(false);
  const [checkedNow, setCheckedNow] = useState(false);
  const ownJob = status.job?.kind?.startsWith("claude-desktop-");
  const updating = Boolean(status.job?.running && (status.job?.kind === "claude-desktop-update" || status.job?.kind === "claude-desktop-repair"));
  const busy = submitting || Boolean(status.job?.running) || Boolean(jobID) || Boolean(flow);
  const held = busy || offline;
  // Installing, updating or opening the app is a wait like the
  // environment's: the startup animation, the step, and for the install a
  // bar (environment-veil.jsx). Before its state is first read
  // the page waits under its name.
  const pending = submitting || jobID ? sent : flow;
  const jobShown = Boolean(ownJob && (status.job.running ? status.job.id !== endedJob : status.job.id === jobID) && status.job.kind !== "claude-desktop-stop");
  const working = jobShown ? jobAction(status.job) : pending === "stop" ? "" : pending;
  // The install alone can be stopped (停止安装): nothing of the user's is
  // lost, and the environment and its terminals run on. Not an update,
  // whose closed windows would stay closed.
  const installing = Boolean(status.job?.running && status.job.kind === "claude-desktop-install");
  const stoppingInstall = installing && stopping === status.job.id;
  const reading = !desktop && !statusError && Boolean(status.vm_running);
  const waitTitle = stoppingInstall ? tr("正在停止安装") : working ? tr(WAITS[working] || "Claude Desktop") : reading ? "Claude Desktop" : "";
  const installBar = desktopInstallProgress(status.job);
  const running = Boolean(desktop?.running && status.vm_running);
  // Installed and not running: 未启动 and 打开 (remote-screen.jsx). Opening
  // the page starts nothing; 打开 alone does.
  const notStarted = Boolean(desktop?.installed && !desktop.running && status.vm_running && !waitTitle);
  // What went wrong, in one card: a request or job of the page, or the app,
  // ended by itself (app-page-failure.mjs).
  const card = error ? requestFailure({ error, failure, action: failedAction }, "Claude Desktop", DESKTOP_PAGE_TOOLS)
    : jobFailed ? requestFailure({ error: status.job.error, failure: status.job.failure, action: jobAction(status.job) }, "Claude Desktop", DESKTOP_PAGE_TOOLS)
    : runFailed(desktop, closed.run) && !working ? runFailure(desktop, "Claude Desktop", DESKTOP_PAGE_TOOLS) : null;
  const place = failurePlace(card, { running, working: Boolean(working), reading });
  // 打开, 下载并安装 and 管理's actions each send a job of the page's own.
  const canRun = !held && canDesktopAction(availability);
  const refresh = async (valid = () => true) => {
    const revision = statusRevision.current;
    const request = statusRequest.current ??= api("/claude-desktop");
    try {
      const value = await request;
      if (!valid() || revision !== statusRevision.current) return null;
      setDesktop(value);
      setStatusError("");
      return value;
    } catch (e) {
      if (valid() && revision === statusRevision.current) setStatusError(e.message);
      return null;
    } finally {
      if (statusRequest.current === request) statusRequest.current = null;
    }
  };
  // Not from a read sent before: it would show the app as it was.
  const readAfresh = () => {
    statusRevision.current++;
    statusRequest.current = null;
    return refresh();
  };
  // 关闭 on the card: the page shows the state there is, 未启动 with 打开 for
  // an app that does not run.
  const closeFailure = () => {
    setError("");
    setFailure(null);
    closeFailures("default", { job: status.job?.id || "", run: desktop?.failed ? runID(desktop) : closed.run });
  };
  const fail = (error, action) => {
    setError(error.message);
    setFailure(error.failure || null);
    setFailedAction(action);
  };
  // The failure card's tools here: each ends with the window open (the
  // restart and settings tools belong to the workbench, onTool). The card
  // goes and the page waits; a failure brings it back once the app's state
  // is read.
  const desktopTool = async (name) => {
    const actions = TOOL_FLOWS[name];
    if (!actions) return onTool?.(name);
    if (name === "install-desktop" && onConfirm
      && !(await onConfirm(desktopInstallConfirm(desktop ? Boolean(desktop.installed) : undefined)))) return TOOL_CANCELED;
    closeFailure();
    let at = "", failed = null;
    try {
      for (const action of actions) {
        at = action;
        // Closed only to open again: one wait for both.
        setFlow(action === "stop" ? "start" : action);
        await desktopFlow(api, action);
      }
    } catch (e) {
      failed = e;
    }
    await readAfresh();
    setFlow("");
    if (!failed) return;
    setEndedJob(failed.jobId || "");
    if (!failed.canceled) fail(failed, at);
    throw failed;
  };
  const run = async (action, anchor = null) => {
    // 取消 starts nothing. 卸载 asks what of the data goes, with its sizes.
    if (action === "install" && onConfirm && !(await onConfirm(desktopInstallConfirm(Boolean(desktop?.installed))))) return;
    let body = {};
    const question = claudeDesktopConfirm(action, Boolean(desktop?.any_running));
    if (question && onConfirm) {
      const checks = action === "remove" ? appDataChecks(dataSizes) : null;
      const answer = await onConfirm({ ...question, ...(checks ? { checks } : {}), anchor });
      if (!answer) return;
      if (checks) body = { data: Boolean(answer.checks?.data), records: Boolean(answer.checks?.records) };
    }
    statusRevision.current++;
    statusRequest.current = null;
    setSubmitting(true);
    setSent(action);
    settling.current = "";
    closeFailure();
    priorJob.current = status.job?.id || "";
    try {
      const job = await api(`/claude-desktop/${action}`, body);
      setJobID(job.id);
    } catch (e) {
      fail(e, action);
    } finally {
      setSubmitting(false);
    }
  };
  // The backend cancels the install only while it runs, and only that job
  // (POST /claude-desktop/cancel): one that ended meanwhile answers 409, and
  // its own end shows as usual.
  const stopInstall = async () => {
    const id = status.job?.id || "";
    setStopping(id);
    setError("");
    try {
      await api("/claude-desktop/cancel", { id });
    } catch (e) {
      if (e.status !== 409) {
        setStopping("");
        fail(e, "cancel");
      }
    }
  };
  useEffect(() => {
    if (stopping && !(status.job?.running && status.job.id === stopping)) setStopping("");
  }, [stopping, status.job?.id, status.job?.running]);
  useEffect(() => {
    if (!desktop) return;
    const running = Boolean(desktop.running);
    if (lastRunning.current !== running) {
      lastRunning.current = running;
      onRunningChange?.(running);
    }
  }, [desktop, onRunningChange]);
  // The app's state is read afresh once the environment is up again: the one
  // read before a stop mounted the screen on an app that no longer ran while
  // the environment started, and 画面连接已断开 came up (live test L06,
  // 12-12). Until then the page waits under its name.
  const environmentUp = Boolean(status.vm_running && status.ready);
  // The data's sizes and the update's answer, read while the app is closed;
  // the answer again while a check runs beside.
  const idleKey = `${environmentUp}:${Boolean(desktop)}:${desktop?.installed}:${desktop?.running}:${desktop?.version || ""}:${Boolean(status.job?.running && ownJob)}`;
  useEffect(() => {
    if (!environmentUp || !desktop || desktop.running || (status.job?.running && ownJob)) return undefined;
    let live = true, timer;
    api("/claude-desktop/data").then((value) => { if (live) setDataSizes(value); }, () => { if (live) setDataSizes(null); });
    const read = () => api("/claude-desktop/update").then((value) => {
      if (!live) return;
      setUpdateInfo(value);
      if (value?.checking) timer = setTimeout(read, 3000);
    }, () => {});
    if (desktop.installed) read();
    else setUpdateInfo(null);
    return () => { live = false; clearTimeout(timer); };
  }, [idleKey]);
  const checkUpdate = async () => {
    setCheckingNow(true);
    try {
      setUpdateInfo(await api("/claude-desktop/check", {}));
      setCheckedNow(true);
    } catch (e) {
      onStatus?.(e.message, "error");
    } finally {
      setCheckingNow(false);
    }
  };
  useEffect(() => {
    // A failure of before the environment stopped says nothing of the next run.
    setError("");
    setFailure(null);
    if (environmentUp) return;
    statusRevision.current++;
    statusRequest.current = null;
    setDesktop(null);
  }, [environmentUp]);
  useEffect(() => {
    if (!refreshSignal || !environmentUp) return;
    void refresh();
  }, [refreshSignal, environmentUp]);
  // Desktop hides its window when it is closed there (Ctrl+W) and runs on,
  // over an empty picture. Asked for again, it is opened again, which only
  // brings the window back; with its window there nothing changes here.
  const lookedFor = useRef(-1);
  const ownJobRunning = Boolean(status.job?.running && ownJob);
  useEffect(() => {
    if (!desktop || lookedFor.current === openSignal) return;
    lookedFor.current = openSignal;
    if (!running || ownJobRunning) return;
    let live = true;
    api("/claude-desktop/window").then(({ hidden }) => { if (live && hidden) void run("start"); }, () => {});
    return () => { live = false; };
  }, [openSignal, Boolean(desktop), running, ownJobRunning]);
  useEffect(() => {
    if (!screenVisible || !status.vm_running || status.job?.running) return;
    let disposed = false;
    let timer;
    const poll = async () => {
      const value = await refresh(() => !disposed);
      if (!disposed) timer = setTimeout(poll, appPollInterval(value));
    };
    poll();
    return () => {
      disposed = true;
      clearTimeout(timer);
    };
  }, [screenVisible, status.vm_running, status.job?.running]);
  // The status shows no job at all while ours is awaited (a backend that
  // restarted, or the start the workbench sent, which has no id yet): read
  // it afresh, since the status right after the submission may be the one
  // before it. With still no job there ours is gone: the buttons come back
  // with the state it left (button audit A9).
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
      // Another job replaced ours between two status reads (a fast job
      // finished unseen): its result is gone, so read the state afresh
      // instead of keeping the buttons disabled.
      if (status.job.id !== priorJob.current) {
        setJobID("");
        refresh();
      }
      return;
    }
    if (status.job.running) return;
    const done = status.job.id;
    // The wait stays until the state the job left is read, afresh (a read
    // sent before the job ended would show the app as it was): an opened app
    // goes from 正在打开 Claude Desktop to its screen, not by way of 未启动,
    // and a failure's card is put where that state wants it.
    const settle = (then) => {
      if (settling.current === done) return;
      settling.current = done;
      readAfresh().finally(() => {
        then?.();
        setJobID((current) => current === done ? "" : current);
      });
    };
    if (status.job.error) {
      const { error: message, failure: parts } = status.job;
      settle(() => fail({ message, failure: parts }, jobAction(status.job)));
      return;
    }
    // A finished install or repair goes on to open the app: 下载并安装 and
    // 修复 are one action with it. A stopped install is no failure: the page
    // shows the state it left (下载并安装).
    if ((status.job.kind === "claude-desktop-install" || status.job.kind === "claude-desktop-repair") && !status.job.canceled) {
      setJobID("");
      run("start");
      return;
    }
    settle();
  }, [status.job, jobID]);
  // 未启动: 打开, then 管理; with an update offered, its badge under the title.
  const manageActions = (
    <button type="button" className="quiet-button" disabled={held} aria-haspopup="menu" aria-expanded={Boolean(manageMenu)}
      onClick={(event) => { const anchor = event.currentTarget; setManageMenu((current) => current ? null : anchor); }}>
      <Settings2 size={15} aria-hidden="true" />{tr("管理")}
    </button>
  );
  const updateBadge = updateInfo?.update && updateInfo.latest ? <UpdateBadge latest={updateInfo.latest} disabled={!canRun}
    onUpdate={(anchor) => run("update", anchor)} /> : null;
  const failureCard = place && <FailureCard compact={place === "top"} failure={card} labels={TOOL_LABELS} onTool={desktopTool} busy={held} onClose={closeFailure} />;
  return (
    <section className="claude-desktop-view" aria-label="Claude Desktop">
      {manageMenu && <AppManageMenu anchor={manageMenu} title="Claude Desktop" update={updateInfo} checking={checkingNow} checked={checkedNow}
        disabled={!canRun} onClose={() => setManageMenu(null)} onCheck={checkUpdate}
        onRepair={(anchor) => run("repair", anchor)} onUpdate={(anchor) => run("update", anchor)}
        onData={(anchor) => setDataMenu(anchor)} onRemove={(anchor) => run("remove", anchor)} />}
      {dataMenu && <AppDataMenu anchor={dataMenu} path="/claude-desktop" title="Claude Desktop" running={Boolean(desktop?.running)}
        onClose={() => { setDataMenu(null); void refresh(); }} onConfirm={onConfirm} onNotify={onStatus} />}
      {!nativeAvailable() && <BrowserUploads requests={defaultUploads} onStatus={onStatus} />}
      {directoryRequest && <ProjectDialog
        key={directoryRequest.id}
        status={status}
        activate={false}
        onClose={() => {
          setClosedChooser(directoryRequest.id);
          void api("/input/files/cancel", { target: "desktop", id: directoryRequest.id }).catch((e) => onStatus(e.message, "error"));
        }}
        onOpened={async (workspace) => {
          await api("/input/files/directory", { target: "desktop", id: directoryRequest.id, multiple: !!directoryRequest.multiple, workspace });
          setClosedChooser(directoryRequest.id);
          await onProjectOpened(workspace);
        }}
      />}
      {/* A failure while the screen runs, or beside a step under way, is
          above it; any other takes the place of 未启动 below. */}
      {place === "top" && <div className="desktop-failure">{failureCard}</div>}
      {desktop?.running && desktop.managed === false && !desktop.native_user_session && <div className="connection-banner" role="status">{tr("当前应用尚未接入账户解锁。请先保存并关闭应用，再重新打开。")}</div>}
      {busy && ownJob && !waitTitle && (
        <div className="desktop-progress" role="status">
          <RefreshCw size={16} className="spin" />
          {localizeBackendMessage(status.job.message, tr)}
        </div>
      )}
      <div className="desktop-screen">
        {/* One veil from 未启动 over the wait to the card, so its crab stays. */}
        {(waitTitle || place === "veil" || notStarted) && <DesktopNotStarted
          wait={waitTitle ? {
            title: waitTitle,
            detail: stoppingInstall ? "" : installBar ? tr(installBar.label) : jobShown ? veilDetail(waitTitle, localizeBackendMessage(status.job.message, tr)) : "",
            progress: installBar,
            control: installing && <button type="button" className="quiet-button desktop-stop-install" disabled={stoppingInstall} onClick={stopInstall}>
              <Square size={13} aria-hidden="true" />{tr("停止安装")}
            </button>,
          } : null}
          card={place === "veil" ? failureCard : null}
          disabled={!canRun} onOpen={() => run("start")} control={manageActions} note={updateBadge} />}
        {running ? (
          <RemoteView
            ref={remoteRef}
            desktop
            focused={focused}
            minWidth={split ? DESKTOP_MIN_WIDTH : 0}
            visible={visible && !updating}
            keyboard={status.keyboard}
            onStatus={onStatus}
            onFallback={onFallback}
            // A dropped screen may be a closed app: read its state now, not at
            // the next poll, so the page names it instead of the drop.
            onDisconnect={() => void refresh()}
            onReopen={() => desktopTool("reopen-desktop")}
          />
        ) : statusError && !desktop && !waitTitle && !place ? (
          // Its state unread: the reason, and 重新读取状态.
          <Veil title="Claude Desktop" detail={localizeBackendMessage(statusError, tr)} trouble
            action={<button type="button" className="primary" disabled={held} onClick={() => refresh()}>
              <RefreshCw size={16} aria-hidden="true" />{tr("重新读取状态")}
            </button>} />
        ) : !desktop?.installed && !waitTitle && place !== "veil" && (
          <div className="desktop-empty">
            <Monitor size={36} />
            <h2>{tr("在 Cage lite 中使用 Claude Desktop")}</h2>
            <div className="desktop-actions">
              {desktop && (
                <button
                  className="primary"
                  disabled={!canRun}
                  onClick={() => run("install")}
                >
                  <Download size={16} />
                  {tr("下载并安装")}
                </button>
              )}
              {!desktop && (
                <button
                  className="quiet-button"
                  disabled={held}
                  onClick={() => refresh()}
                >
                  {tr("重新读取状态")}
                </button>
              )}
              {/* Uninstalled, the default instance's data may stay. */}
              {desktop && appHasData(dataSizes) && (
                <button type="button" className="quiet-button" disabled={!canRun} aria-expanded={Boolean(dataMenu)}
                  onClick={(event) => { const anchor = event.currentTarget; setDataMenu((current) => current ? null : anchor); }}>
                  <DatabaseZap size={15} aria-hidden="true" />{tr("数据管理")}
                </button>
              )}
            </div>
          </div>
        )}
      </div>
    </section>
  );
}
