import React, { useEffect, useRef, useState } from "react";
import {
  Download,
  Monitor,
  RefreshCw,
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
import { desktopInstallConfirm } from "./desktop-install-confirm.mjs";
import { Veil } from "./environment-veil.jsx";
import { desktopInstallProgress, veilDetail } from "./environment-veil.mjs";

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
  autoStart = true,
  onRunningChange,
  onTool,
  // Asks before an install or repair starts (desktop-install-confirm.mjs).
  onConfirm,
  // The workbench cannot reach the backend: the page's buttons wait
  // (button audit A7).
  offline = false,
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
  // The install 停止安装 was asked for: its id until the job ends.
  const [stopping, setStopping] = useState("");
  // The job the status showed when ours was submitted: any other id there
  // later means ours is over (#1613).
  const priorJob = useRef("");
  const opened = useRef(false);
  const statusRequest = useRef(null);
  const statusRevision = useRef(0);
  const lastRunning = useRef(null);
  const ownJob = status.job?.kind?.startsWith("claude-desktop-");
  const updating = Boolean(status.job?.running && status.job?.kind === "claude-desktop-update");
  const busy = submitting || Boolean(status.job?.running) || Boolean(jobID);
  const held = busy || offline;
  // Installing, updating or opening the app is a wait like the
  // environment's: the startup animation, the step, and for the install a
  // bar (environment-veil.jsx, user 12-11). Before its state is first read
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
    "claude-desktop-start": "正在打开 Claude Desktop",
  }[ownWait] || (!desktop && !statusError && status.vm_running ? "Claude Desktop" : "");
  const installBar = desktopInstallProgress(status.job);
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
    const flows = { "open-desktop": ["start"], "reopen-desktop": ["stop", "start"], "install-desktop": ["install", "start"], "update-desktop": ["update", "start"] };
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
  const run = async (action) => {
    // 取消 starts nothing.
    if (action === "install" && onConfirm && !(await onConfirm(desktopInstallConfirm(Boolean(desktop?.installed))))) return;
    statusRevision.current++;
    statusRequest.current = null;
    setSubmitting(true);
    setError("");
    setFailure(null);
    priorJob.current = status.job?.id || "";
    try {
      const job = await api(`/claude-desktop/${action}`, {});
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
  useEffect(() => {
    if (!refreshSignal || !status.vm_running) return;
    void refresh();
  }, [refreshSignal, status.vm_running]);
  useEffect(() => {
    if (!screenVisible || !status.vm_running || status.job?.running) return;
    let disposed = false;
    let timer;
    const poll = async () => {
      const value = await refresh(() => !disposed);
      if (disposed) return;
      if (value && !opened.current) {
        opened.current = true;
        if (autoStart && value.installed && !value.running && !value.failed && !jobID)
          await run("start");
      }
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
    setJobID("");
    if (status.job.error) {
      setError(status.job.error);
      setFailure(status.job.failure || null);
      return;
    }
    // A stopped install is no failure: the page shows the state it left
    // (下载并安装, or the installed Desktop after 修复安装).
    if (status.job.kind === "claude-desktop-install" && !status.job.canceled) run("start");
    else refresh();
  }, [status.job, jobID]);
  return (
    <section className="claude-desktop-view" aria-label="Claude Desktop">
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
      {error && failure && <div className="desktop-failure"><FailureCard compact failure={failure} onTool={desktopTool} busy={held} /></div>}
      {!failure && (error || statusError || desktop?.failed) && (
        <div className="connection-banner" role="alert">
          <SafetyMessage message={error || statusError || (desktop?.failure_reason === "oom-kill"
            ? "环境内存不足，Claude Desktop 已被系统关闭。请在设置中检查计算资源后重新打开。"
            : "Claude Desktop 未能启动，可重试打开或修复安装。")} />
          {error && <button onClick={() => setError("")}>{tr("关闭")}</button>}
        </div>
      )}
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
        ) : (
          <div className="desktop-empty">
            <Monitor size={36} />
            <h2>
              {desktop?.installed
                ? "Claude Desktop"
                : tr("在 Cage lite 中使用 Claude Desktop")}
            </h2>
            {!desktop?.installed && (
              null
            )}
            <div className="desktop-actions">
              {desktop && (
                <button
                  className="primary"
                  disabled={held || !status.vm_running}
                  onClick={() => run(desktop.installed ? "start" : "install")}
                >
                  {desktop.installed ? (
                    <Monitor size={16} />
                  ) : (
                    <Download size={16} />
                  )}
                  {desktop.installed ? tr("打开 Claude Desktop") : tr("下载并安装")}
                </button>
              )}
              {desktop?.installed && (
                <button
                  className="quiet-button"
                  disabled={held || !status.vm_running}
                  onClick={() => run("install")}
                >
                  {tr("更新 / 修复安装")}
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
            </div>
          </div>
        )}
      </div>
    </section>
  );
}
