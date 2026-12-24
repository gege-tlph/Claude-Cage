import React, {
  useEffect,
  useId,
  useLayoutEffect,
  useRef,
  useState,
  useSyncExternalStore,
} from "react";
import { createPortal } from "react-dom";
import {
  ArrowDownToLine,
  File,
  FolderOpen,
  Save,
  X,
} from "lucide-react";
import { api, native, nativeAvailable } from "./api";
import {
  assertConnection,
  clientStorageKey,
  getClientContext,
  isRemoteClient,
  runtimeURL,
} from "./client-context.mjs";
import { placeUnder } from "./place-under.mjs";
import { translate, useTranslation } from "./interface-language.mjs";
import { desktopFilesPollDelay } from "./desktop-files-poll.mjs";
import { sameState } from "./workspace-state.mjs";
import { useListMotion } from "./list-motion.mjs";
import { isInert } from "./inert.mjs";
import {
  downloadPromptDecision,
  readDownloadPrompt,
  savedDownloadListed,
  subscribeDownloadPrompt,
  writeDownloadPrompt,
} from "./download-prompt.mjs";
// The switch row's look (.popup-menu-switch).
import "./popup-menu.css";
import { runNativeDesktopChooser } from "./desktop-file-routing.mjs";
import { busyDownload, downloadMoments, downloadShare } from "./download-motion.mjs";

export function useDownloadNotifications(
  downloads = [],
  onStatus,
  uploading = false,
) {
  const previous = useRef(new Map());
  const mountedAt = useRef(Date.now());
  const observed = useRef(new Set()),
    prompted = useRef(new Set()),
    queue = useRef(Promise.resolve());
  const prompts = { browser: useDownloadPrompt("browser"), desktop: useDownloadPrompt("desktop") };
  useEffect(() => {
    for (const item of downloads) {
      if (
        ["downloading", "saving"].includes(item.state) ||
        (item.target === "desktop" &&
          Date.parse(item.startedAt) >= mountedAt.current)
      )
        observed.current.add(item.id);
      if (item.state === "failed" && previous.current.get(item.id)?.state !== "failed")
        onStatus(
          translate("“{0}”未能保存：{1}", item.name, item.error ? translate(item.error) : translate("请在下载列表中重试")), "error",
        );
      if (
        item.target === "desktop" &&
        item.autoPrompt !== false &&
        observed.current.has(item.id) &&
        previous.current.get(item.id)?.state !== item.state
      ) {
        if (item.state === "downloading")
          onStatus(translate("正在下载“{0}”", item.name), "busy");
        if (item.state === "saved")
          onStatus(translate("“{0}”已保存到下载暂存目录", item.name), "success");
      }
      if (item.openError && previous.current.get(item.id)?.openError !== item.openError)
        onStatus(`“${item.name}”${item.openError}`, "error");
      // A saved download opens Save As when its kind's switch is on
      // (download-prompt.mjs); otherwise it stays in its 下载 list. A failed
      // one never does: 重试保存 is in the list.
      const decision = observed.current.has(item.id) && !prompted.current.has(item.id)
        ? downloadPromptDecision(item, { prompts, native: nativeAvailable(), uploading })
        : null;
      if (decision === "skip") prompted.current.add(item.id);
      if (decision === "prompt") {
        prompted.current.add(item.id);
        queue.current = queue.current
          .then(() => saveDownload(item))
          .catch((error) => onStatus(error.message, "error"));
      }
    }
    previous.current = new Map(downloads.map((item) => [item.id, { state: item.state, openError: item.openError }]));
  }, [downloads, uploading, prompts.browser, prompts.desktop]);
}

export function useDownloadPrompt(kind) {
  return useSyncExternalStore(subscribeDownloadPrompt, () => readDownloadPrompt(kind), () => false);
}

