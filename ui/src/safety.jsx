import React, { useState } from "react";
import {
  ShieldCheck,
  ShieldAlert,
  Check,
  CircleAlert,
  CircleHelp,
  X,
  LoaderCircle,
  ArrowUpRight,
  Copy,
  Settings,
  SlidersHorizontal,
  ChevronDown,
  Play,
} from "lucide-react";
import { writeClipboard } from "./api";
import { Modal } from "./views";
import { DeviceChecks } from "./device-checks";
import { EnvironmentShield } from "./environment-shield";
import { ActionButton } from "./action-button";
import { checkedNetwork, checkNamed } from "./network-pause.mjs";
import { FerryWays } from "./paused-network";
import { dnsFailure, interruptionReason, networkDot, networkState, recheckLine, reportForSharing, stateCheck } from "./safety-state.mjs";
import { openSettingsSection } from "./failure-flows.mjs";
import { udpStateLabel, udpStateReason } from "./udp-state.mjs";
import { anthropicLabel, anthropicReason } from "./anthropic-state.mjs";
import { activeInterfaceLanguage, useTranslation } from "./interface-language.mjs";
import { localizeBackendMessage } from "./backend-message.mjs";

const diagnostics = [
  {
    name: "IP 质量",
    source: "ip.net.coffee",
    url: "https://ip.net.coffee/claude/",
    description: "查看 IP 属性、ASN、信誉评分与网络诊断。",
  },
  {
    name: "浏览器信息",
    source: "fuck-claude.vercel.app",
    url: "https://fuck-claude.vercel.app/",
    description: "查看时区、语言、字体等浏览器信号的社区评估。",
    attribution: "原项目 FuckClaude 由 LinXiaoTao 创建并持续维护。",
    links: [
      { label: "原项目官网", url: "https://fuck-claude.vercel.app/" },
      { label: "开源仓库", url: "https://github.com/LinXiaoTao/FuckClaude" },
      {
        label: "初始提交",
        url: "https://github.com/LinXiaoTao/FuckClaude/commit/420c79bb0531b12ea2788e726ffbf81075111737",
      },
    ],
  },
];

const adviceCheck = (check) => !check.critical && !stateCheck(check);

function InterruptionDetails({ interruption, status, network, clock12Hour, tr }) {
  const next = recheckLine(status, network, { clock12Hour, tr });
  const formatTime = value => new Date(value).toLocaleString(activeInterfaceLanguage());
  return <>
    <p>{interruption.closed_at && <time dateTime={interruption.closed_at}>{formatTime(interruption.closed_at)} · </time>}{interruptionReason(interruption, tr)}</p>
    {interruption.last_error && <p>
      {tr("最近一次检查结果")}{interruption.last_checked_at && <> · <time dateTime={interruption.last_checked_at}>{formatTime(interruption.last_checked_at)}</time></>}
      <br />{localizeBackendMessage(interruption.last_error, tr)}
    </p>}
    {!interruption.reason && !interruption.last_error && status.safety?.gate?.reason &&
      <p>{localizeBackendMessage(status.safety.gate.reason, tr)}</p>}
    {status.job?.running ? <p>{localizeBackendMessage(status.job.message, tr)}</p>
      : next && <p>{next}</p>}
  </>;
}

