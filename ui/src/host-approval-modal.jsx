import React, { Fragment, useCallback, useContext, useEffect, useLayoutEffect, useRef, useState } from "react";
import { Check, Copy, FolderOpen, Globe2, Keyboard, Monitor, Puzzle, Server, SquareTerminal } from "lucide-react";
import { api, native, nativeAvailable, writeClipboard } from "./api.js";
import { getClientContext, runtimeURL } from "./client-context.mjs";
import { useTranslation } from "./interface-language.mjs";
import { isMac, isWindows } from "./platform.mjs";
import { Modal } from "./modal";
import { useAccountLocked, useAfterUnlock } from "./account-lock.js";
import { PageLayer, overPage } from "./page-layer.js";
import {
  approvalAllowDelayMs, approvalChannelsForContext, approvalRemainingSeconds, approvalScroll, approvalTimed, approvalWaiting,
  durationParts, fileTexts, isFileRequest, lineCount, payloadText, removeApprovalFromQueue, upsertApprovalQueue,
} from "./host-approval-state.mjs";
import "./host-approval-modal.css";

// Host commands and plugin tools are approved in the Cage lite window
// (upstream 0a89cd51, cbc89a1b, 28fe7ad9, dda5db38, 70de0628), in our modal
// and our words: facts as name and value, no sentences. What the host
// checked is shown in full and as it is: the directory, the command or the
// arguments, standard input, the run options, the text a file tool writes.

const permissionNames = {
  files: ["读写文件", FolderOpen],
  commands: ["运行命令", SquareTerminal],
  screen: ["查看屏幕", Monitor],
  input: ["控制键盘和鼠标", Keyboard],
  network: ["访问网络", Globe2],
};

const writingTools = new Set(["write_local_file", "edit_local_file"]);

function heading(item, tr) {
  const host = item.host_name || tr("远程主机");
  if (item.kind === "command") return item.target === "remote"
    ? [tr("允许在远程主机「{0}」上运行命令？", host), Server, "remote"]
    : [tr("允许 Claude 在这台电脑上运行命令？"), SquareTerminal, ""];
  if (item.target === "remote_to_local") return [tr("允许远程主机「{0}」使用你这台电脑上的插件？", host), Puzzle, "inbound"];
  if (item.target === "remote") return [item.from_view ? tr("允许远程主机「{0}」上的插件页面使用工具？", host) : tr("允许远程主机「{0}」上的 Claude 使用插件？", host), Server, "remote"];
  if (isFileRequest(item)) return [writingTools.has(item.tool) ? tr("允许 Claude 修改这台电脑上的文件？") : tr("允许 Claude 读取这台电脑上的文件？"), FolderOpen, ""];
  return [item.from_view ? tr("允许插件页面使用它的工具？") : tr("允许 Claude 使用这台电脑上的插件？"), Puzzle, ""];
}

// CodeCard shows one text in full: the card grows with it and the dialog's
// body scrolls. counted says how many lines it has, for a question taller
// than the dialog.
function CodeCard({ label, text, counted = false }) {
  const tr = useTranslation();
  const lines = counted ? lineCount(text) : 0;
  const [copied, setCopied] = useState(false);
  useEffect(() => {
    if (!copied) return undefined;
    const timer = setTimeout(() => setCopied(false), 1500);
    return () => clearTimeout(timer);
  }, [copied]);
  return <div className="host-approval-code-card">
    <div className="host-approval-code-bar">
      <span>{label}{lines > 0 && <span className="host-approval-lines"> · {lines === 1 ? tr("1 行") : tr("{0} 行", lines)}</span>}</span>
      {text && <button type="button" className="host-approval-copy" onClick={async () => {
        try { await writeClipboard(text); setCopied(true); } catch { /* copying never stands in the way of an answer */ }
      }}>{copied ? <Check size={12} /> : <Copy size={12} />}<span>{copied ? tr("已复制") : tr("复制")}</span></button>}
    </div>
    {text ? <pre className="host-approval-code"><code>{text}</code></pre> : <div className="host-approval-empty">{tr("无")}</div>}
  </div>;
}