// appName: the plugin desktop application whose page shows, "" for Claude
// Desktop; the toast names it.
export function useDesktopFiles(ready, onStatus, desktopVisible, windowVisible = true, appName = "") {
  const connection = getClientContext().connection_id;
  const windowShown = useRef(windowVisible);
  windowShown.current = windowVisible;
  const wake = useRef(null);
  useEffect(() => {
    // A request raised while hidden, or a Desktop about to be opened, should
    // not wait out the slow interval.
    if (windowVisible) wake.current?.();
  }, [windowVisible, desktopVisible]);
  const [files, setFiles] = useState({ uploads: [], downloads: [] });
  const viewVisible = useRef(desktopVisible);
  viewVisible.current = desktopVisible;
  const status = useRef(onStatus);
  status.current = onStatus;
  const handedTo = useRef(appName);
  handedTo.current = appName;
  useEffect(() => {
    if (!ready) {
      setFiles({ uploads: [], downloads: [] });
      return;
    }
    let disposed = false,
      timer,
      failures = 0;
    // handled: "done", or "cancel" for a chooser whose cancellation did not
    // reach the application yet.
    const handled = new Map();
    let polling = false, again = false;
    let running = true;
    const poll = async () => {
      polling = true;
      again = false;
      try {
        const value = await api("/input/files/desktop/requests");
        failures = 0;
        running = value.running !== false;
        if (!disposed) {
          const next = { uploads: value.uploads || [], downloads: value.downloads || [] };
          // An unchanged answer keeps the same state, so an idle poll draws
          // nothing. Pending web choosers take each fresh answer, which
          // retries a cancel that failed, even when the broker still lists
          // exactly the same requests.
          setFiles((previous) => (!next.uploads.length && sameState(previous, next) ? previous : next));
        }
        for (const request of value.uploads || []) {
          if (disposed || !viewVisible.current || !nativeAvailable()) break;
          if (request.directory || (request.kind && request.kind !== "chooser") || handled.get(request.id) === "done") continue;
          const state = await runNativeDesktopChooser({
            request, state: handled.get(request.id), connection, assertConnection, native, api,
            onStatus: (...said) => { if (!disposed) status.current?.(...said); },
            handed: () => handedTo.current ? translate("所选文件已交给 {0}", handedTo.current) : "所选文件已交给 Claude Desktop",
          });
          handled.set(request.id, state);
        }
        for (const request of value.opens || []) {
          if (disposed || handled.has(request.id)) continue;
          handled.set(request.id, "done");
          try {
            assertConnection(connection);
            if (!nativeAvailable()) {
              await api("/input/files/desktop/open", {
                id: request.id,
                stage: "complete",
                error: "请在 Cage lite 桌面应用中打开文件",
              });
              throw new Error(
                "请在 Cage lite 桌面应用中打开文件，或从下载列表保存文件",
              );
            }
            await native("desktopFileAction", { id: request.id });
          } catch (error) {
            if (!disposed) status.current?.(error.message, "error");
          }
        }
      } catch (error) {
        // Closing Desktop invalidates its outstanding file choosers.
        if (!disposed) {
          setFiles((previous) => (previous.uploads.length ? { ...previous, uploads: [] } : previous));
          if (failures === 0 && error.status !== 409 && !error.lost)
            status.current?.(error.message);
          failures++;
        }
      }
      polling = false;
      if (!disposed) {
        timer = setTimeout(poll, again ? 0 : desktopFilesPollDelay({
          failures, running, windowVisible: windowShown.current, viewed: viewVisible.current,
        }));
      }
    };
    wake.current = () => {
      if (disposed) return;
      // A poll already under way may have looked before the change.
      if (polling) { again = true; return; }
      clearTimeout(timer);
      void poll();
    };
    void poll();
    return () => {
      disposed = true;
      wake.current = null;
      clearTimeout(timer);
    };
  }, [ready, connection]);
  return files;
}

export async function saveDownload(item) {
  if (!nativeAvailable()) {
    const link = document.createElement("a");
    link.href = runtimeURL(
      `/browser/files/downloads/${encodeURIComponent(item.id)}/content`,
    );
    link.download = item.name;
    link.click();
    return;
  }
  const result = await native("saveBrowserDownload", {
    id: item.id,
    name: item.name,
  });
  if (result?.path)
    window.dispatchEvent(
      new CustomEvent("cage-download-saved", { detail: result }),
    );
  return result;
}