// onCheck checks the network, or starts the environment for it
// (network-resume.js run); checkSending: it has no answer yet; resumePhase:
// that check's, while it resumes a paused network; pausedNote: when the pause
// began. onPause pauses the network; pausing: that has no answer yet. failed:
// why one of the two was refused; the caller has it, as this window may be
// another by then than the one it was asked for in.
export function SafetyPanel({
  status,
  resumePhase,
  checkSending = false,
  pausedNote,
  clock12Hour = false,
  onClose,
  onSettings,
  onOpenPage,
  onCheck,
  onPause,
  pausing = false,
  failed = "",
  ferry = null,
}) {
  const tr = useTranslation();
  const [error, setError] = useState(""),
    [notice, setNotice] = useState("");
  const network = checkedNetwork(networkState(status), resumePhase === "busy"),
    safety = status.safety || {},
    report = safety.report,
    udpLabel = udpStateLabel(safety.udp, tr),
    anthropic = anthropicLabel(safety.anthropic, tr);
  const busy = Boolean(status.job?.running) || resumePhase === "busy",
    online = network.mode === "open";
  // 加密 DNS 不可用: under its name the failed endpoints with their reasons
  // and the suggestion; the button opens 加密 DNS in 网络与代理 and checks it.
  const dns = network.warning ? dnsFailure(safety.gate, tr) : null;
  const checkDNS = () => {
    onSettings("network");
    openSettingsSection("dns-check");
  };
  const passed =
    report?.checks?.filter((c) => c.critical && c.state === "passed").length ||
    0;
  const total = report?.checks?.filter((c) => c.critical).length || 0;
  const run = () => { setError(""); void onCheck(); };
  const pause = () => { setError(""); void onPause(); };
  const copy = async () => {
    try {
      await writeClipboard(JSON.stringify(reportForSharing(report), null, 2));
      setNotice("已复制报告，不含代理凭据、IP 地址和本机路径");
    } catch {
      setError("无法写入本机剪贴板，请检查浏览器的剪贴板权限。");
    }
  };
  const open = async (url) => {
    if (await onOpenPage(url)) onClose();
  };
  const step = status.job?.running ? localizeBackendMessage(status.job.message, tr) : tr("正在检查…");
  const summaryMessage = busy
    ? step
    : status.network_error
      ? localizeBackendMessage(status.network_error, tr)
      : online
        ? ""
        : safety.error
          ? localizeBackendMessage(safety.error, tr)
          : network.mode === "stopped"
            ? tr(network.ferry?.label || "")
            : safety.gate?.reason
              ? localizeBackendMessage(safety.gate.reason, tr)
              : "";
  return (
    <Modal
      title={tr("网络与隔离检查")}
      wide
      onClose={onClose}
      footer={
        <>
          {busy && <span className="save-note">{step}</span>}
          {(online || network.mode === "checking") && (
            <ActionButton phase={pausing ? "busy" : "idle"} onClick={pause}>
              {network.mode === "checking" ? tr("取消检测并关闭外网") : tr("暂停外网")}
            </ActionButton>
          )}
          {/* While the network is paused another operation is no check of it:
              the button waits for that one. */}
          {network.ferry && ferry ? <FerryWays ferry={ferry} primary /> : <ActionButton once className="primary" phase={busy && !network.paused || checkSending ? "busy" : resumePhase === "done" ? "done" : "idle"}
            icon={network.paused || resumePhase !== "idle" ? <Play size={15} /> : <ShieldCheck size={15} />} busyLabel={tr("检查进行中")}
            disabled={busy && network.paused} title={busy && network.paused ? tr("另一个操作仍在进行") : undefined} onClick={run}>
            {tr(checkNamed(status, network).name)}
          </ActionButton>}
        </>
      }
    >
      <div className="modal-body safety-body">
        <div className={`safety-summary ${networkDot(network)}`}>
          {online && !dns ? (
            <ShieldCheck size={27} />
          ) : network.outage ? (
            <EnvironmentShield outage label={network.label} size={27} />
          ) : network.mode === "checking" ? (
            <LoaderCircle size={27} className="spin" />
          ) : network.paused ? (
            <EnvironmentShield paused label={network.label} size={27} />
          ) : (
            <ShieldAlert size={27} />
          )}
          <div>
            <h3>{tr(network.label)}</h3>
            {status.network_interruption && (network.mode === "closed" || network.mode === "checking") && !status.network_paused
              ? <InterruptionDetails interruption={status.network_interruption} status={status} network={network} clock12Hour={clock12Hour} tr={tr} />
              : dns ? <>
                {/* The reason stands on its own line: capitalized in English. */}
                {dns.reason && <p>{dns.reason.charAt(0).toUpperCase() + dns.reason.slice(1)}</p>}
                <p className="safety-next"><span>{tr("解决建议")}{tr("：")}</span>{dns.next}</p>
              </>
                : network.paused && !busy ? <>
                  {pausedNote && <p>{pausedNote}</p>}
                  {status.network_error && !network.ferry && <p>{localizeBackendMessage(status.network_error, tr)}</p>}
                </>
                  : summaryMessage && <p>{summaryMessage}</p>}
          </div>
          {dns ? <button className="text-button" onClick={checkDNS}>
            <SlidersHorizontal size={15} />
            {tr("检查加密 DNS")}
          </button> : !network.ferry && !status.ferry_managed && <button className="text-button" onClick={() => onSettings("network")}>
            <Settings size={15} />
            {tr("出口规则")}
          </button>}
        </div>
        {(failed || error || notice) && (
          <div
            role="status"
            className={failed || error ? "error-message" : "inline-info"}
          >
            {localizeBackendMessage(failed || error || notice, tr)}
          </div>
        )}
        <div className="safety-section-heading">
          <h4>{tr("关键检查")}</h4>
          <span>{total ? tr("{0} / {1} 通过", (passed), (total)) : tr("尚无检测记录")}</span>
          {report && (
            <button className="text-button" onClick={copy}>
              <Copy size={14} />
              {tr("复制报告")}
            </button>
          )}
        </div>
        {report ? (
          <>
            <p className="safety-timestamp">
              {tr("检测于") + " "}{new Date(report.created_at).toLocaleString(activeInterfaceLanguage())} ·{" "}
              {online ? tr("当前运行实例") : tr("报告不代表当前已放行")}
            </p>
            <div className="safety-checks">
              {report.checks
                .filter((check) => check.critical)
                .map((check) => {
                  const Icon =
                    check.state === "passed"
                      ? Check
                      : check.state === "failed"
                        ? X
                        : CircleHelp;
                  return (
                    <details
                      className={`safety-check ${check.state}`}
                      key={check.id}
                    >
                      <summary>
                        <Icon size={16} />
                        <strong>{localizeBackendMessage(check.title, tr)}</strong>
                        <span>
                          {check.state === "passed"
                            ? tr("通过")
                            : check.state === "failed"
                              ? tr("未通过")
                              : busy && check.checked_at === report.created_at
                                ? tr("待检查")
                                : tr("未知")}
                        </span>
                        <ChevronDown size={14} />
                      </summary>
                      <div>
                        <p>{localizeBackendMessage(check.evidence, tr)}</p>
                        {check.state !== "passed" && check.remedy && (
                          <p className="check-remedy">{localizeBackendMessage(check.remedy, tr)}</p>
                        )}
                      </div>
                    </details>
                  );
                })}
            </div>
            {/* Checks outside 关键检查 that have a result: the row with its
                state only (浏览器语言 · 与出口国家不一致), a warning when it
                does not pass. */}
            {report.checks.some(stateCheck) && (
              <div className="safety-checks">
                {report.checks.filter(stateCheck).map((check) => {
                  const Icon = check.state === "passed" ? Check : CircleAlert;
                  return (
                    <div className={`safety-check ${check.state === "passed" ? "passed" : "warning"}`} key={check.id}>
                      <div className="safety-check-line">
                        <Icon size={16} />
                        <strong>{localizeBackendMessage(check.title, tr)}</strong>
                        <span>{localizeBackendMessage(check.evidence, tr)}</span>
                      </div>
                    </div>
                  );
                })}
              </div>
            )}
          </>
        ) : null}
        <DeviceChecks disabled={busy || !status.vm_running} />
        {(udpLabel || anthropic || report?.checks?.some(adviceCheck)) && (
          <div className="safety-advisories">
            {anthropic && (
              <p>
                {safety.anthropic.state === "reached" ? <Check size={15} /> : safety.anthropic.state === "unreachable" ? <X size={15} className="is-unreachable" /> : <CircleHelp size={15} />}
                <span>
                  <strong>{tr("Anthropic 连接")}{tr("：")}</strong>
                  {[anthropic, anthropicReason(safety.anthropic, tr)].filter(Boolean).join(" · ")}
                </span>
              </p>
            )}
            {udpLabel && (
              <p>
                {safety.udp.state === "open" ? <Check size={15} /> : <CircleHelp size={15} />}
                <span>
                  <strong>{tr("UDP 出站")}{tr("：")}</strong>
                  {[udpLabel, udpStateReason(safety.udp, tr)].filter(Boolean).join(" · ")}
                </span>
              </p>
            )}
            {(report?.checks ?? [])
              .filter(adviceCheck)
              .map((check) => (
                <p key={check.id}>
                  <CircleHelp size={15} />
                  <span>
                    <strong>{localizeBackendMessage(check.title, tr)}{tr("：")}</strong>
                    {localizeBackendMessage(check.evidence, tr)}
                  </span>
                </p>
              ))}
          </div>
        )}
        <div className="safety-section-heading">
          <h4>{tr("社区补充检查")}</h4>
        </div>
        <div className="diagnostic-sites">
          {diagnostics.map((site) => (
            <div key={site.url}>
              <strong>{tr(site.name)}</strong>
              <small>{site.source}</small>
              <button disabled={!online || busy} onClick={() => open(site.url)}>
                {tr("在 Cage lite 中打开")}
                <ArrowUpRight size={14} />
              </button>
              {site.attribution && (
                <div className="safety-scope">
                  <p>{tr(site.attribution)}</p>
                  <div className="safety-sources">
                    {site.links.map((link) => (
                      <button
                        key={link.url}
                        className="text-button"
                        disabled={!online || busy}
                        onClick={() => open(link.url)}
                      >
                        {tr(link.label)}
                        <ArrowUpRight size={12} />
                      </button>
                    ))}
                  </div>
                </div>
              )}
            </div>
          ))}
        </div>
        <details className="safety-scope">
          <summary>{tr("检查范围与来源")}</summary>
          <p>
            {tr("当前版本验证 IPv4 出口，环境公网 IPv6 关闭；UDP 仅在确认由出口节点发出后放行。出口监测约每 30 秒执行；位置来自 IP 数据库，城市判断具有误差。代理自身按目标分流的行为仍需在代理侧约束。")}
          </p>
          <p>
            {tr("报告包含运行时策略和采样证据，不能代替完整虚拟化审计，也不代表平台账号资格或封禁预测。全面检查有效期为 24 小时；控制服务失联后，联网授权最多保留 90 秒。")}
          </p>
          <div className="safety-sources">
            <span>{tr("方法参考")}</span>
            <button
              className="text-button"
              disabled={!online}
              onClick={() =>
                open("https://github.com/YOURSJEYO/claude-switcher")
              }
            >
              claude-switcher
              <ArrowUpRight size={12} />
            </button>
            <button
              className="text-button"
              disabled={!online}
              onClick={() =>
                open("https://github.com/DUNHKpcc/Claude-Guardian")
              }
            >
              Claude-Guardian
              <ArrowUpRight size={12} />
            </button>
          </div>
        </details>
      </div>
    </Modal>
  );
}
