import { MobilePairSettings } from "./mobile-pair-settings";
import { ArchivedSessions } from "./cli-sessions";
import { canArchiveSession, canChangeSettings, canProbeExit, reachable, startRoute } from "./action-availability.mjs";
import { Smartphone } from "lucide-react";
import { PasswordVaultSettings } from "./password-vault";
import { KeyRound } from "lucide-react";
import { InlineSelect } from "./inline-select";
import { LanguageSettings } from "./language-settings";
import { clientKeyboard, getClientContext, isRemoteClient, saveClientKeyboard } from "./client-context.mjs";
import { shortcut, usesControl } from "./platform.mjs";
import React, { useEffect, useMemo, useRef, useState } from "react";
import {
  Bell,
  ChevronDown,
  Globe2,
  Clock3,
  Check,
  RotateCcw,
  ChevronLeft,
  Settings,
  SlidersHorizontal,
  Palette,
  UserRound,
  Archive,
  Info,
} from "lucide-react";
import { api } from "./api";
import { ActionButton, useAction, usePhase } from "./action-button";
import "./settings.css";
import { SafetyMessage } from "./safety-message";
import { FailureCard } from "./failure-card";
import { DNSField, DNSPreset, SettingsDNSCheck } from "./dns-preset";
import { failureOf } from "./failure-text.mjs";
import { autoInterface, reapplyNode, recheckNetwork, restoreFerry, settleJob, waitForJob } from "./failure-flows.mjs";
import { OutboundInterfaceRow } from "./outbound-interface";
import { SettingsSubmitBar } from "./settings-submit-bar";
import { RouteText } from "./route-text";
import { useSidebarEdge } from "./sidebar-edge.mjs";
import { followSaved, pendingSummary, restartTimeChanges, settingChanged, settingsChanged, gpuDisplayOn, withGpuDisplay } from "./settings-pending.mjs";
import { udpStateLabel, udpStateReason } from "./udp-state.mjs";
import { AppearanceSettings } from "./appearance-settings";
import { NotificationSettings } from "./notification-settings";
import { ProxySettings } from "./proxy-settings";
import { ExitPolicyFields } from "./exit-policy";
import { canonicalExitPolicy } from "./safety-state.mjs";
import { AgentAwakeSettings } from "./agent-awake-settings";
import { EnvironmentStorage } from "./environment-storage";
import { EnvironmentCache } from "./environment-cache";
import { EnvironmentDeviceReset } from "./environment-device-reset";
import { ResourceSettings } from "./resources";
import { AccountSettings } from "./account";
import { AboutSettings } from "./about-settings";
import { activeInterfaceLanguage, useTranslation } from "./interface-language.mjs";
import { usePrivacyMask } from "./privacy-mask.mjs";
import { StatusIcon } from "./status-icon";
import { languageExitList } from "./language-exit.mjs";
const sectionGroups = [
  [
    ["account", "账户", UserRound],
    ["vault", "密码保险箱", KeyRound],
    ["archived-sessions", "已归档会话", Archive],
  ],
  [
    ["keyboard", "通用", Settings],
    ["appearance", "外观", Palette],
    ["notifications", "通知", Bell],
    ["mobile", "远程连接", Smartphone],
  ],
  [
    ["network", "网络与代理", Globe2],
    ["region", "时区与语言", Clock3],
    ["project", "环境与恢复", RotateCcw],
    ["about", "关于", Info],
  ],
];
// The settings job this page started and the draft it sent. The page closes
// while the job runs (← leaves at once): opened again before it ends, the
// page shows that draft and 应用中 again and waits for the same job.
let savingJob = null;

const RESTART_CONFIRM = {
  title: "应用设置并重启环境？",
  body: "停止环境时终端里正在运行的命令和 Claude Code 会话、浏览器、编辑器、Claude Desktop 将结束运行，请确认你的工作已保存。",
  confirm: "保存并重启",
};