// The downloads a 下载 panel has shown (the toolbar button shows
// only while there is something to see). Shared by every browser header and
// kept across restarts; null before the first reading, when what is there
// already counts as seen.
const SEEN_KEY = "browser-downloads-seen";
function readSeen() {
  try {
    const raw = localStorage.getItem(clientStorageKey(SEEN_KEY));
    return raw === null ? null : new Set(JSON.parse(raw));
  } catch {
    return new Set();
  }
}
function keepSeen(ids) {
  const list = [...ids].slice(-300);
  try { localStorage.setItem(clientStorageKey(SEEN_KEY), JSON.stringify(list)); } catch { /* memory only */ }
  window.dispatchEvent(new Event("cage-downloads-seen"));
  return new Set(list);
}

// downloadButtonShown: the toolbar's 下载 shows while a download runs, one
// finished that the panel has not shown yet, or one that needs handling, and
// while its panel is open; ⋯ › 下载 is always there.
export function downloadButtonShown(items, seen, open = false) {
  return open || items.some((item) => item.state === "downloading" || item.state === "saving" ||
    item.state === "failed" || item.openError || (item.state === "saved" && seen && !seen.has(item.id)));
}

// DownloadBar is a download's progress: the known share grows smoothly
// between two readings (a transform, not a jump), an unknown size slides a
// short segment. The native <progress> jumped at each reading.
function DownloadBar({ item, label }) {
  const known = item.totalBytes > 0;
  const share = known ? Math.min(1, Math.max(0, item.receivedBytes / item.totalBytes)) : 0;
  return <div className={`download-bar${known ? "" : " indeterminate"}`} role="progressbar" aria-label={label}
    aria-valuemin={0} aria-valuemax={100} aria-valuenow={known ? Math.round(share * 100) : undefined}>
    <span style={known ? { transform: `scaleX(${share})` } : undefined} />
  </div>;
}

// The 下载 button's motion, on the toolbar and the title bars (not the ⋯
// menu's item). The arrow drops once as a download starts and again as one
// is saved, the button's ground lighting up softly with it; a ring round the
// button fills with the share received, or turns as a short arc while a
// size is unknown, and fades once all are saved; a saved file the panel has
// not shown yet leaves a dot. At rest the button is still.
//
// Layout effects: the full, fading ring is in place before the frame
// without the running download is painted.
function useDownloadMotion(items) {
  const states = useRef(null);
  const [drops, setDrops] = useState(0);
  const [finishing, setFinishing] = useState(false);
  const key = items.map((item) => `${item.id}:${item.state}`).join("\n");
  useLayoutEffect(() => {
    const after = new Map(items.map((item) => [item.id, item.state]));
    const before = states.current;
    states.current = after;
    if (!before) return;
    const { started, saved } = downloadMoments(before, after);
    if (started || saved) setDrops((count) => count + 1);
    if (saved && !items.some(busyDownload)) setFinishing(true);
  }, [key]);
  useEffect(() => {
    if (!finishing) return;
    const timer = setTimeout(() => setFinishing(false), 700);
    return () => clearTimeout(timer);
  }, [finishing]);
  return { drops, finishing };
}

// The lucide arrow-down-to-line, its arrow on its own to drop.
function DownloadIcon({ drops }) {
  return <svg className="download-icon" width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="currentColor"
    strokeWidth="2" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true">
    <g key={drops} className={drops ? "download-arrow dropping" : "download-arrow"}>
      <path d="M12 17V3" /><path d="m6 11 6 6 6-6" />
    </g>
    <path d="M19 21H5" />
  </svg>;
}

function DownloadRing({ share, leaving }) {
  const unknown = share === null;
  return <svg className={`download-ring${unknown ? " unknown" : ""}${leaving ? " leaving" : ""}`} viewBox="0 0 30 30" aria-hidden="true">
    <circle className="download-ring-track" cx="15" cy="15" r="13" pathLength="100" />
    <circle className="download-ring-share" cx="15" cy="15" r="13" pathLength="100"
      style={unknown ? undefined : { strokeDashoffset: 100 - Math.round(share * 1000) / 10 }} />
  </svg>;
}