// DenyButton counts down to the moment the request ends on its own. Its width
// is the widest its text gets, so the buttons beside it stay where they are.
function DenyButton({ item, now, disabled, onDeny }) {
  const tr = useTranslation();
  const timed = approvalTimed(item);
  const remaining = approvalRemainingSeconds(item, now);
  const label = timed ? tr("拒绝 · {0} 秒", remaining) : tr("拒绝");
  const widest = timed ? tr("拒绝 · {0} 秒", String(Math.max(remaining, Math.ceil(item.timeout_sec || 0))).replace(/\d/g, "0")) : label;
  return <button type="button" className="host-approval-deny" disabled={disabled} onClick={onDeny}>
    <span className="host-approval-deny-text" aria-hidden="true">{widest}</span>
    <span className="host-approval-deny-text">{label}</span>
  </button>;
}

export function HostApprovalModal({ item, waiting = 0, submitting = false, error = "", onRespond }) {
  const tr = useTranslation();
  const respond = useRef(onRespond);
  respond.current = onRespond;
  const [now, setNow] = useState(() => Date.now());
  const [allowReady, setAllowReady] = useState(false);
  const expired = useRef(false);
  const [title, Icon, tone] = heading(item, tr);
  const permissions = (item.permissions || []).filter((name) => permissionNames[name]);
  const file = isFileRequest(item);
  const text = payloadText(item);
  // Every text is shown in full and the body scrolls as one. When the
  // question is taller than the dialog, the answers that allow wait until it
  // has been read to its end; deny, × and Esc never wait.
  const body = useRef(null);
  const [overflows, setOverflows] = useState(false);
  const [readToEnd, setReadToEnd] = useState(false);
  const measure = useCallback(() => {
    const node = body.current;
    if (!node) return;
    const scroll = approvalScroll(node);
    setOverflows(scroll.overflows);
    if (scroll.atEnd) setReadToEnd(true);
  }, []);
  const shown = JSON.stringify([item.note, text, item.stdin, item.options, item.path, item.summary, fileTexts(item)]);
  useLayoutEffect(() => {
    setReadToEnd(false);
    const node = body.current;
    if (!node) return undefined;
    measure();
    const observer = new ResizeObserver(measure);
    observer.observe(node);
    for (const child of node.children) observer.observe(child);
    return () => observer.disconnect();
  }, [item.id, shown, measure]);
  const allowOpen = allowReady && readToEnd;
  useEffect(() => {
    setAllowReady(false);
    expired.current = false;
    const tick = setInterval(() => setNow(Date.now()), 250);
    const ready = setTimeout(() => setAllowReady(true), approvalAllowDelayMs);
    return () => { clearInterval(tick); clearTimeout(ready); };
  }, [item.id]);
  // At zero the request is refused, once, as the deny button says. That it
  // was the time and not the user is told apart (onRespond's second value).
  useEffect(() => {
    if (!approvalTimed(item) || expired.current || approvalRemainingSeconds(item, now) > 0) return;
    expired.current = true;
    respond.current?.("deny", true);
  }, [item, now]);
  const limit = durationParts(item.time_limit);
  const facts = [
    item.target !== "local" && [tr("远程主机"), item.host_name || tr("远程主机")],
    item.kind === "tool" && [tr("插件"), item.plugin === "commands" ? tr("主机模式") : item.plugin],
    item.kind === "tool" && [tr("工具"), <code key="t">{item.tool}</code>],
    item.from_view && [tr("来源"), tr("插件页面")],
    item.project_name && [tr("项目"), item.project_name],
    item.dir && [tr("目录"), <code key="d">{item.dir}</code>],
    file && [tr("路径"), <code key="p">{item.path}</code>],
    file && item.summary && item.summary !== item.path && [tr("操作"), <code key="s">{item.summary}</code>],
    item.kind === "command" && item.shell && [tr("命令行"), item.shell],
    [tr("运行于"), item.target === "remote" ? tr("远程主机 · 系统账户") : tr("这台电脑 · 当前用户")],
    item.background && [tr("运行方式"), limit ? tr("后台运行 · 最长 {0}", tr(...limit)) : tr("后台运行")],
    permissions.length > 0 && [tr("权限"), <span key="p" className="host-approval-chips">{permissions.map((name) => {
      const [label, PermIcon] = permissionNames[name];
      return <span key={name} className="host-approval-chip"><PermIcon size={12} aria-hidden="true" />{tr(label)}</span>;
    })}</span>],
  ].filter(Boolean);
  const aside = <>
    {waiting > 0 && <span className="host-approval-queue" title={tr("排队中的请求")}>+{waiting}</span>}
    {item.force_ask && <span className="host-approval-chip strong">{tr("每次确认")}</span>}
  </>;
  return <div className="host-approval-layer">
    <Modal
      title={title}
      icon={<span className={`host-approval-badge${tone ? " " + tone : ""}`} aria-hidden="true"><Icon size={17} /></span>}
      aside={aside}
      onClose={submitting ? undefined : () => respond.current?.("deny")}
      scrimCloses={false}
      focusSelf
      closeLabel="拒绝"
      footer={<>
        <DenyButton item={item} now={now} disabled={submitting} onDeny={() => onRespond("deny")} />
        {!item.force_ask && <button type="button" disabled={submitting || !allowOpen} onClick={() => onRespond("always")}>{tr("始终允许")}</button>}
        <button type="button" className="primary" disabled={submitting || !allowOpen} onClick={() => onRespond("once")}>{tr("允许一次")}</button>
      </>}
    >
      <div ref={body} className="modal-body host-approval-body" onScroll={measure} tabIndex={overflows ? 0 : undefined}>
        {item.note && <p className="host-approval-note">{tr(item.note)}</p>}
        <dl className="host-approval-facts">
          {facts.map(([name, value]) => <Fragment key={name}><dt>{name}</dt><dd>{value}</dd></Fragment>)}
        </dl>
        {!file && <CodeCard label={item.kind === "command" ? tr("命令") : tr("参数")} text={text} counted={overflows} />}
        {item.stdin && <CodeCard label={tr("标准输入")} text={item.stdin} counted={overflows} />}
        {item.options && <CodeCard label={tr("运行选项")} text={item.options} counted={overflows} />}
        {fileTexts(item).map(([label, value]) => <CodeCard key={label} label={tr(label)} text={value} counted={overflows} />)}
        {error && <p className="error-message" role="alert">{tr(error)}</p>}
      </div>
    </Modal>
  </div>;
}

