import React, { useContext, useState } from "react";
import { AppWindow, ArrowDownToLine, ArrowLeftRight, Cpu, Download, ExternalLink, Globe2, ListChecks, LogIn, Power, RefreshCw, RotateCcw, RotateCw, ShieldCheck, SlidersHorizontal, Wrench } from "lucide-react";
import { ActionButton, usePhase } from "./action-button";
import { StatusIcon } from "./status-icon";
import { native, nativeAvailable } from "./api";
import { exportDiagnostics } from "./diagnostics.jsx";
import { REPOSITORY } from "./repository.mjs";
import { isRemoteClient } from "./client-context.mjs";
import { localizeBackendMessage } from "./backend-message.mjs";
import { useTranslation } from "./interface-language.mjs";
import { SafetyChecklistContext } from "./safety-message";
import { failureLead } from "./window-failure.mjs";
import { usePrivacyMask } from "./privacy-mask.mjs";
import { TOOL_CANCELED } from "./failure-flows.mjs";
import "./failure-card.css";

// The levels and their circle: 严重 red !, 警告 orange !, 提示 blue i.
const ICON_STATE = { error: "fail", warn: "warn", info: "info" };

function LogIcon() {
  return <svg viewBox="0 0 16 16" width="15" height="15" fill="none" stroke="currentColor" strokeWidth="1.4" strokeLinecap="round" aria-hidden="true">
    <rect x="2.5" y="2" width="11" height="12" rx="2" /><path d="M5 5.5h6M5 8h6M5 10.5h3.5" />
  </svg>;
}

// The tools a failure can offer, by the backend's name (usererror). waits:
// the button spins until the flow ends (or the card goes away with a new
// job); settings: it leaves for a settings page, so the button that carries
// on comes first when the user is back.
const TOOLS = {
  start: { label: "启动环境", icon: <Power size={15} />, busy: "启动中", waits: true },
  stop: { label: "停止环境", icon: <Power size={15} />, busy: "停止中", waits: true },
  restart: { label: "重启环境", icon: <RotateCw size={15} />, busy: "重启中", waits: true },
  "continue-install": { label: "继续安装", icon: <Power size={15} />, busy: "启动中", waits: true },
  diagnostics: { label: "导出诊断包", icon: <ArrowDownToLine size={15} />, busy: "导出中", waits: true },
  log: { label: "操作日志", icon: <LogIcon /> },
  checklist: { label: "查看检查清单", icon: <ListChecks size={15} /> },
  // 设置 › 关于, where the environment components are updated.
  "settings:about": { label: "查看并更新", icon: <RefreshCw size={15} />, settings: true },
  // 更新环境工具 itself, as 设置 › 关于 runs it (failure-flows.mjs).
  "update-tools": { label: "更新环境工具", icon: <RefreshCw size={15} />, busy: "更新中", waits: true },
  "settings:network": { label: "网络与代理", icon: <Globe2 size={15} />, settings: true },
  // 网络与代理 on the Ferry sign-in, and on 更换前置 (ferry-import.jsx).
  "settings:ferry": { label: "登录 Ferry", icon: <LogIn size={15} />, settings: true },
  "settings:ferry-relay": { label: "更换前置", icon: <ArrowLeftRight size={15} />, settings: true },
  "settings:dns": { label: "加密 DNS", icon: <SlidersHorizontal size={15} />, settings: true },
  // The account's card in Claude 账号管理, its 设置 open (main.jsx).
  "account-exit": { label: "账号出口", icon: <SlidersHorizontal size={15} />, settings: true },
  "settings:project": { label: "环境与恢复", icon: <RotateCcw size={15} />, settings: true },
  "settings:resources": { label: "计算资源", icon: <Cpu size={15} />, settings: true },
  reapply: { label: "重新应用", icon: <RefreshCw size={15} />, busy: "应用中", waits: true },
  recheck: { label: "重新检测", icon: <ShieldCheck size={15} />, busy: "检测中", waits: true },
  refresh: { label: "更新订阅", icon: <RefreshCw size={15} />, busy: "更新中", waits: true },
  "refresh-host": { label: "通过主机网络更新", icon: <RefreshCw size={15} />, busy: "更新中", waits: true },
  "refresh-node": { label: "经所选节点更新", icon: <RefreshCw size={15} />, busy: "更新中", waits: true },
  "split-retry": { label: "开启分段传输并重试", icon: <RefreshCw size={15} />, busy: "应用中", waits: true },
  "ferry-restore": { label: "恢复 Ferry 代理链", icon: <RefreshCw size={15} />, busy: "恢复中", waits: true },
  "tls12-retry": { label: "开启兼容模式并继续", icon: <RefreshCw size={15} />, busy: "应用中", waits: true },
  // 出口网卡 back to 自动 (D31): the chosen adapter cannot be used.
  "interface-auto": { label: "改回自动", icon: <RefreshCw size={15} />, busy: "应用中", waits: true },
  "open-desktop": { label: "打开 Claude Desktop", icon: <AppWindow size={15} />, busy: "打开中", waits: true },
  "reopen-desktop": { label: "重新打开", icon: <AppWindow size={15} />, busy: "打开中", waits: true },
  // The account browser or the numbered Desktop that did not open, on its
  // own page (window-failure.mjs).
  "reopen-browser": { label: "重新打开", icon: <Globe2 size={15} />, busy: "打开中", waits: true },
  "reopen-instance": { label: "重新打开", icon: <AppWindow size={15} />, busy: "打开中", waits: true },
  "install-desktop": { label: "安装 Claude Desktop", icon: <Download size={15} />, busy: "安装中", waits: true },
  "update-desktop": { label: "更新 Claude Desktop", icon: <Download size={15} />, busy: "更新中", waits: true },
  "repair-desktop": { label: "修复 Claude Desktop", icon: <Wrench size={15} />, busy: "修复中", waits: true },
  // A plugin desktop application's page names the application (labels).
  "open-app": { label: "打开应用", icon: <AppWindow size={15} />, busy: "打开中", waits: true },
  "install-app": { label: "安装应用", icon: <Download size={15} />, busy: "安装中", waits: true },
  "update-app": { label: "更新应用", icon: <Download size={15} />, busy: "更新中", waits: true },
  "repair-app": { label: "修复应用", icon: <Wrench size={15} />, busy: "修复中", waits: true },
  "retry-update": { label: "重试更新", icon: <RefreshCw size={15} />, busy: "更新中", waits: true },
  releases: { label: "查看新版本", icon: <ExternalLink size={15} /> },
  // Where the installers are, for a file of the App that is missing or
  // damaged. The card opens it itself, on every page.
  "release-page": { label: "打开发布页", icon: <ExternalLink size={15} /> },
  // Fills in both Quad9 addresses and checks again (dns-preset.jsx).
  "dns-quad9": { label: "改用 Quad9", icon: <RefreshCw size={15} />, busy: "检查中", waits: true },
};

