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
import { SafetyMessage } from "./safety-message";
import { RemoteView } from "./views";
import { useWindowVisibility } from "./window-visibility";
import "./claude-desktop.css";
import { useTranslation } from "./interface-language.mjs";
import { DESKTOP_MIN_WIDTH } from "./remote-display.mjs";
import { localizeBackendMessage } from "./backend-message.mjs";
import { FailureCard } from "./failure-card";
import { TOOL_CANCELED, desktopFlow } from "./failure-flows.mjs";
import { claudeDesktopConfirm, desktopInstallConfirm } from "./desktop-install-confirm.mjs";
import { Veil } from "./environment-veil.jsx";
import { desktopInstallProgress, veilDetail } from "./environment-veil.mjs";
import { DesktopNotStarted } from "./remote-screen.jsx";
import { canDesktopAction } from "./action-availability.mjs";
import { desktopPageJob } from "./desktop-install-job.mjs";
import { AppDataMenu } from "./app-data-menu";
import { AppManageMenu, UpdateBadge } from "./app-manage-menu";
import { appDataChecks, appHasData } from "./plugin-desktop-app-state.mjs";


// The Desktop job whose failure the user closed on the Desktop page.
let closedDesktopFailure = "";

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
  const [statusError, setStatusError] = useState("");
  const [submitting, setSubmitting] = useState(false);
  const [jobID, setJobID] = useState("");
  // A Desktop job that failed while this page was not open (from home's
  // failure tools, 关于, another page): its failure shows here, as one that
  // failed on the page does, and nowhere else.
  // Closed stays closed for that job when the page is left and opened again
  // (live test L41, 12-12): kept outside the page, for this window.
  const [closedFailure, setClosedFailureState] = useState(() => closedDesktopFailure);
  const setClosedFailure = (id) => {
    closedDesktopFailure = id;
    setClosedFailureState(id);
  };
  const jobFailed = !jobID && !error && desktopPageJob(status.job) && !status.job.running && Boolean(status.job.error) &&
    !status.job.canceled && status.job.id !== closedFailure;
  const shownError = error || (jobFailed ? status.job.error : "");
  const shownFailure = error ? failure : jobFailed ? status.job.failure || null : null;
  // The job sent last was a start (打开, or the one after an install): until
  // the status shows it, the page waits under 正在打开 Claude Desktop.
  const [startSent, setStartSent] = useState(false);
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
  const busy = submitting || Boolean(status.job?.running) || Boolean(jobID);
  const held = busy || offline;
  // Installing, updating or opening the app is a wait like the
  // environment's: the startup animation, the step, and for the install a
  // bar (environment-veil.jsx). Before its state is first read
  // the page waits under its name.
  const ownWait = busy && ownJob && status.job.kind !== "claude-desktop-stop" ? status.job.kind : "";
  // The install alone can be stopped (停止安装): nothing of the user's is
  // lost, and the environment and its terminals run on. Not an update,
  // whose closed windows would stay closed.
  const installing = Boolean(status.job?.running && status.job.kind === "claude-desktop-install");
  const stoppingInstall = installing && stopping === status.job.id;
  const waitTitle = stoppingInstall ? "正在停止安装" : {
    "claude-desktop-install": "正在安装 Claude Desktop",
    "claude-desktop-update": "正在更新 Claude Desktop",
    "claude-desktop-repair": "正在修复 Claude Desktop",
    "claude-desktop-start": "正在打开 Claude Desktop",
    "claude-desktop-remove": "正在卸载 Claude Desktop",
    "claude-desktop-clear": "正在清除 Claude Desktop 的数据",
  }[ownWait] || (!desktop && !statusError && status.vm_running ? "Claude Desktop" : "");
  const installBar = desktopInstallProgress(status.job);
  // Installed and not running: 未启动 and 打开 (remote-screen.jsx). Opening
  // the page starts nothing; 打开 alone does.
  const notStarted = Boolean(desktop?.installed && !desktop.running && status.vm_running && !waitTitle);
  const opening = startSent && (submitting || Boolean(jobID));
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
  // The failure card's tools here: each ends with the window open (the
  // restart and settings tools belong to the workbench, onTool).
  const desktopTool = async (name) => {
    const flows = { "open-desktop": ["start"], "reopen-desktop": ["stop", "start"], "install-desktop": ["install", "start"], "update-desktop": ["update", "start"], "repair-desktop": ["repair", "start"] };
    if (!flows[name]) return onTool?.(name);
    if (name === "install-desktop" && onConfirm
      && !(await onConfirm(desktopInstallConfirm(desktop ? Boolean(desktop.installed) : undefined)))) return TOOL_CANCELED;
    setError("");
    setFailure(null);
    try {
      await desktopFlow(api, ...flows[name]);
    } finally {
      await refresh();
    }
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
    setStartSent(action === "start");
    settling.current = "";
    setError("");
    setFailure(null);
    priorJob.current = status.job?.id || "";
    try {
      const job = await api(`/claude-desktop/${action}`, body);
      setJobID(job.id);
    } catch (e) {
      setError(e.message);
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
        setError(e.message);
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
    if (environmentUp) return;
    statusRevision.current++;
    statusRequest.current = null;
    setDesktop(null);
  }, [environmentUp]);
  useEffect(() => {
    if (!refreshSignal || !environmentUp) return;
    void refresh();
  }, [refreshSignal, environmentUp]);
  useEffect(() => {
    if (!screenVisible || !status.vm_running || status.job?.running) return;
    let disposed = false;
    let timer;
    const poll = async () => {
      await refresh(() => !disposed);
      if (!disposed) timer = setTimeout(poll, 5000);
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
    if (status.job.error) {
      setJobID("");
      setError(status.job.error);
      setFailure(status.job.failure || null);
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
    // The wait stays until the state the job left is read, afresh (a read
    // sent before the job ended would show the app as it was): an opened app
    // goes from 正在打开 Claude Desktop to its screen, not by way of 未启动.
    const done = status.job.id;
    if (settling.current === done) return;
    settling.current = done;
    statusRevision.current++;
    statusRequest.current = null;
    refresh().finally(() => setJobID((current) => current === done ? "" : current));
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
      {shownError && shownFailure && <div className="desktop-failure"><FailureCard compact failure={shownFailure} onTool={desktopTool} busy={held} onClose={() => { setError(""); setClosedFailure(status.job?.id || ""); }} /></div>}
      {desktop?.running && desktop.managed === false && !desktop.native_user_session && <div className="connection-banner" role="status">{tr("当前应用尚未接入账户解锁。请先保存并关闭应用，再重新打开。")}</div>}
      {busy && ownJob && !waitTitle && (
        <div className="desktop-progress" role="status">
          <RefreshCw size={16} className="spin" />
          {localizeBackendMessage(status.job.message, tr)}
        </div>
      )}
      <div className="desktop-screen">
        {waitTitle && <Veil waiting title={waitTitle === "Claude Desktop" ? waitTitle : tr(waitTitle)}
          detail={stoppingInstall ? "" : installBar ? tr(installBar.label) : ownWait ? veilDetail(tr(waitTitle), localizeBackendMessage(status.job.message, tr)) : ""}
          progress={installBar}
          control={installing && <button type="button" className="quiet-button desktop-stop-install" disabled={stoppingInstall} onClick={stopInstall}>
            <Square size={13} aria-hidden="true" />{tr("停止安装")}
          </button>} />}
        {desktop?.running && status.vm_running ? (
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
        ) : notStarted ? (
          <DesktopNotStarted opening={opening} disabled={!canRun} onOpen={() => run("start")} control={manageActions}
            note={updateBadge} detail={desktop.failed ? tr(desktop.failure_reason === "oom-kill" ? "因内存不足被关闭" : "上次打开未能启动") : ""} />
        ) : statusError && !desktop ? (
          // Its state unread: the reason, and 重新读取状态.
          <Veil title="Claude Desktop" detail={localizeBackendMessage(statusError, tr)} trouble
            action={<button type="button" className="primary" disabled={held} onClick={() => refresh()}>
              <RefreshCw size={16} aria-hidden="true" />{tr("重新读取状态")}
            </button>} />
        ) : !desktop?.installed && (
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
        {/* A failure without a card of its own (FailureCard above): named
            over the screen until 关闭. */}
        {shownError && !shownFailure && <Veil key="failed" title={tr("操作失败")} trouble
          note={<SafetyMessage message={shownError} />}
          action={<button type="button" className="primary" onClick={() => { setError(""); setClosedFailure(status.job?.id || ""); }}>{tr("关闭")}</button>} />}
      </div>
    </section>
  );
}