export function SettingsPanel({
  current,
  status,
  workspace = "",
  onClose,
  onSaved,
  onConfirm,
  initialSection = "keyboard",
  sectionRequest = 0,
  appUpdates,
  // carryOn: the flow a failure card sent the user here from ("start"): the
  // submit button carries it on (保存并启动环境) through onCarryOn.
  carryOn = "",
  onCarryOn,
  // onTool runs a failure card's tool this page does not run itself (启动环境,
  // 重启环境, 更新订阅…) as the workbench does.
  onTool,
  // The workbench's state for action-availability.mjs (main.jsx), the
  // connection's included: every control here asks its rule.
  availability = { job: status?.job, running: Boolean(status?.vm_running), ready: Boolean(status?.ready), storageRecovery: Boolean(status?.storage_recovery?.required) },
}) {
  const tr = useTranslation();
  const [localKeyboard, setLocalKeyboard] = useState(() => clientKeyboard(current.keyboard));
  const [accountDirty, setAccountDirty] = useState(false);
  const [proxyDirty, setProxyDirty] = useState(false);
  // 环境's tabs: 资源 / 清理 / 换机 / 恢复. "project:restore" opens
  // one directly; a storage that needs recovering opens 恢复.
  const [envTab, setEnvTab] = useState(() => (String(initialSection).startsWith("project:") && String(initialSection).split(":")[1]) || (status?.storage_recovery?.required ? "restore" : "resources"));
  // "network:ferry" opens 网络与代理 on the Ferry sign-in (an account's
  // stopped Ferry exit), once: 网络与代理 sets it back to 0 when it has
  // opened it, so coming back to the section later does not open it again.
  const [ferrySignIn, setFerrySignIn] = useState(() => (String(initialSection) === "network:ferry" ? 1 : 0));
  useEffect(() => { if (status?.storage_recovery?.required) setEnvTab("restore"); }, [status?.storage_recovery?.required]);
  const [resumed] = useState(() => (status?.job?.running && savingJob && status.job.id === savingJob.id ? savingJob : null));
  const [draft, setDraft] = useState(() => (resumed ? { ...resumed.draft } : { ...current })),
    [section, setSection] = useState(String(initialSection).split(":")[0]),
    [probe, setProbe] = useState(null),
    [probing, setProbing] = useState(false),
    [probeFailed, setProbeFailed] = useState(false),
    [error, setError] = useState(""),
    [failure, setFailure] = useState(null),
    [staticDraftOffer, setStaticDraftOffer] = useState(false),
    [jobId, setJobId] = useState(() => resumed?.id || ""),
    // A failed save put the draft back to the saved settings: what it tried,
    // for 恢复刚才的修改, and the names 已改回 lists.
    [reverted, setReverted] = useState(null),
    [submitting, setSubmitting] = useState(false);
  // The saved settings reload after every job (main.jsx refreshSettings);
  // what the backend changed by itself follows into the draft.
  const saved = useRef(current);
  useEffect(() => {
    const previous = saved.current;
    saved.current = current;
    if (previous !== current) setDraft((draft) => followSaved(draft, previous, current));
  }, [current]);
  // A node or chain chosen on 网络与代理 and not yet applied (ProxySettings).
  const [proxyPending, setProxyPending] = useState(null);
  // Compute resources changed on 环境与恢复 › 资源 and not yet saved (ResourceSettings).
  const [resourcePending, setResourcePending] = useState(null);
  const savePhase = usePhase();
  useEffect(() => { if (resumed) savePhase.start(); }, []);
  // After a revert the failure and 已改回 come into view: the field that
  // went back may be far above them.
  const failureView = useRef(null);
  useEffect(() => { if (reverted) failureView.current?.scrollIntoView({ block: "nearest", behavior: "smooth" }); }, [reverted]);
  // 加密 DNS, opened by a failure's 「加密 DNS」 button (failure-flows.mjs);
  // the checklist's 检查加密 DNS also checks it (dnsCheckRequest).
  const dnsSection = useRef(null), advancedSection = useRef(null);
  const [dnsCheckRequest, setDNSCheckRequest] = useState(0);
  const sidebar = useRef(null);
  // Counts the ← clicks refused while changes wait; the submit bar flashes.
  const [attention, setAttention] = useState(0);
  useSidebarEdge(sidebar);
  // While 网络与代理 is loading, the sections after the proxy block are
  // hidden (proxy.css): the scroll waits for 加密 DNS to show, up to 5 s.
  const openDNS = () => {
    setSection("network");
    setTimeout(() => {
      if (!dnsSection.current) return;
      if (advancedSection.current) advancedSection.current.open = true;
      dnsSection.current.open = true;
      const until = Date.now() + 5000;
      const reveal = () => {
        const shown = dnsSection.current;
        if (shown?.getClientRects().length) shown.scrollIntoView({ block: "nearest" });
        else if (shown && Date.now() < until) requestAnimationFrame(reveal);
      };
      reveal();
    }, 0);
  };
  useEffect(() => {
    const show = (event) => {
      if (event.detail === "dns" || event.detail === "dns-check") openDNS();
      if (event.detail === "dns-check") setDNSCheckRequest((request) => request + 1);
    };
    window.addEventListener("cage-settings-section", show);
    return () => window.removeEventListener("cage-settings-section", show);
  }, []);
  const changed = settingsChanged(draft, current);
  const environmentChanged = [
    "dns_url",
    "dns_fallback_urls",
    "dns_public_fallback",
    "dns_bootstrap_urls",
    "timezone",
    "locale",
    "browser_language",
    "auto_timezone",
    "auto_language",
    "exit_policy",
    "direct_lan",
  ].some((k) => settingChanged(k, draft, current));
  // Any job, the storage recovery and a backend out of reach hold what this
  // page sends (canChangeSettings), and so does its own probe or save.
  const busy = !canChangeSettings(availability) || probing || submitting || Boolean(jobId);
  const offline = !reachable(availability);
  // Agent 工作时保持唤醒 is for the Mac the virtual machine runs on, in its own window.
  const localMacVM = Boolean(status.local_vm_storage) && !isRemoteClient() && getClientContext().server_platform === "darwin";
  // Project folders of the other guest systems are always read directly.
  const update = (key, value) => {
    setDraft((p) => ({ ...p, [key]: value }));
    if (["dns_url", "dns_fallback_urls", "dns_public_fallback"].includes(key)) setProbe(null);
    setError("");
    setFailure(null);
    setReverted(null);
  };
  // revert: a save that changed nothing failed; the fields go back to the
  // saved settings and the submit bar closes. tried is what it sent.
  const revert = (tried) => {
    const names = pendingSummary(tried, current, null, tr);
    if (!names) return;
    setReverted({ draft: tried, names });
    setDraft({ ...current });
    setProbe(null);
  };
  const restoreTried = () => {
    setDraft({ ...reverted.draft });
    setReverted(null);
    setError("");
    setFailure(null);
  };
  // ‹ leaves for the page settings was opened from.
  const close = async () => {
    if (submitting) return;
    if (status.job?.running && jobId) {
      onClose();
      return;
    }
    // Changes waiting in the submit bar: ← stays and the bar flashes; it
    // leaves after 放弃修改 or the apply; no dialog.
    if (changed || proxyPending || resourcePending) {
      setAttention((n) => n + 1);
      return;
    }
    if (
      (!accountDirty && !proxyDirty) ||
      (await onConfirm({
        title: "放弃尚未保存的修改？",
        body: "设置项修改将被丢弃，并还原为修改前的设置项。",
        confirm: "放弃修改",
      }))
    )
      onClose();
  };
  // carryOnAfter starts the environment when a failed start sent the user
  // here and it is still stopped; the settings page then closes.
  const carryOnAfter = async () => {
    // A start goes as home's would (startRoute): with no proxy yet the page
    // stays, on 网络与代理 (audit C4).
    if (carryOn === "start" && startWay === "network") return setSection("network");
    if (carryOn === "start" && startWay === "start" && onCarryOn && !(await api("/status")).vm_running) await onCarryOn();
    onClose();
  };
  // jobEnded: the page's own job (a save, 恢复并重启) has ended.
  const jobEnded = (job) => {
    setJobId("");
    const tried = savingJob?.id === job.id ? savingJob.draft : draft;
    if (savingJob?.id === job.id) savingJob = null;
    if (job.error || job.canceled) {
      savePhase.finish(false);
      if (job.settings_saved) onSaved();
      // A static IP draft stays: its offer below saves it as it is.
      else if (job.error && job.recovery !== "static-ip-draft-available") revert(tried);
      setStaticDraftOffer(job.recovery === "static-ip-draft-available");
      setError(job.error || job.message);
      setFailure(job.failure || failureOf(job.error));
    } else {
      setStaticDraftOffer(false);
      onSaved();
      // 完成 shows on the button; the page stays, unless a failed flow
      // sent the user here (carryOn), which goes on and closes it.
      const leave = () => { if (carryOn) void carryOnAfter(); };
      if (!savePhase.finish(true, leave)) leave();
    }
  };
  useEffect(() => {
    if (!jobId) return;
    if (status.job?.id === jobId) {
      if (!status.job.running) jobEnded(status.job);
      return;
    }
    if (!status.job?.id) return;
    // Another job shows (a stop replaced it, or the status has not caught up
    // with it yet): the job is read by its id (GET /agent/jobs/{id} keeps
    // the one before), and once it has ended the page lets go of it. It held
    // the fields, the submit bar and 恢复并重启 until settings was opened
    // again (audit A2).
    let live = true;
    api("/agent/jobs/" + encodeURIComponent(jobId)).then(
      (job) => { if (live && job?.id === jobId && !job.running) jobEnded(job); },
      () => {
        if (!live) return;
        setJobId("");
        savePhase.finish(false);
      },
    );
    return () => { live = false; };
  }, [status.job, jobId]);
  // check probes the exit with the draft as it is, unsaved.
  const check = () => probeWith(draft);
  const probeWith = async (value) => {
    setProbing(true);
    setProbeFailed(false);
    setError("");
    setFailure(null);
    try {
      const result = await api("/settings/probe", value);
      setProbe(result);
      if (draft.auto_timezone)
        setDraft((previous) => ({ ...previous, timezone: result.timezone }));
      if (draft.auto_language && result.suggested_locale)
        setDraft((previous) => ({
          ...previous,
          locale: result.suggested_locale,
          browser_language: result.suggested_browser_language,
        }));
      return true;
    } catch (e) {
      setError(e.message);
      setFailure(failureOf(e));
      setProbeFailed(true);
      return false;
    } finally {
      setProbing(false);
    }
  };
  // The failure card's tools on this page. A probe failure is tried again
  // with the draft (the probe takes it unsaved); the rest run as on the
  // workbench, carrying the flow through.
  const settingsTool = async (name) => {
    if (name === "split-retry") {
      const next = { ...draft, tls_client_hello_split: true };
      setDraft(next);
      if (!(await probeWith(next))) throw new Error("probe");
      return;
    }
    if (name === "interface-auto") {
      setDraft({ ...draft, outbound_interface: "" });
      return autoInterface(api);
    }
    if (name === "settings:dns") return openDNS();
    if (name === "settings:network") return setSection("network");
    if (name === "ferry-restore") return restoreFerry(api);
    if (name === "settings:project" || name === "settings:resources") return setSection("project");
    if (name === "reapply") return reapplyNode(api);
    if (name === "recheck") return recheckNetwork(api);
    // A tool nobody runs fails on its button instead of showing 完成.
    if (onTool) return onTool(name);
    throw new Error(name);
  };
  const exitProbe = useAction(check), zoneProbe = useAction(check), languageProbe = useAction(check);
  // edits: the draft to save, when applyAll rebased it on what a node's apply
  // saved meanwhile; else the draft as shown.
  const save = async ({ saveStaticDraft = false, confirmed = false, edits = draft } = {}) => {
    if (busy) return;
    if (saveStaticDraft) {
      if (
        !(await onConfirm({
          title: "离线保存待验证的静态 IP 草稿？",
          body: "仅保存静态 IP 基准，不会放行外网。待代理恢复并通过实时出口、国家与隔离检查后才允许联网。",
          confirm: "保存待验证草稿",
        }))
      )
        return;
    } else if (
      !confirmed &&
      environmentChanged &&
      status.vm_running &&
      !(await onConfirm(RESTART_CONFIRM))
    )
      return;
    setError("");
    setStaticDraftOffer(false);
    setSubmitting(true);
    savePhase.start();
    try {
      const payload = { ...edits };
      delete payload.browser_home_url;
      delete payload.auto_dismiss_host_terminals;
      if (saveStaticDraft) payload.save_static_draft = true;
      const result = await api("/settings", payload);
      savingJob = { id: result.id, draft: edits };
      setJobId(result.id);
      return result.id;
    } catch (e) {
      savePhase.finish(false);
      setError(e.message);
      setFailure(failureOf(e));
      revert(edits);
    } finally {
      setSubmitting(false);
    }
  };
  // The submit bar (settings-submit-bar.jsx): what is pending, and a button
  // named for what it does with the environment as it is.
  const running = Boolean(status.vm_running);
  const restartNeeded = running && (environmentChanged || Boolean(proxyPending?.restart));
  // What 启动环境 would do once this page's own job is done (startRoute, as
  // home, the tray and the veil ask it): 保存并启动环境 and 资源's
  // 立即应用并启动环境 start only when it is "start" (audit C4).
  const startWay = startRoute({ ...availability, running, job: null, startRequest: false });
  const carrying = carryOn === "start" && !running && startWay === "start";
  // Only settings read at the next start changed: 应用并重启 now, or
  // 下次启动生效, which leaves 待重启 in the status bar. Set back to what the
  // environment runs with, they are saved without a restart.
  const deferrable = running && !carrying && !restartNeeded &&
    (Boolean(resourcePending?.restart) || restartTimeChanges(draft, current, status.restart_pending ?? []).length > 0);
  const submitLabel = carrying ? tr("保存并启动环境") : restartNeeded || deferrable ? tr("应用并重启") : running ? tr("应用") : tr("保存");
  const submitBusy = carrying ? tr("启动中") : restartNeeded || deferrable ? tr("应用中") : tr("保存中");
  const submitSummary = pendingSummary(draft, current, proxyPending, tr, resourcePending?.names ?? []);
  // Asked once, before anything is saved: a refusal leaves everything as it
  // was.
  const confirmRestart = () => onConfirm(RESTART_CONFIRM);
  // Resources first (stored, no restart), then the node or chain (it may
  // restart the environment), then the settings; a failed start then
  // carries on (carryOnAfter). later: 下次启动生效.
  const applyAll = async ({ later = false } = {}) => {
    if (busy) return;
    const restartAfter = deferrable && !later;
    const confirmed = (environmentChanged && running) || restartAfter;
    if (confirmed && !(await confirmRestart())) return;
    const alone = !changed && !proxyPending;
    let edits = draft;
    if (resourcePending) {
      if (alone) savePhase.start();
      if (!(await resourcePending.save())) {
        if (alone) savePhase.finish(false);
        return;
      }
      if (alone && !restartAfter) {
        // Opened from a failed start (「保存并启动环境」): start once saved.
        const leave = () => { if (carryOn) void carryOnAfter(); };
        if (!savePhase.finish(true, leave)) leave();
        return;
      }
    }
    if (proxyPending) {
      if (!changed) savePhase.start();
      const ok = await proxyPending.apply();
      if (!ok) {
        if (!changed) savePhase.finish(false);
        return;
      }
      if (!changed && !restartAfter) {
        const leave = () => { if (carryOn) void carryOnAfter(); };
        if (!savePhase.finish(true, leave)) leave();
        return;
      }
      // An exit in another time zone restarted the environment; the
      // settings wait for that start to end.
      await settleJob(api);
      // The apply saved the new node's IP rules (they belong to the node), and
      // this click's draft still holds the old node's: saving it would bind
      // the old node's IPv4 to the new node (cage-ec 12-13). The settings are
      // saved on top of what is saved now: the new node's exit_policy, and
      // what the user did not edit as the backend left it.
      if (changed) {
        const saved = await api("/settings").catch(() => null);
        if (saved) edits = { ...followSaved(draft, current, saved), exit_policy: saved.exit_policy };
      }
    }
    const job = changed ? await save({ confirmed, edits }) : "";
    if (restartAfter) {
      if (changed && !job) return; // the save failed and says so
      try {
        if (job) {
          // The restart replaces the settings job, so the page ends it here
          // rather than waiting to see it in the status.
          const ended = await waitForJob(api, job);
          if (ended?.error || ended?.canceled) return; // its failure shows (job effect)
          setJobId("");
          onSaved();
        }
        await api("/environment/restart", {});
        savePhase.finish(true);
      } catch (e) {
        savePhase.finish(false);
        setError(e.message);
      }
    }
  };
  const undoAll = () => {
    setDraft({ ...current });
    setProbe(null);
    setError("");
    setFailure(null);
    setReverted(null);
    proxyPending?.undo();
    resourcePending?.undo();
  };
  const zones = useMemo(
    () => [
      ...new Set([
        "Etc/UTC",
        current.timezone,
        ...(Intl.supportedValuesOf?.("timeZone") || []),
      ]),
    ],
    [],
  );
  const contentRef = useRef();
  const goToSection = async (target) => {
    const [id, tab] = String(target).split(":");
    if (tab && id === "project") setEnvTab(tab);
    if (id !== section && accountDirty && !(await onConfirm({ title: "放弃尚未保存的修改？", body: "设置项修改将被丢弃，并还原为修改前的设置项。", confirm: "放弃修改" }))) return;
    if (id !== section && proxyDirty && !(await onConfirm({ title: "放弃尚未应用的代理修改？", body: "设置项修改将被丢弃，并还原为修改前的设置项。", confirm: "放弃修改" }))) return;
    // Only once the section is changing: a canceled one opens nothing later.
    if (id === "network" && tab === "ferry") setFerrySignIn((n) => n + 1);
    setSection(id);
  };
  // A link from the status bar while settings are open.
  const firstRequest = useRef(sectionRequest);
  useEffect(() => {
    if (sectionRequest !== firstRequest.current) goToSection(initialSection);
  }, [sectionRequest]);
  useEffect(() => {
    contentRef.current?.scrollTo(0, 0);
  }, [section]);
  const currentLoc = probe || status.location;
  // The privacy mask (#804) also covers the exit shown here.
  const masked = usePrivacyMask();
  // 与出口国家不一致 is about the saved language: not shown while it or
  // 自动语言 waits to be applied.
  const languageExits = settingChanged("auto_language", draft, current) || settingChanged("browser_language", draft, current) ? [] : current.language_exit || [];
  const closeRef = useRef(close);
  closeRef.current = close;
  useEffect(() => {
    const previous = document.activeElement;
    document.getElementById("settings-back")?.focus();
    const dismiss = (event) => {
      // Escape closes one layer: whatever was above settings took it already.
      if (event.defaultPrevented || document.querySelector('[role="dialog"]')) return;
      if (event.type === "cage-close-modal" || event.key === "Escape") {
        event.preventDefault();
        closeRef.current();
      }
    };
    document.addEventListener("keydown", dismiss);
    document.addEventListener("cage-close-modal", dismiss);
    return () => {
      document.removeEventListener("keydown", dismiss);
      document.removeEventListener("cage-close-modal", dismiss);
      previous?.focus?.();
    };
  }, []);
  return (
    <section className="settings-page" aria-label={tr("设置")}>
      <aside ref={sidebar} className="settings-sidebar">
        <button
          id="settings-back"
          className="back-to-workspace"
          aria-label={tr("返回")}
          title={tr("返回")}
          onClick={() => close()}
        >
          <ChevronLeft size={20} />
        </button>
        <h2>{tr("设置")}</h2>
        <nav aria-label={tr("设置分组")}>
          {sectionGroups.map((group, groupIndex) => (
            <div className="settings-nav-group" key={groupIndex}>
              {groupIndex > 0 && <div className="settings-nav-divider" aria-hidden="true" />}
              {group.map(([id, label, Icon]) => (
                <button
                  key={id}
                  className={section === id ? "selected" : ""}
                  aria-current={section === id ? "page" : undefined}
                  onClick={() => goToSection(id)}
                >
                  <Icon size={17} />
                  {tr(label)}
                </button>
              ))}
            </div>
          ))}
        </nav>
      </aside>
      <div className="settings-main">
        <div className={section === "archived-sessions" ? "settings-content settings-content--archives" : section === "account" ? "settings-content settings-content--account" : section === "mobile" ? "settings-content settings-content--remote" : "settings-content"} ref={contentRef}>
          {/* Out of reach (and in the storage recovery, which refuses their
              writes) these wait as well; they sit outside the page's fieldset. */}
          {section === "appearance" && <fieldset className="settings-reach" disabled={offline}><AppearanceSettings /></fieldset>}
          {section === "notifications" && <fieldset className="settings-reach" disabled={Boolean(availability.connectionLost)}><NotificationSettings /></fieldset>}
          {section === "about" && <fieldset className="settings-reach" disabled={Boolean(availability.connectionLost)}><AboutSettings updates={appUpdates} status={status} onConfirm={onConfirm} availability={availability} /></fieldset>}
          {section === "archived-sessions" && <>
            <div className="section-title">
              <h3>{tr("已归档会话")}</h3>
            </div>
            <fieldset className="settings-reach" disabled={offline}><ArchivedSessions ready={status.ready && !busy} canRestore={canArchiveSession(availability)} /></fieldset>
          </>}
          {section === "vault" && <fieldset className="settings-reach" disabled={offline}><PasswordVaultSettings onConfirm={onConfirm} /></fieldset>}
          {/* The account's routes are served in the storage recovery; its
              usage panel is not (offline). */}
          {section === "account" && <fieldset className="settings-reach" disabled={Boolean(availability.connectionLost)}><AccountSettings busy={busy} usageHeld={offline} onDirty={setAccountDirty} onConfirm={onConfirm} /></fieldset>}
          {/* The title and tabs stay usable while a task runs (the status bar
              shows the task); the tabs' own controls wait as before (fieldset below). */}
          {section === "project" && <>
            <div className="section-title">
              <h3>{tr("环境与恢复")}</h3>
            </div>
            <div role="tablist" aria-label={tr("环境与恢复")} className="proxy-tabs env-tabs">
              {[["resources", "资源"], ["clean", "清理"], ["reset", "换机"], ["restore", "恢复"]].map(([id, label]) => (
                <button key={id} type="button" role="tab" aria-selected={envTab === id} disabled={id !== "restore" && Boolean(status.storage_recovery?.required)} onClick={() => setEnvTab(id)}>{tr(label)}</button>
              ))}
            </div>
          </>}
          <fieldset className="settings-fields" disabled={busy && !(section === "project" && status.storage_recovery?.required)}>
            {section === "mobile" && (isRemoteClient()
              ? <section className="section-title"><h3>{tr("连接这台电脑")}</h3><p>{tr("请先切换到这台电脑的本机环境，再生成或管理手机配对码。")}</p></section>
              : <MobilePairSettings onOpenWakeSettings={localMacVM ? () => setSection("keyboard") : undefined} relay={draft.mobile_relay ?? ""} savedRelay={current.mobile_relay ?? ""} onChange={value => update("mobile_relay",value)} onConfirm={onConfirm} />)}
            {section === "network" && (
              <>
                <div className="section-title">
                  <h3>{tr("网络与代理")}</h3>
                </div>
                <ProxySettings
                  availability={availability}
                  ferrySignIn={ferrySignIn}
                  onFerrySignInOpened={() => setFerrySignIn(0)}
                  onTool={settingsTool}
                  onDirty={setProxyDirty}
                  onPending={setProxyPending}
                  autoTimezone={Boolean(current.auto_timezone)}
                  renderExit={(nodeName) => (
                    <div className="settings-card settings-exit-card">
                      <div className="settings-row">
                        <div className="settings-row-copy">
                          <strong>{nodeName ? <RouteText text={nodeName} /> : tr("当前出口")}</strong>
                          <small className="settings-exit-meta">
                            {currentLoc ? (
                              <>
                                {/* The mask hides the address only (12-08). */}
                                <span>{`${currentLoc.country} · ${currentLoc.city}`}</span>
                                {masked ? <span>{tr("IP 已隐藏")}</span> : <code>{currentLoc.ip}</code>}
                                <span>{currentLoc.timezone}</span>
                                <span>{new Date(currentLoc.checked_at).toLocaleTimeString(document.documentElement.lang, { hour: "2-digit", minute: "2-digit" })}</span>
                                {probe && <span className="settings-ok-pill"><Check size={12} />{tr("验证通过")}</span>}
                              </>
                            ) : tr("尚未检查")}
                          </small>
                        </div>
                        <div className="settings-row-control">
                          <ActionButton phase={exitProbe.phase} busyLabel={tr("检测中")} disabled={busy || !canProbeExit(availability)} onClick={exitProbe.run}>
                            {tr("检测出口")}
                          </ActionButton>
                        </div>
                      </div>
                    </div>
                  )}
                  status={status}
                  onConfirm={onConfirm}
                  onApplied={async () => {
                    setProbe(null);
                    const applied = await api("/settings");
                    if (JSON.stringify(canonicalExitPolicy(applied.exit_policy)) !==
                        JSON.stringify(canonicalExitPolicy(current.exit_policy))) {
                      setDraft(previous => ({ ...previous, exit_policy: applied.exit_policy }));
                    }
                    await onSaved();
                  }}
                />
                <details className="settings-disclosure-card settings-advanced" ref={advancedSection}>
                  <summary>
                    <SlidersHorizontal size={15} />
                    <span>{tr("高级")}</span>
                    <small>{tr("IP 变化规则、局域网直连、订阅下载、加密 DNS")}</small>
                    <ChevronDown size={15} className="settings-disclosure-chevron" />
                  </summary>
                  <div className="settings-disclosure-body settings-advanced-body">
                    <section className="network-exit-policy" aria-label={tr("IP 变化规则")}>
                      <ExitPolicyFields
                        value={draft.exit_policy}
                        onChange={(value) => update("exit_policy", value)}
                        observation={probe}
                            busy={busy}
                        probing={probing}
                      />
                    </section>
                    <details className="settings-disclosure-card">
                      <summary>
                        <SlidersHorizontal size={15} />
                        <span>{tr("局域网直连")}</span>
                        <small>{draft.direct_lan || tr("未开启")}</small>
                        <ChevronDown size={15} className="settings-disclosure-chevron" />
                      </summary>
                      <div className="settings-disclosure-body">
                        <label>
                          {tr("局域网网段")}
                          <input
                            value={draft.direct_lan ?? ""}
                            onChange={(e) => update("direct_lan", e.target.value)}
                            spellCheck="false"
                            placeholder="192.168.1.0/24"
                          />
                        </label>
                      </div>
                    </details>
                    <div className="settings-disclosure-card">
                      <label className="settings-switch-row settings-disclosure-switch" title={tr("默认关闭：订阅经电脑本机网络直接下载，不经本机的代理软件。开启后经所选节点下载；还没应用节点时仍经本机网络。Ferry 的订阅始终经前置更新。")}>
                        <SlidersHorizontal size={15} aria-hidden="true" />
                        <span>{tr("经所选节点下载订阅")}</span>
                        <input
                          role="switch"
                          type="checkbox"
                          checked={Boolean(draft.subscriptions_via_node)}
                          onChange={(e) => update("subscriptions_via_node", e.target.checked)}
                        />
                      </label>
                    </div>
                    <div className="settings-disclosure-card">
                      <label className="settings-switch-row settings-disclosure-switch" title={[tr("默认开启。联网检查时同时检测 UDP：检测包经出口节点发出并收到回复后，环境同时使用 TCP 和 UDP，否则只使用 TCP。关闭后始终只使用 TCP。"), draft.udp_off ? "" : udpStateReason(status?.safety?.udp, tr)].filter(Boolean).join("\n")}>
                        <SlidersHorizontal size={15} aria-hidden="true" />
                        <span>{tr("为支持的出口节点启用 UDP")}</span>
                        {!draft.udp_off && udpStateLabel(status?.safety?.udp, tr) ? <small>{udpStateLabel(status.safety.udp, tr)}</small> : null}
                        <input
                          role="switch"
                          type="checkbox"
                          checked={!draft.udp_off}
                          onChange={(e) => update("udp_off", !e.target.checked)}
                        />
                      </label>
                    </div>
                    <details className="settings-disclosure-card" ref={dnsSection}>
                      <summary>
                        <SlidersHorizontal size={15} />
                        <span>{tr("加密 DNS")}</span>
                        <small>{draft.dns_url ? draft.dns_url.replace(/^https?:\/\//, "").split("/")[0] : ""}</small>
                        <ChevronDown size={15} className="settings-disclosure-chevron" />
                      </summary>
                      <div className="settings-disclosure-body">
                        {/* 预设 beside each name and 检查加密 DNS, as on the
                            first run (upstream 9920f8b8). */}
                        <DNSField name={tr("加密 DNS")} preset={<DNSPreset draft={draft} update={update} disabled={busy} />}>
                          <input
                            aria-label={tr("加密 DNS")}
                            value={draft.dns_url}
                            onChange={(e) => update("dns_url", e.target.value)}
                            spellCheck="false"
                          />
                        </DNSField>
                        <DNSField name={tr("备用加密 DNS")} preset={<DNSPreset fallback draft={draft} update={update} disabled={busy} />}>
                          <textarea
                            aria-label={tr("备用加密 DNS")}
                            rows={2}
                            value={(draft.dns_fallback_urls ?? []).join("\n")}
                            onChange={(e) => update("dns_fallback_urls", e.target.value.split(/\r?\n/))}
                            spellCheck="false"
                            placeholder="https://…/dns-query"
                          />
                        </DNSField>
                        <SettingsDNSCheck draft={draft} update={update} disabled={busy} request={dnsCheckRequest} />
                        <label>
                          {tr("节点域名解析（每行一个数字 IP 的 DoH，留空使用默认）")}
                          <textarea
                            rows={2}
                            value={(draft.dns_bootstrap_urls ?? []).join("\n")}
                            onChange={(e) => update("dns_bootstrap_urls", e.target.value.split(/\r?\n/))}
                            spellCheck="false"
                            placeholder="https://223.5.5.5/dns-query"
                          />
                        </label>
                        <div className="settings-card settings-card--nested">
                          <label className="settings-row settings-switch-row" title={tr("业务 DNS、联网检查与内置核心使用同一组端点，均经所选节点发出，按顺序尝试。默认只使用上面的加密 DNS；开启公共 DNS 备用后，查询可能发给第二家服务商。")}>
                            <span className="settings-row-copy">
                              <strong>{tr("以上端点都不可用时改用 Google 公共 DNS（8.8.8.8）")}</strong>
                            </span>
                            <input
                              role="switch"
                              type="checkbox"
                              checked={Boolean(draft.dns_public_fallback)}
                              onChange={(e) => update("dns_public_fallback", e.target.checked)}
                            />
                          </label>
                          <label className="settings-row settings-switch-row" title={tr("默认关闭。仅当所选代理中断 curl 的 TLS 1.3 握手，导致安装或工具下载失败时开启。不影响 APT 下载、浏览或对话。")}>
                            <span className="settings-row-copy">
                              <strong>{tr("安装与工具下载兼容模式（限制 curl 最高使用 TLS 1.2）")}</strong>
                            </span>
                            <input
                              role="switch"
                              type="checkbox"
                              checked={Boolean(draft.install_tls12_compat)}
                              onChange={(e) => update("install_tls12_compat", e.target.checked)}
                            />
                          </label>
                          <label className="settings-row settings-switch-row" title={tr("默认关闭。仅当所选代理链路在 TLS 握手阶段返回 EOF 或间歇性提示“出口待确认”时开启：保留完整后量子加密握手与代理隔离，仅对超过 1000 字节的 TLS ClientHello 分段发送。")}>
                            <span className="settings-row-copy">
                              <strong>{tr("TLS ClientHello 分段传输兼容模式")}</strong>
                            </span>
                            <input
                              role="switch"
                              type="checkbox"
                              checked={Boolean(draft.tls_client_hello_split)}
                              onChange={(e) => update("tls_client_hello_split", e.target.checked)}
                            />
                          </label>
                          <OutboundInterfaceRow value={draft.outbound_interface ?? ""} disabled={busy}
                            onChange={(next) => update("outbound_interface", next)} />
                          <label className="settings-row settings-switch-row" title={tr("默认开启。仅当代理核心经本机网卡连接被拒（如 Windows 错误 10049），而同时绑定该网卡地址能连通时才启用；换网络后重新判定。关闭后始终按原方式绑定网卡。")}>
                            <span className="settings-row-copy">
                              <strong>{tr("网卡绑定兼容模式")}</strong>
                              {!draft.bind_relay_off && draft.bind_relay_active ? <small>{tr("已启用")}</small> : null}
                            </span>
                            <input
                              role="switch"
                              type="checkbox"
                              checked={!draft.bind_relay_off}
                              onChange={(e) => update("bind_relay_off", !e.target.checked)}
                            />
                          </label>
                          <label className="settings-row settings-switch-row" title={tr("默认关闭。开启后，仅当默认的五家位置服务都失败时，经所选节点把已测得的出口 IP 发给 ipinfo.io 查询国家或地区；其结果只用于国家级判断，不用于绑定或核对州、省和城市。")}>
                            <span className="settings-row-copy">
                              <strong>{tr("出口位置查询备用服务 ipinfo.io")}</strong>
                            </span>
                            <input
                              role="switch"
                              type="checkbox"
                              checked={Boolean(draft.location_ipinfo_fallback)}
                              onChange={(e) => update("location_ipinfo_fallback", e.target.checked)}
                            />
                          </label>
                        </div>
                      </div>
                    </details>
                  </div>
                </details>
              </>
            )}
            {section === "region" && (
              <>
                <div className="section-title">
                  <h3>{tr("时区与语言")}</h3>
                </div>
                <div className="settings-card">
                  {/* The label names the switch, not the button before it. */}
                  <label className="settings-row settings-switch-row" htmlFor="settings-auto-timezone">
                    <span className="settings-row-copy">
                      <strong id="settings-auto-timezone-name">{tr("跟随出口 IP 的时区")}</strong>
                    </span>
                    <span className="settings-row-inline">
                      {draft.auto_timezone && (
                        <ActionButton className="quiet-button" phase={zoneProbe.phase} busyLabel={tr("检测中")} onClick={zoneProbe.run} disabled={busy || !canProbeExit(availability)}>
                          {tr("现在检测")}
                        </ActionButton>
                      )}
                      <input
                        id="settings-auto-timezone"
                        aria-labelledby="settings-auto-timezone-name"
                        role="switch"
                        type="checkbox"
                        checked={draft.auto_timezone}
                        onChange={(e) => update("auto_timezone", e.target.checked)}
                      />
                    </span>
                  </label>
                  <div className="settings-row">
                    <div className="settings-row-copy">
                      <strong>{draft.auto_timezone ? tr("将应用的时区") : tr("系统时区")}</strong>
                    </div>
                    <div className="settings-row-control settings-row-control--wide">
                      <InlineSelect editable
                        aria-label={draft.auto_timezone ? tr("将应用的时区") : tr("系统时区")}
                        value={draft.timezone}
                        disabled={draft.auto_timezone}
                        onValueChange={(next) => update("timezone", next)}
                      >
                        {zones.map((zone) => (
                          <option key={zone} value={zone} />
                        ))}
                      </InlineSelect>
                    </div>
                  </div>
                </div>
                <div className="settings-card">
                  <label className="settings-row settings-switch-row" htmlFor="settings-auto-language">
                    <span className="settings-row-copy">
                      <strong id="settings-auto-language-name">{tr("跟随出口地区的语言建议")}</strong>
                      {draft.auto_language && currentLoc?.suggested_locale && (
                        <small>{`${currentLoc.suggested_locale} / ${currentLoc.suggested_browser_language}`}</small>
                      )}
                    </span>
                    <span className="settings-row-inline">
                      {draft.auto_language && (
                        <ActionButton className="quiet-button" phase={languageProbe.phase} busyLabel={tr("检测中")} onClick={languageProbe.run} disabled={busy || !canProbeExit(availability)}>
                          {tr("现在检测")}
                        </ActionButton>
                      )}
                      <input
                        id="settings-auto-language"
                        aria-labelledby="settings-auto-language-name"
                        role="switch"
                        type="checkbox"
                        checked={Boolean(draft.auto_language)}
                        onChange={(e) => update("auto_language", e.target.checked)}
                      />
                    </span>
                  </label>
                  <div className="settings-row">
                    <div className="settings-row-copy">
                      <strong>{tr("系统语言")}</strong>
                    </div>
                    <div className="settings-row-control">
                      <InlineSelect
                        aria-label={tr("系统语言")}
                        value={draft.locale}
                        disabled={draft.auto_language}
                        onValueChange={(next) => update("locale", next)}
                      >
                        {[
                          ["en_US.UTF-8", "English (United States)"],
                          ["zh_CN.UTF-8", "简体中文"],
                          ["zh_TW.UTF-8", "繁體中文"],
                          ["ja_JP.UTF-8", "日本語"],
                          ["de_DE.UTF-8", "Deutsch"],
                          ["fr_FR.UTF-8", "Français"],
                        ].map(([value, label]) => (
                          <option key={value} value={value}>
                            {tr(label)}
                          </option>
                        ))}
                        {![
                          "en_US.UTF-8",
                          "zh_CN.UTF-8",
                          "zh_TW.UTF-8",
                          "ja_JP.UTF-8",
                          "de_DE.UTF-8",
                          "fr_FR.UTF-8",
                        ].includes(draft.locale) && (
                          <option value={draft.locale}>{draft.locale}</option>
                        )}
                      </InlineSelect>
                    </div>
                  </div>
                  <div className="settings-row">
                    <div className="settings-row-copy">
                      <strong>{tr("网页首选语言")}</strong>
                      {/* Judged by the backend on the saved language; the hover
                          list names each exit it does not match. */}
                      {languageExits.length > 0 && (
                        <small className="settings-row-state" title={languageExitList(languageExits, tr, masked, activeInterfaceLanguage())}>
                          <StatusIcon state="warn" size={14} />
                          {tr("与出口国家不一致")}
                        </small>
                      )}
                    </div>
                    <div className="settings-row-control">
                      <InlineSelect
                        aria-label={tr("网页首选语言")}
                        value={draft.browser_language}
                        disabled={draft.auto_language}
                        onValueChange={(next) => update("browser_language", next)}
                      >
                        {[
                          ["en-US", "English (United States)"],
                          ["zh-CN", "简体中文"],
                          ["zh-TW", "繁體中文"],
                          ["ja-JP", "日本語"],
                          ["de-DE", "Deutsch"],
                          ["fr-FR", "Français"],
                        ].map(([value, label]) => (
                          <option key={value} value={value}>
                            {tr(label)}
                          </option>
                        ))}
                        {![
                          "en-US",
                          "zh-CN",
                          "zh-TW",
                          "ja-JP",
                          "de-DE",
                          "fr-FR",
                        ].includes(draft.browser_language) && (
                          <option value={draft.browser_language}>
                            {draft.browser_language}
                          </option>
                        )}
                      </InlineSelect>
                    </div>
                  </div>
                </div>
              </>
            )}
            {section === "keyboard" && (
              <>
                <div className="section-title">
                  <h3>{tr("通用")}</h3>
                </div>
                <div className="settings-card">
                  <LanguageSettings row />
                  <div className="settings-row">
                    <div className="settings-row-copy">
                      <strong>{tr("时间显示格式")}</strong>
                    </div>
                    <div className="settings-segmented" role="group" aria-label={tr("时间显示格式")}>
                      <button
                        type="button"
                        aria-pressed={!draft.clock_12_hour}
                        onClick={() => update("clock_12_hour", false)}
                      >
                        {tr("24 小时制")}
                      </button>
                      <button
                        type="button"
                        aria-pressed={Boolean(draft.clock_12_hour)}
                        onClick={() => update("clock_12_hour", true)}
                      >
                        {tr("12 小时制（AM/PM）")}
                      </button>
                    </div>
                  </div>
                  <div className="settings-row">
                    <div className="settings-row-copy">
                      <strong>{tr("Claude 终端启动命令")}</strong>
                    </div>
                    <div className="settings-row-control settings-row-control--wide">
                      <input
                        className="settings-mono-input"
                        aria-label={tr("Claude 终端启动命令")}
                        value={draft.claude_terminal_command ?? "claude"}
                        onChange={(e) => update("claude_terminal_command", e.target.value)}
                        placeholder="claude"
                        maxLength={4096}
                        spellCheck="false"
                        autoComplete="off"
                      />
                    </div>
                  </div>
                </div>
                <div className="settings-card">
                  {typeof current.balanced_display === "boolean" && <label className="settings-row settings-switch-row" title={tr("降低浏览器和 Claude Desktop 的清晰度，滚动和输入时画质再降低一些；Linux 环境同时减少 Claude Desktop 的动效。")}>
                    <span className="settings-row-copy">
                      <strong>{tr("优先流畅")}</strong>
                      {gpuDisplayOn(draft, current) && <small>{tr("关闭 GPU 加速后，才能更改此设置")}</small>}
                    </span>
                    <input type="checkbox" role="switch" checked={draft.balanced_display && !gpuDisplayOn(draft, current)}
                      disabled={gpuDisplayOn(draft, current)}
                      onChange={(event) => update("balanced_display", event.target.checked)} />
                  </label>}
                  {current.gpu_display_host && !isRemoteClient() && <label className="settings-row settings-switch-row" title={tr("环境里的 OpenGL 经 VirGL 交给这台电脑的显卡。集成显卡使用 Direct3D 12，独立显卡优先使用 Vulkan。")}>
                    <span className="settings-row-copy">
                      <strong>{tr("GPU 加速")}</strong>
                      {current.gpu_display_host !== "ready" && <small>{tr("无可用显卡")}</small>}
                    </span>
                    <input type="checkbox" role="switch" checked={gpuDisplayOn(draft, current)}
                      disabled={current.gpu_display_host !== "ready"}
                      onChange={(event) => {
                        const next = withGpuDisplay(draft, current, event.target.checked);
                        update("gpu_display", next.gpu_display);
                        update("balanced_display", next.balanced_display);
                      }} />
                  </label>}
                  {typeof current.project_file_cache === "boolean" && <label className="settings-row settings-switch-row" title={tr("减少读取项目文件时与本机的往返。在本机上所做的改动最多 20 秒后在环境中可见，也可以在项目栏点“刷新项目文件”立即同步。")}>
                    <span className="settings-row-copy">
                      <strong>{tr("项目文件缓存")}</strong>
                    </span>
                    <input type="checkbox" role="switch" checked={draft.project_file_cache}
                      onChange={(event) => update("project_file_cache", event.target.checked)} />
                  </label>}
                  <label className="settings-row settings-switch-row" title={tr("支持的格式始终自动清理。开启后，无法安全清理的照片和音视频可通过上传和文件剪贴板原样传递，可能保留 GPS 定位、时区和地区元数据。保存后对新的传递生效；共享项目目录始终按原文件读写。")}>
                    <span className="settings-row-copy">
                      <strong>{tr("允许未支持格式原样传递")}</strong>
                    </span>
                    <input type="checkbox" role="switch" checked={Boolean(draft.transfer_allow_unclean)}
                      onChange={(event) => update("transfer_allow_unclean", event.target.checked)} />
                  </label>
                  {localMacVM && <AgentAwakeSettings />}
                </div>
                <h4>{tr("键盘习惯")}</h4>
                <div className="choice-list choice-list--grid">
                  {(usesControl
                    ? [
                        [
                          "native",
                          "环境原生快捷键",
                          "按环境里系统的习惯使用 Control、Command 和其他组合键。",
                        ],
                        [
                          "mac",
                          "Mac 快捷键",
                          "使用 ⌘ 操作网页和编辑器。Linux 环境使用对应的 Ctrl 快捷键。",
                        ],
                      ]
                    : [
                        [
                          "mac",
                          "Mac 快捷键",
                          "使用 ⌘ 操作网页和编辑器。Linux 环境使用对应的 Ctrl 快捷键。",
                        ],
                        [
                          "native",
                          "环境原生快捷键",
                          "按环境里系统的习惯使用 Control、Command 和其他组合键。",
                        ],
                      ]
                  ).map(([value, title, help]) => (
                    <label
                      className={`choice ${(isRemoteClient() ? localKeyboard : draft.keyboard) === value ? "checked" : ""}`}
                      key={value}
                      title={tr(help)}
                    >
                      <input
                        type="radio"
                        name="keyboard"
                        value={value}
                        checked={(isRemoteClient() ? localKeyboard : draft.keyboard) === value}
                        onChange={() => {
                          if (!isRemoteClient()) { update("keyboard", value); return; }
                          try { saveClientKeyboard(value); setLocalKeyboard(value); setError(""); }
                          catch { setError("未能保存本机键盘习惯，请检查本地存储空间。"); }
                        }}
                      />
                      <span>
                        <strong>{tr(title)}</strong>
                      </span>
                    </label>
                  ))}
                </div>
                <h4>{tr("工作台快捷键")}</h4>
                <div className="shortcut-list shortcut-list--grid">
                  {[
                    ["打开项目", "⌘O"],
                    ["新建网页", "⌘T"],
                    ["新建终端", "⌘⇧↵"],
                    ["地址栏", "⌘L"],
                    ["关闭当前标签", "⌘W"],
                    ["切换标签", "⌘1–9"],
                    ["设置", "⌘,"],
                    ["终端复制粘贴", usesControl ? "Ctrl+Shift+C / V" : "⌘C / ⌘V"],
                  ].map(([label, key]) => (
                    <div key={label}>
                      <span>{tr(label)}</span>
                      <kbd>{shortcut(key)}</kbd>
                    </div>
                  ))}
                </div>
              </>
            )}
            {section === "project" && (
              <>
                {/* Every tab stays mounted: an unapplied resource change, a
                    reset in progress or a listed cache keep their state. */}
                <div role="tabpanel" aria-label={tr("资源")} hidden={envTab !== "resources"} className="env-panel">
                  {!status.storage_recovery?.required && <ResourceSettings status={status} onConfirm={onConfirm} onPending={setResourcePending} startWay={startWay} onStartRoute={setSection} />}
                  {status.local_vm_storage && !isRemoteClient() && !status.storage_recovery?.required && <EnvironmentStorage status={status} onConfirm={onConfirm} />}
                </div>
                <div role="tabpanel" aria-label={tr("清理")} hidden={envTab !== "clean"} className="env-panel">
                  {!status.storage_recovery?.required && <EnvironmentCache status={status} onConfirm={onConfirm} />}
                </div>
                <div role="tabpanel" aria-label={tr("换机")} hidden={envTab !== "reset"} className="env-panel">
                  {!status.storage_recovery?.required && (
                    <EnvironmentDeviceReset
                      key={getClientContext().connection_id}
                      status={status}
                      onConfirm={onConfirm}
                      onOpenProxy={() => setSection("network")}
                    />
                  )}
                </div>
                <div role="tabpanel" aria-label={tr("恢复")} hidden={envTab !== "restore"} className="env-panel env-restore">
                  {status.local_vm_storage && !isRemoteClient() && status.storage_recovery?.required && <EnvironmentStorage status={status} onConfirm={onConfirm} />}
                  {status.can_restore && (
                    <div className="settings-card">
                      <div className="settings-row">
                        <div className="settings-row-copy">
                          <strong>{tr("恢复上次保存前的设置")}</strong>
                        </div>
                        <button
                    type="button"
                    disabled={busy}
                    onClick={async () => {
                      if (
                        await onConfirm({
                          title: "恢复上一份配置？",
                          body: "停止环境时终端里正在运行的命令和 Claude Code 会话、浏览器、编辑器、Claude Desktop 将结束运行，请确认你的工作已保存。",
                          confirm: "恢复并重启",
                        })
                      ) {
                        try {
                          const result = await api("/restore", {});
                          setJobId(result.id);
                        } catch (e) {
                          setError(e.message);
                        }
                      }
                    }}
                  >
                    {tr("恢复并重启")}
                  </button>
                      </div>
                    </div>
                  )}
                  {!status.can_restore && !status.storage_recovery?.required && <p className="field-help">{tr("无可恢复项")}</p>}
                </div>
              </>
            )}
          </fieldset>
          <div ref={failureView}>
          {error && failure && <FailureCard compact failure={failure} hide={section === "network" ? ["settings:network"] : []} onTool={settingsTool} busy={busy} />}
          {error && (
            <div role={failure ? undefined : "alert"} className={failure ? "settings-failure-actions" : "error-message"}>
              {!failure && <SafetyMessage message={error} />}
              {reverted && <span className="settings-reverted">{tr("已改回：")}<b>{reverted.names}</b></span>}
              {reverted && (
                <button type="button" className="text-button" disabled={busy} onClick={restoreTried}>
                  {tr("恢复刚才的修改")}
                </button>
              )}
              {probeFailed && (draft.auto_timezone || draft.auto_language) && (
                <button
                  className="text-button"
                  disabled={busy}
                  onClick={() => {
                    setDraft((previous) => ({
                      ...previous,
                      auto_timezone: false,
                      auto_language: false,
                    }));
                    setProbeFailed(false);
                    setError("");
                    setSection("region");
                  }}
                >
                  {tr("手动设置时区和语言")}
                </button>
              )}
              {(staticDraftOffer || probeFailed) &&
                draft.exit_policy?.mode === "static" &&
                Boolean(draft.exit_policy?.ip?.trim()) && (
                  <button
                    className="text-button"
                    disabled={busy}
                    onClick={() => save({ saveStaticDraft: true })}
                  >
                    {tr("离线保存待验证的静态 IP 草稿")}
                  </button>
                )}
            </div>
          )}
          </div>
        </div>
        <SettingsSubmitBar
          open={Boolean(changed || proxyPending || resourcePending)}
          summary={submitSummary}
          label={submitLabel}
          busyLabel={submitBusy}
          phase={savePhase.phase}
          disabled={busy || Boolean(proxyPending && !proxyPending.ready) || resourcePending?.ready === false}
          disabledReason={busy ? tr("另一个操作仍在进行") : proxyPending && !proxyPending.ready ? tr("链式代理还有待选择的节点") : resourcePending?.ready === false ? tr("计算资源超出可调范围") : ""}
          onApply={() => applyAll()}
          secondary={deferrable ? { label: tr("下次启动生效"), onClick: () => applyAll({ later: true }) } : null}
          onUndo={undoAll}
          attention={attention}
        />
      </div>
    </section>
  );
}