// The tools that carry the user's flow on, for ordering after a detour.
const CARRIES_ON = new Set(Object.keys(TOOLS).filter((name) => TOOLS[name].waits && name !== "diagnostics"));

// openReleasePage opens it in the system browser from the App; a client in a
// browser gets a tab.
async function openReleasePage() {
  if (nativeAvailable()) await native("appReference", { kind: "releases" });
  else window.open(`${REPOSITORY}/releases`, "_blank", "noopener,noreferrer");
}

// openOperationLog asks the status bar to open the 操作日志 window.
export function openOperationLog() {
  window.dispatchEvent(new Event("cage-open-operation-log"));
}

function ToolButton({ name, primary, onTool, labels, held = false }) {
  const tr = useTranslation();
  const openChecklist = useContext(SafetyChecklistContext);
  const tool = TOOLS[name] && { ...TOOLS[name], ...(labels[name] ? { label: labels[name] } : {}) };
  const phase = usePhase();
  const run = async () => {
    phase.start();
    try {
      if (name === "diagnostics") {
        // A canceled save dialog is no result.
        if (!(await exportDiagnostics())) return phase.reset();
      } else if ((await onTool(name)) === TOOL_CANCELED) return phase.reset();
      phase.finish(true);
    } catch {
      phase.finish(false);
    }
  };
  if (!tool) return null;
  const label = name === "diagnostics" && isRemoteClient() ? tr("导出服务器诊断包") : tr(tool.label);
  if (!tool.waits) {
    const click = () => {
      if (name === "log") return openOperationLog();
      if (name === "release-page") return void openReleasePage().catch((error) => console.error(error));
      return name === "checklist" && openChecklist ? openChecklist() : onTool(name);
    };
    return <button type="button" className={`failure-tool${primary ? " primary" : ""}`} onClick={click}>
      <span className="failure-tool-icon" aria-hidden="true">{tool.icon}</span>{label}
    </button>;
  }
  // once: the card can outlast what its tool did (an outage's recheck).
  return <ActionButton once className={`failure-tool${primary ? " primary" : ""}`} phase={phase.phase} icon={tool.icon} busyLabel={tr(tool.busy)}
    disabled={held && name !== "diagnostics" && phase.phase === "idle"} onClick={run}>{label}</ActionButton>;
}

// FailureTools are a failure's tool buttons without the card, under a
// failure shown as one line of text (a session that did not open). Only the
// tools onTool runs are offered.
export function FailureTools({ tools = [], onTool, busy = false }) {
  const shown = tools.filter((name) => TOOLS[name]?.waits && name !== "diagnostics");
  if (!shown.length) return null;
  return <span className="failure-tools-inline">
    {shown.map((name) => <ToolButton key={name} name={name} onTool={onTool} labels={{}} held={busy} />)}
  </span>;
}