// The Windows and Mac windows stay where they are for a question: they are told
// which ones wait, and mark the taskbar button or the Dock icon, or the tray or
// menu bar icon, while the user is elsewhere (WaitingQuestions.cs,
// WaitingQuestions.swift). still: no light or bounce either, only the mark.
const marksWaiting = isWindows || isMac;
function tellWaiting(ids) {
  if (!marksWaiting || !nativeAvailable()) return;
  void native("approvalWaiting", { ids, still: matchMedia("(prefers-reduced-motion: reduce)").matches }).catch(() => {});
}

// The questions come over event streams from this computer and, for a desktop
// window on this computer's environment, from its controller. On Linux the
// window is brought to the front for each new one. A host also says
// there when an answer could not be kept as given ("notice"): onNotice shows it.
// onAnswered hears each answer the host took, with its scope; onUnanswered
// the terminal whose question ran out of time, when the host knows it.
// Under the lock no question shows; one still open shows after unlocking.
export function HostApprovalOverlay({ connectionKey, onNotice, onAnswered, onUnanswered }) {
  const { place } = useContext(PageLayer);
  const locked = useAccountLocked();
  // The lock ends the controller's stream for good: a refused EventSource
  // does not try again.
  const [unlocks, setUnlocks] = useState(0);
  useAfterUnlock(() => setUnlocks((n) => n + 1));
  const [queue, setQueue] = useState([]);
  const [submitting, setSubmitting] = useState("");
  const [error, setError] = useState("");
  const focused = useRef(new Set());
  const notice = useRef(onNotice);
  notice.current = onNotice;
  const answered = useRef(onAnswered);
  answered.current = onAnswered;
  const unanswered = useRef(onUnanswered);
  unanswered.current = onUnanswered;
  // Refused by this window at zero; the host takes that for an answer.
  const outOfTime = useRef(new Set());
  useEffect(() => {
    if (!nativeAvailable()) return undefined;
    const channels = approvalChannelsForContext(getClientContext(), runtimeURL);
    const streams = channels.map((channel) => {
      const stream = new EventSource(channel.eventsUrl);
      stream.addEventListener("request", (event) => {
        let payload;
        try { payload = JSON.parse(event.data); } catch { return; }
        if (!payload?.id) return;
        setQueue((old) => upsertApprovalQueue(old, { ...payload, channel: channel.key, respondPath: channel.respondPath(payload.id) }));
        if (!focused.current.has(payload.id)) {
          focused.current.add(payload.id);
          if (focused.current.size > 64) focused.current.delete(focused.current.values().next().value);
          if (!marksWaiting) void native("focusWindow").catch(() => {});
        }
      });
      stream.addEventListener("resolved", (event) => {
        let payload;
        try { payload = JSON.parse(event.data); } catch { return; }
        if (!payload?.id) return;
        setQueue((old) => removeApprovalFromQueue(old, payload.id));
        setSubmitting((current) => current === payload.id ? "" : current);
        const late = outOfTime.current.delete(payload.id) || payload.reason === "expired";
        if (late && payload.tab_id) unanswered.current?.(payload.tab_id);
      });
      stream.addEventListener("notice", (event) => {
        let payload;
        try { payload = JSON.parse(event.data); } catch { return; }
        if (typeof payload?.text === "string" && payload.text) notice.current?.(payload.text);
      });
      // The host sends its open request again when the stream reconnects.
      stream.addEventListener("error", () => setQueue((old) => old.filter((entry) => entry.channel !== channel.key)));
      return stream;
    });
    return () => { for (const stream of streams) stream.close(); setQueue([]); setSubmitting(""); setError(""); };
  }, [connectionKey, unlocks]);
  const waiting = locked ? "" : queue.map((entry) => entry.id).join("\n");
  const told = useRef("");
  useEffect(() => {
    if (waiting === told.current) return;
    told.current = waiting;
    tellWaiting(waiting ? waiting.split("\n") : []);
  }, [waiting]);
  useEffect(() => {
    // The window forgets what a page said when it navigates, and asks one that
    // stayed in place to say it again (tray-page.js).
    const again = () => { if (told.current) tellWaiting(told.current.split("\n")); };
    window.addEventListener("cage-tray-state", again);
    return () => { window.removeEventListener("cage-tray-state", again); if (told.current) tellWaiting([]); };
  }, []);
  const active = queue[0];
  if (!active || locked) return null;
  const respond = async (scope, late = false) => {
    if (submitting === active.id) return;
    if (late) outOfTime.current.add(active.id);
    setSubmitting(active.id);
    setError("");
    try {
      await api(active.respondPath, { scope });
      setQueue((old) => removeApprovalFromQueue(old, active.id));
      answered.current?.(scope);
    } catch (e) {
      if (e?.status === 404) setQueue((old) => removeApprovalFromQueue(old, active.id));
      else setError(e?.message || "");
    } finally { setSubmitting(""); }
  };
  return overPage(<HostApprovalModal key={active.id} item={active} waiting={approvalWaiting(queue)} submitting={submitting === active.id} error={error} onRespond={respond} />, place);
}