// The downloads taken off a list (从列表移除, 清空列表), by list: the
// controller keeps them (/browser/files/removed); the environment's own
// records stay and are left out here.
function removedLists(value) {
  return {
    browser: Array.isArray(value?.browser) ? value.browser : [],
    desktop: Array.isArray(value?.desktop) ? value.desktop : [],
  };
}

// finishedDownload: what 从列表移除 and 清空列表 take, everything but a
// download or save under way.
function finishedDownload(item) {
  return Boolean(item.missing) || ["saved", "failed", "canceled"].includes(item.state);
}

// desktop: the Desktop whose list this is ("default" or an instance's id,
// a Desktop's title bar); without it, the browser's.
// prompt: the downloads whose Save As switch the panel holds, "browser" or
// "desktop" (download-prompt.mjs).
// always: the button stays with nothing to list, so its panel's switch can
// be reached at any time (a Desktop's title bar).
export function BrowserDownloads({
  downloads = [],
  ready,
  onStatus,
  menu = false,
  anchorRef,
  fallbackFocusRef,
  label = "浏览器下载",
  desktop,
  prompt = "browser",
  always = false,
}) {
  const tr = useTranslation();
  const remote = isRemoteClient();
  const promptOn = useDownloadPrompt(prompt);
  const panelId = useId();
  const trigger = useRef(),
    panel = useRef();
  const [open, setOpen] = useState(false),
    [retrying, setRetrying] = useState("");
  const [saved, setSaved] = useState([]);
  const [savedRead, setSavedRead] = useState(false);
  const [removed, setRemoved] = useState(() => removedLists());
  const kind = desktop ? "desktop" : "browser";
  const [seen, setSeen] = useState(readSeen);
  const hidesOnClose = useRef(false);
  const openedByKeyboard = useRef(false);
  useEffect(() => {
    const sync = () => setSeen(readSeen());
    window.addEventListener("cage-downloads-seen", sync);
    return () => window.removeEventListener("cage-downloads-seen", sync);
  }, []);
  useLayoutEffect(() => {
    if (!open) return;
    const content = panel.current;
    if (!content) return;
    const anchor = anchorRef?.current || trigger.current;
    const restoreFocus = () => {
      setOpen(false);
      // The toolbar's button goes once nothing is left to see: the focus
      // goes to the ⋯ button then.
      (!menu && hidesOnClose.current ? fallbackFocusRef?.current : anchor)?.focus();
    };
    // Under the button that opened it (place-under.mjs), as the ⋯ menu.
    const position = () => placeUnder(anchor, content);
    position();
    // Opened by the keyboard, the focus starts on 关闭; by the pointer, on the
    // panel itself, so no focus ring or hint shows on 关闭.
    if (openedByKeyboard.current) content.querySelector(".browser-download-close")?.focus();
    else content.focus({ preventScroll: true });
    const dismiss = (event) => {
      if (
        !content.contains(event.target) &&
        !anchor?.contains(event.target)
      )
        setOpen(false);
    };
    const key = (event) => {
      if (event.key !== "Escape" || isInert(content)) return;
      event.preventDefault();
      event.stopPropagation();
      restoreFocus();
    };
    document.addEventListener("pointerdown", dismiss);
    document.addEventListener("focusin", dismiss);
    document.addEventListener("keydown", key, true);
    document.addEventListener("cage-close-modal", restoreFocus);
    window.addEventListener("resize", position);
    return () => {
      document.removeEventListener("pointerdown", dismiss);
      document.removeEventListener("focusin", dismiss);
      document.removeEventListener("keydown", key, true);
      document.removeEventListener("cage-close-modal", restoreFocus);
      window.removeEventListener("resize", position);
    };
  }, [open, anchorRef]);
  useEffect(() => {
    // The saved records come with whether each file is still there
    // (missing, 已删除), looked at on each reading.
    const refresh = () => {
      api("/browser/files/removed")
        .then((value) => setRemoved(removedLists(value)))
        .catch(() => {});
      return api("/browser/files/saved")
        .then((value) => setSaved(Array.isArray(value) ? value : []))
        .catch(() => {})
        .finally(() => setSavedRead(true));
    };
    refresh();
    window.addEventListener("cage-download-saved", refresh);
    return () => window.removeEventListener("cage-download-saved", refresh);
  }, [open]);
  const hidden = new Set(removed[kind]);
  const items = downloads.filter((item) => !hidden.has(item.id)).map((item) => {
    const local = saved.find((entry) => entry.id === item.id);
    return local
      ? {
          ...item,
          ...local,
          localSaved: true,
          state: "saved",
          retryable: false,
          error: "",
        }
      : item;
  });
  for (const item of saved)
    if (savedDownloadListed(item, desktop) && !hidden.has(item.id) && !items.some((entry) => entry.id === item.id))
      items.push({ ...item, localSaved: true, state: "saved" });
  const list = useRef(null);
  useListMotion(list, items.map((item) => item.id), { rows: (node) => [...node.querySelectorAll(":scope > .browser-download-item")], height: false });
  const finished = items.filter(finishedDownload);
  // Off this list at once; the controller's answer, or its refusal, follows.
  // The files stay where they are.
  const takeOff = async (ids) => {
    setRemoved((previous) => ({ ...previous, [kind]: [...new Set([...previous[kind], ...ids])] }));
    try {
      for (let start = 0; start < ids.length; start += 500)
        setRemoved(removedLists(await api("/browser/files/remove", { target: kind, ids: ids.slice(start, start + 500) })));
    } catch (error) {
      setRemoved((previous) => ({ ...previous, [kind]: previous[kind].filter((id) => !ids.includes(id)) }));
      onStatus?.(error.message, "error");
    }
    // The other lists on this computer read it again.
    window.dispatchEvent(new Event("cage-download-saved"));
  };
  // The removed row's button goes: the focus moves to the next row's, or
  // to 关闭面板 with none left.
  const focusAfterRemoval = (index) => requestAnimationFrame(() => {
    const content = panel.current;
    const buttons = [...(content?.querySelectorAll(".download-remove") || [])];
    (buttons[Math.min(index, buttons.length - 1)] || content?.querySelector(".browser-download-close"))?.focus();
  });
  const failed = items.some((item) => item.state === "failed" || item.openError);
  const ids = items.map((item) => item.id).join("\n");
  const finishedIds = finished.map((item) => item.id).join("\n");
  // The first reading on this computer: what is there already counts as
  // seen. The panel shown: what it lists finished is seen; a download it
  // showed running is seen once shown finished, and finishing after the
  // panel closed it leaves the button's dot.
  useEffect(() => {
    if (!savedRead || (seen !== null && !open)) return;
    const shown = seen === null ? items : finished;
    const all = new Set([...(seen || []), ...shown.map((item) => item.id)]);
    if (seen === null || all.size !== seen.size) setSeen(keepSeen(all));
  }, [savedRead, open, ids, finishedIds]);
  const motion = useDownloadMotion(items);
  const running = items.filter(busyDownload);
  const unseenSaved = Boolean(seen) && items.some((item) => item.state === "saved" && !item.missing && !seen.has(item.id));
  hidesOnClose.current = !always && !downloadButtonShown(items, new Set(items.map((item) => item.id)));
  if (!menu && !always && !downloadButtonShown(items, seen, open)) return null;
  // 打开文件 / 在文件夹中显示 through the app, for a file saved here.
  const revealable = (item) => nativeAvailable() && item.state === "saved" && !item.missing && (!remote || item.localSaved);
  // 另存为… for a saved file, or a browser download whose saving failed.
  const saveable = (item) => !item.missing && (item.state === "saved" || (item.retryable && item.target !== "desktop"));
  const saveAs = async (item) => {
    setRetrying(`save:${item.id}`);
    try {
      await saveDownload(item);
    } catch (error) {
      onStatus(error.message, "error");
    } finally {
      setRetrying("");
    }
  };
  const fileAction = async (item, operation) => {
    try {
      await native("browserDownloadAction", { operation, id: item.id });
    } catch (error) {
      onStatus(error.message, "error");
    }
  };
  const labels = {
    downloading: "正在下载",
    saving: remote ? "正在保存到云端" : "正在保存到本机",
    saved: remote ? "已保存到云端" : "已保存到本机",
    failed: "保存失败",
    canceled: "下载已取消",
  };
  return (
    <>
      <button
        ref={trigger}
        className={
          menu
            ? "browser-menu-item browser-download-button"
            : "icon-button browser-download-button"
        }
        role={menu ? "menuitem" : undefined}
        aria-label={tr(label)}
        aria-haspopup="dialog"
        aria-expanded={open}
        aria-controls={open ? panelId : undefined}
        title={failed ? tr("有下载需要处理，点击查看") : tr("下载文件")}
        onClick={(event) => {
          openedByKeyboard.current = event.detail === 0;
          setOpen((value) => !value);
        }}
      >
        {menu ? <ArrowDownToLine size={16} /> : <>
          {motion.drops > 0 && <span key={motion.drops} className="download-flash" aria-hidden="true" />}
          <DownloadIcon drops={motion.drops} />
          {(running.length > 0 || motion.finishing) &&
            <DownloadRing share={running.length ? downloadShare(running) : 1} leaving={!running.length} />}
        </>}
        {failed && !menu && <span className="browser-download-warning" aria-hidden="true" />}
        {!failed && !menu && !running.length && !motion.finishing && unseenSaved &&
          <span className="browser-download-done" aria-hidden="true" />}
        {/* The list, not the verb: a context key (message-catalog.mjs). */}
        {menu && <span>{tr("下载\u0004列表")}</span>}
      </button>
      {open &&
        createPortal(
          <section
            ref={panel}
            id={panelId}
            className="browser-download-panel"
            role="dialog"
            tabIndex={-1}
            aria-label={tr("下载文件")}
            data-browser-dialog
          >
            <header className="browser-download-heading">
              <h2>{tr("下载\u0004列表")}</h2>
              {/* Every finished row of this list; what runs stays. */}
              <button
                className="browser-download-clear"
                disabled={!finished.length}
                onClick={() => {
                  void takeOff(finished.map((item) => item.id));
                  focusAfterRemoval(0);
                }}
              >
                {tr("清空列表")}
              </button>
              <button
                className="icon-button browser-download-close"
                aria-label={tr("关闭面板")}
                title={tr("关闭下载")}
                onClick={() => {
                  setOpen(false);
                  (anchorRef?.current || trigger.current)?.focus();
                }}
              >
                <X size={17} />
              </button>
            </header>
            <div className="browser-download-list" ref={list}>
              {!items.length && (
                <div className="browser-download-empty">
                  <ArrowDownToLine size={28} />
                  <strong>{tr("暂无下载")}</strong>
                </div>
              )}
              {items.map((item) => (
                <article key={item.id} className="browser-download-item" data-missing={item.missing ? "" : undefined}
                  data-busy={retrying === `save:${item.id}` ? "" : undefined}>
                  <File
                    size={22}
                    className="browser-download-file-icon"
                    aria-hidden="true"
                  />
                  <div className="browser-download-content">
                    {/* A click anywhere on the entry opens the file. */}
                    {revealable(item) ? (
                      <button
                        type="button"
                        className="download-open"
                        title={item.path ? `${item.name}\n${item.path}` : item.name}
                        onClick={() => fileAction(item, "open")}
                      >
                        <strong>{item.name}</strong>
                      </button>
                    ) : (
                      <strong title={item.name}>{item.name}</strong>
                    )}
                    <p className="download-status">
                      <span className="download-state">
                        {item.missing
                          ? tr("已删除")
                          : item.localSaved
                          ? tr("已保存到本机")
                          : labels[item.state] ? tr(labels[item.state]) : tr("状态待确认")}
                        {item.state === "downloading" &&
                          item.totalBytes > 0 &&
                          ` · ${Math.min(100, Math.floor((item.receivedBytes / item.totalBytes) * 100))}%`}
                      </span>
                      {item.path && (
                        <span className="download-path" title={item.path}>
                          {remote
                            ? item.localSaved
                              ? tr("本机：")
                              : tr("云端：")
                            : ""}
                          {item.path}
                        </span>
                      )}
                    </p>
                    {item.state === "downloading" && (
                      <DownloadBar item={item} label={tr("{0} 下载进度", item.name)} />
                    )}
                    {item.error && <p role="status">{item.error}</p>}
                    {item.openError && <p role="status">{item.openError}</p>}
                    {item.retryable && !item.missing && (
                      <div className="download-actions">
                        <button
                          className="download-text-action"
                          disabled={!ready || Boolean(retrying)}
                          onClick={async () => {
                            setRetrying(item.id);
                            try {
                              await api(
                                item.target === "desktop"
                                  ? "/input/files/download-retry"
                                  : "/browser/download-retry",
                                {
                                  id: item.id,
                                  ...(item.target === "desktop"
                                    ? { target: "desktop" }
                                    : {}),
                                },
                              );
                            } catch (error) {
                              onStatus(error.message, "error");
                            } finally {
                              setRetrying("");
                            }
                          }}
                        >
                          {retrying === item.id ? tr("正在重试…") : tr("重试保存")}
                        </button>
                        {item.target !== "desktop" && (
                          <button
                            className="download-text-action"
                            disabled={!ready || Boolean(retrying)}
                            onClick={async () => {
                              setRetrying(`discard:${item.id}`);
                              try {
                                await api("/browser/download-discard", {
                                  id: item.id,
                                });
                              } catch (error) {
                                onStatus(error.message, "error");
                              } finally {
                                setRetrying("");
                              }
                            }}
                          >
                            {retrying === `discard:${item.id}`
                              ? tr("正在丢弃…")
                              : tr("丢弃文件")}
                          </button>
                        )}
                      </div>
                    )}
                  </div>
                  {/* 另存为…, 在文件夹中显示 and 从列表移除 on the right, shown on
                      the entry under the pointer or holding the focus. */}
                  {(saveable(item) || revealable(item) || finishedDownload(item)) && (
                    <div className="download-hover-actions">
                      {saveable(item) && (
                        <button
                          className="icon-button download-save-as"
                          aria-label={tr("另存为…")}
                          title={retrying === `save:${item.id}` ? tr("正在保存…") : tr("另存为…")}
                          aria-busy={retrying === `save:${item.id}` || undefined}
                          disabled={Boolean(retrying)}
                          onClick={() => saveAs(item)}
                        >
                          <Save size={16} />
                        </button>
                      )}
                      {revealable(item) && (
                        <button
                          className="icon-button download-reveal"
                          aria-label={tr("在文件夹中显示")}
                          title={tr("在文件夹中显示")}
                          onClick={() => fileAction(item, "reveal")}
                        >
                          <FolderOpen size={16} />
                        </button>
                      )}
                      {finishedDownload(item) && (
                        <button
                          className="icon-button download-remove"
                          aria-label={tr("从列表移除")}
                          title={tr("从列表移除")}
                          onClick={(event) => {
                            const index = [...panel.current.querySelectorAll(".download-remove")].indexOf(event.currentTarget);
                            void takeOff([item.id]);
                            focusAfterRemoval(index);
                          }}
                        >
                          <X size={14} />
                        </button>
                      )}
                    </div>
                  )}
                </article>
              ))}
            </div>
            {/* Only the app's native bridge opens Save As by itself. */}
            {nativeAvailable() && (
              <footer className="browser-download-footer">
                <label className="popup-menu-switch browser-download-prompt">
                  <span className="browser-download-prompt-copy">
                    <span>{tr("自动另存为")}</span>
                    <small id={`${panelId}-prompt`}>{tr("开启后自动另存为安全的文件类型")}</small>
                  </span>
                  <input
                    type="checkbox"
                    role="switch"
                    aria-label={tr("自动另存为")}
                    aria-describedby={`${panelId}-prompt`}
                    checked={promptOn}
                    onChange={(event) => {
                      try {
                        writeDownloadPrompt(prompt, event.target.checked);
                      } catch {
                        onStatus?.(tr("未能保存界面偏好，请检查本地存储空间。"), "error");
                      }
                    }}
                  />
                </label>
              </footer>
            )}
          </section>,
          document.body,
        )}
    </>
  );
}