// localizeFailure translates a failure's text: the backend's templates, then
// the stage of 「卡在{阶段}，…」 and the units of waits (「10 分钟」).
function localizeFailure(text, tr) {
  const stuck = /^卡在(.+?)，(.+)$/.exec(text);
  const out = stuck
    ? tr("卡在{0}，{1}", localizeBackendMessage(stuck[1], tr), localizeBackendMessage(stuck[2], tr))
    : localizeBackendMessage(text, tr);
  return out.replace(/(\d+(?:\.\d+)?) (小时|分钟|分|秒)/g, (_, n, unit) => tr(`{0} ${unit}`, n));
}

// localizeAdvice is the suggestion's translation. One read from joined text
// (failure-text.mjs) has lost its full stop, with which the catalog knows the
// backend's general advice (usererror.Wrap).
function localizeAdvice(text, tr) {
  const plain = localizeFailure(text, tr);
  if (plain !== text) return plain;
  const whole = localizeFailure(text + "。", tr);
  return whole === text + "。" ? text : whole.replace(/[。.]$/, "");
}

// namedReason puts the node in place of 「所选节点」 once translated.
function namedReason(failure, tr) {
  const reason = failure.reason ? localizeFailure(failure.reason, tr) : "";
  if (!failure.subject) return reason;
  return reason.replace(tr("所选节点"), tr("「{0}」", failure.subject));
}

// A note that opens with the card's lead goes on from after it: 「环境组件
// 需要更新，请先保存…」 under 「环境组件需要更新」 reads 「请先保存…」.
export function afterLead(note, lead) {
  if (!lead || !note.startsWith(lead)) return note;
  const rest = note.slice(lead.length).replace(/^[，,。.；;：:\s]+/, "");
  return rest || note;
}

// Keeps a value in parentheses on one line: 「（10 分钟）」.
function Unbroken({ text }) {
  const parts = text.split(/(（[^）]{1,24}）|\([^)]{1,24}\))/);
  return parts.map((part, index) => index % 2 ? <span key={index} className="failure-nowrap">{part}</span> : part);
}

// FailureCard shows a failure in three lines: what failed and why, the
// suggestion (下一步 for a notice), and tool buttons, the suggested one first.
// A state notice (safety-state welcomeNotice) has a note in place of the
// suggestion: the backend's sentence under the state's name, unlabelled.
// Its color follows the level. onTool(name) runs every tool but the log,
// checklist and diagnostics, each carrying the whole flow through; tools
// listed in hide are left out (a page does not offer to open itself).
// After a detour into settings, the button that carries on comes first.
// compact: the in-place variant inside a settings page.
// labels renames a tool where the page calls it otherwise (first run's
// 「网络代理」 step).
// busy: another job runs, or the backend is out of reach: the tools that
// send a request wait (the backend would refuse them); 诊断包, the log, the
// checklist and the settings stay (button audit A4).
// onClose: a card the page lets the user put away (the Desktop page's
// install failure, which shows nowhere else) ends its tools with 关闭, on
// their first line also where they take two.
export function FailureCard({ failure, onTool, hide = [], compact = false, labels = {}, busy = false, onClose }) {
  const tr = useTranslation();
  const masked = usePrivacyMask();
  const [detoured, setDetoured] = useState(false);
  const level = ICON_STATE[failure.level] ? failure.level : "error";
  let tools = (failure.tools || []).filter((name) => TOOLS[name] && !hide.includes(name));
  if (detoured) tools = [...tools.filter((name) => CARRIES_ON.has(name)), ...tools.filter((name) => !CARRIES_ON.has(name))];
  const runTool = (name) => {
    if (TOOLS[name]?.settings) setDetoured(true);
    return onTool?.(name);
  };
  const reason = namedReason(failure, tr);
  const lead = failure.lead && (failureLead(failure, masked, tr) || localizeBackendMessage(failure.lead, tr));
  return <section className={`failure-card${compact ? " compact" : ""}`} data-level={level} role="alert">
    <StatusIcon state={ICON_STATE[level]} size={compact ? 18 : 20} className="failure-card-icon" />
    <p className="failure-card-lead">
      {lead && <b>{lead}</b>}
      {reason && <>{lead ? tr("，") : ""}<Unbroken text={reason} /></>}
      {failure.raw && <span className="failure-card-raw">{tr("（最后一条错误：{0}）", failure.raw)}</span>}
    </p>
    {failure.note && <p className="failure-card-next">{afterLead(localizeFailure(failure.note, tr), lead)}</p>}
    {failure.next && <p className="failure-card-next">
      <span>{tr(level === "info" ? "下一步" : "解决建议")}{tr("：")}</span>{localizeAdvice(failure.next, tr)}
    </p>}
    {(tools.length > 0 || onClose) && <div className="failure-card-tools">
      {tools.length > 0 && <div className="failure-card-steps">
        {tools.map((name, index) => <ToolButton key={name} name={name} primary={index === 0} onTool={runTool} labels={labels} held={busy} />)}
      </div>}
      {onClose && <button type="button" className="failure-tool" onClick={onClose}>{tr("关闭")}</button>}
    </div>}
  </section>;
}
