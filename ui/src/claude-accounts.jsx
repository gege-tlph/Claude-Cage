import React, { createContext, useCallback, useContext, useEffect, useId, useMemo, useRef, useState } from "react";
import { Check, Globe2, Layers, Monitor, Pencil, Plus, RefreshCw, SlidersHorizontal, TerminalSquare, Timer, Trash2 } from "lucide-react";
import { Fold } from "./fold";
import { useListMotion } from "./list-motion.mjs";
import { Modal, TerminalView } from "./views";
import { api } from "./api";
import { InlineSelect } from "./inline-select";
import { AddAccountMenu, SchedulingMenu } from "./account-menus";
import { DRAFT_CLOSE_RECOVERY, changeAccountRoute, exitChoices, ferryNode, nodeName, undoAccountDraft, viaChoices, viaForExit, viaUsable } from "./account-exit.mjs";
import { nodeLabel } from "./proxy-route.mjs";
import { waitForJob } from "./failure-flows.mjs";
import { FailureCard } from "./failure-card";
import crabIcon from "./claude-account-crab.svg";
import "./claude-accounts.css";
import { activeInterfaceLanguage, translate, useTranslation } from "./interface-language.mjs";
import { accountEmail, accountName, accountNameOrNumber, accountRedactor, noteDraft, privacyMasked, usePrivacyMask } from "./privacy-mask.mjs";
import { localizeBackendMessage } from "./backend-message.mjs";
import { StatusIcon } from "./status-icon";
import { languageExitRoute } from "./language-exit.mjs";

// Ordinary reads never start an upstream usage query.
export function useClaudeAccounts() {
  const [registry, setRegistry] = useState(null);
  const [error, setError] = useState("");
  const generation = useRef(0);
  const pendingMutation = useRef(0);
  const polling = useRef(false);
  const load = useCallback(async (change, visiblePanel = false) => {
    if (!change && (pendingMutation.current || (visiblePanel && polling.current))) return;
    const request = ++generation.current;
    if (change) pendingMutation.current++;
    else if (visiblePanel) polling.current = true;
    try {
      const value = await api(visiblePanel ? "/claude-accounts?panel=visible" : "/claude-accounts", change);
      if (!Array.isArray(value?.accounts)) throw new Error("无法读取 Claude 账号列表");
      if (generation.current === request) {
        setRegistry(value);
        setError("");
      }
      return value;
    } catch (e) {
      // A change the user is asked about first is not an error
      // (changeAccountRoute, undoAccountDraft).
      if (generation.current === request && e.recovery !== "account-route-confirm" && e.recovery !== DRAFT_CLOSE_RECOVERY) setError(e.message);
      if (change) throw e;
    } finally {
      if (change) pendingMutation.current--;
      else if (visiblePanel) polling.current = false;
    }
  }, []);
  useEffect(() => { load(); return () => { generation.current++; }; }, [load]);
  return { accounts: registry?.accounts ?? null, detected: registry?.detected,
    detectionStatus: registry?.detection_status, detectionError: registry?.detection_error,
    usageRunning: registry?.usage_panel_running, usageUnavailable: registry?.usage_unavailable_reason,
    scheduling: registry?.scheduling || {mode:"balanced",switch_policy:"ask"}, loginNotice: registry?.login_notice, error, load };
}

const statusLabels = {
  pending: "等待登录", ready: "已登录", signed_out: "需要登录",
  duplicate: "账号已在列表中", changed: "登录身份已改变",
};
const localTimestampCache = new Map();
const timeLabel = (seconds) => {
  const lang = activeInterfaceLanguage();
  let formatter = localTimestampCache.get(lang);
  if (!formatter) {
    formatter = new Intl.DateTimeFormat(lang, {
      month: "numeric", day: "numeric", hour: "2-digit", minute: "2-digit",
    });
    localTimestampCache.set(lang, formatter);
  }
  return formatter.format(seconds * 1000);
};

const usageUpdatedAt = (profile) => Math.max(profile.quota?.five_hour?.observed_at || 0,
  profile.quota?.seven_day?.observed_at || 0) || profile.usage_checked_at || 0;
const ageUnit = (elapsed) => elapsed < 3600 ? 60 : elapsed < 86400 ? 3600 : 86400;
function relativeTimeLabel(seconds, now) {
  const elapsed = Math.max(0, now - seconds);
  if (elapsed < 60) return translate("刚刚");
  if (elapsed < 3600) return translate("{0} 分钟前", Math.floor(elapsed / 60));
  if (elapsed < 86400) return translate("{0} 小时前", Math.floor(elapsed / 3600));
  return translate("{0} 天前", Math.floor(elapsed / 86400));
}

const QuotaTime = createContext(0);

// All rows share a clock. Only quota readings subscribe; a tick doesn't render
// the account forms or fetch data. Sleep until the next visible unit changes.
function QuotaClock({ accounts, children }) {
  const [now, setNow] = useState(() => Math.floor(Date.now() / 1000));
  useEffect(() => {
    let timer;
    const update = () => {
      clearTimeout(timer);
      if (document.hidden) return;
      const millis = Date.now();
      const seconds = Math.floor(millis / 1000);
      setNow(seconds);
      let delay = Infinity;
      for (const account of accounts || []) {
        const updated = usageUpdatedAt(account);
        if (updated > 0) {
          const elapsed = Math.max(0, seconds - updated);
          const unit = ageUnit(elapsed);
          delay = Math.min(delay, unit - elapsed % unit);
        }
        for (const window of [account.quota?.five_hour, account.quota?.seven_day]) {
          const left = window?.resets_at - seconds;
          if (left > 0) delay = Math.min(delay, left <= 60 ? 1 : (left - 1) % 60 + 1);
          const seen = window?.observed_at;
          if (window && seen && seen + 901 > seconds) delay = Math.min(delay, seen + 901 - seconds);
        }
      }
      if (Number.isFinite(delay)) timer = setTimeout(update, delay * 1000 - millis % 1000);
    };
    update();
    document.addEventListener("visibilitychange", update);
    return () => { clearTimeout(timer); document.removeEventListener("visibilitychange", update); };
  }, [accounts]);
  return <QuotaTime.Provider value={now}>{children}</QuotaTime.Provider>;
}

function resetCountdown(seconds) {
  if (seconds < 60) return translate("{0} 秒后", seconds);
  const minutes = Math.ceil(seconds / 60);
  if (minutes < 60) return translate("{0} 分钟后", minutes);
  const hours = Math.floor(minutes / 60);
  if (hours < 24) return translate("{0} 小时 {1} 分钟后", hours, minutes % 60);
  return translate("{0} 天 {1} 小时后", Math.floor(hours / 24), hours % 24);
}

const usageLabels = {
  checking: "正在查询额度…", reported: "已获取额度", partial: "本次只返回了部分额度",
  cached: "本次只有缓存读数", unavailable: "本次未返回额度", error: "额度查询失败",
  not_applicable: "当前登录不提供订阅额度",
  identity_changed: "登录身份已改变，本次读数已丢弃", offline: "环境离线，无法查询",
  update_required: "需同步环境组件后才能查询", blocked: "暂时无法查询额度",
  signed_out: "登录后可查询额度", local: "已有会话读数", unknown: "尚未查询额度",
  unverified: "核验失败",
};

// Why a check named no account; the account's state was left as it was.
const usageReasons = {
  not_logged_in: "读到未登录", missing_email: "未读到邮箱", unconfirmed: "复核未通过",
  default_missing: "普通终端登录目录不存在", default_redirected: "普通终端登录指向其他配置",
};

function useUsageCheck(profile, environment, perform, change) {
  const [manual, setManual] = useState(null);
  const check = () => perform(async () => {
    setManual({ state: "checking" });
    try {
      await change(profile.id ? { action: "refresh", id: profile.id } :
        { action: "refresh_default", identity: profile.identity });
      setManual(null);
    } catch (e) {
      setManual({ state: "error", previousCheck: profile.usage_checked_at, previousStatus: profile.usage_status });
      await change(); // A failed identity check can still change which default account the panel should show.
      throw e;
    }
  });
  let state = profile.usage_status || (profile.quota ? "local" : "unknown");
  if (profile.status === "changed" || profile.status === "duplicate") state = "identity_changed";
  if (profile.status === "signed_out" || profile.status === "pending") state = "signed_out";
  if (manual?.state === "error" && manual.previousCheck === profile.usage_checked_at && manual.previousStatus === profile.usage_status) state = "error";
  if (profile.usage_checking || manual?.state === "checking") state = "checking";
  if (environment) state = environment;
  return { state, check };
}

function QuotaWindow({ label, snapshot, state }) {
  const tr = useTranslation();
  const now = useContext(QuotaTime);
  const reset = snapshot?.resets_at;
  const remaining = reset ? reset - now : null;
  const expired = remaining !== null && remaining <= 0;
  const hasReading = Number.isFinite(snapshot?.used_percentage);
  const known = !expired && hasReading;
  const lastSeen = snapshot?.observed_at;
  const stale = known && (!lastSeen || now - lastSeen > 15 * 60 ||
    !["reported", "partial"].includes(state));
  const countdown = expired ? tr("等待更新") : remaining !== null ? resetCountdown(remaining) :
    known ? tr("重置时间未知") : state === "checking" ? tr("查询中") : tr("暂无读数");
  return <div className="claude-quota-row" role="group" aria-label={label + " " + tr("额度")}>
    <span className="claude-quota-period">{label}</span>
    {known
      ? <progress aria-label={label + " " + tr("已用额度")} value={snapshot.used_percentage} max={100} />
      : <span className="claude-quota-unknown" aria-hidden="true" />}
    <div className="claude-quota-reading">
      {stale && <span className="claude-quota-stale" title={lastSeen ? tr("历史读数 · {0}", (timeLabel(lastSeen))) : tr("历史读数")}>{tr("历史读数")}</span>}
      {known && <strong title={lastSeen ? tr("已用额度 · 读取于 {0}", (timeLabel(lastSeen))) : tr("已用额度")}>{snapshot.used_percentage}%</strong>}
      <span className="claude-quota-reset" title={reset ? tr("{0} 重置", (timeLabel(reset))) : tr("尚无重置时间")}>
        {remaining > 0 && <Timer size={12} aria-hidden="true" />}{countdown}
      </span>
    </div>
    {hasReading && (expired || stale || state === "partial") && <small className="claude-quota-history">
      {expired && tr("上次 {0}% ·", (snapshot.used_percentage)) + " "}
      {lastSeen > 0 ? <>{!expired && tr("读取于") + " "}<time dateTime={new Date(lastSeen * 1000).toISOString()}>{timeLabel(lastSeen)}</time></> : tr("读数时间未知")}
    </small>}
  </div>;
}

function ProfileUsage({ quota, state }) {
  return <div className="claude-quota-grid">
    <QuotaWindow label="5h" snapshot={quota?.five_hour} state={state} />
    <QuotaWindow label="7d" snapshot={quota?.seven_day} state={state} />
  </div>;
}

// quiet: the card says the state above already; the note keeps its place.
function UsageNote({ profile, state, quiet = false }) {
  const tr = useTranslation();
  const now = useContext(QuotaTime);
  if (quiet) return <small className="claude-quota-age" />;
  const updated = usageUpdatedAt(profile);
  const label = usageLabels[state] ? tr(usageLabels[state]) : tr("暂无额度信息");
  const reason = state === "unverified" && usageReasons[profile.usage_reason];
  const statusText = reason ? label + " · " + tr(reason) : label;
  return <small className="claude-quota-age" title={updated > 0 ? `${statusText} · ${timeLabel(updated)}` : statusText}>
    {updated > 0 ? <time dateTime={new Date(updated * 1000).toISOString()}>{relativeTimeLabel(updated, now)}</time> : <span>{statusText}</span>}
  </small>;
}

function DetectedProfile({ profile, usageEnvironment, busy, join, perform, change }) {
  const tr = useTranslation();
  const masked = usePrivacyMask();
  const name = accountName({ email: profile.email }, masked);
  const usage = useUsageCheck(profile, usageEnvironment, perform, change);
  return <article className="claude-profile claude-detected" aria-label={name}>
    <div className="claude-profile-heading">
      <span className="claude-profile-avatar" aria-hidden="true"><img src={crabIcon} alt="" /></span>
      <div className="claude-profile-identity">
        <div className="claude-profile-name">
          <h4 title={name}>{name}</h4>
          {profile.plan && <span className="claude-profile-plan">{profile.plan}</span>}
        </div>
        <div className="claude-profile-meta">
          <span className="claude-profile-status">{tr("普通终端 · 已发现，未加入")}</span>
          {profile.organization && !masked && <span className="claude-profile-email" title={profile.organization}>{profile.organization}</span>}
        </div>
      </div>
    </div>
    <ProfileUsage quota={profile.quota} state={usage.state} />
    <div className="claude-profile-actions">
      <button className="quiet-button" disabled={busy} onClick={join}><Plus size={14} />{tr("加入调度")}</button>
      <button className="quiet-button" disabled={busy || !!usageEnvironment || usage.state === "checking"} onClick={usage.check}>
        <RefreshCw size={14} />{tr("检查状态")}</button>
      <UsageNote profile={profile} state={usage.state} />
    </div>
  </article>;
}

// The guest account helper reports configuration conflicts it met while
// preparing this account. Each notice disappears once it is resolved.
const noticeTexts = (tr) => ({
  resource_conflict: [tr("同名配置冲突"), tr("此账号和共享位置各有一份同名内容，两份都已保留。请把此账号中的内容合并到共享文件，再删除此账号中的这一份。")],
  link_conflict: [tr("链接指向共享位置之外"), tr("此账号中的这一项链接到共享位置之外，未作改动。确认不再需要后，删除该链接即可改用共享内容。")],
  memory_conflict: [tr("项目记忆冲突"), tr("项目记忆不一致且无法自动合并，此账号本次使用自己的项目记忆，会话历史也暂不共用。请手动合并两份内容。")],
  memory_merged: [tr("项目记忆已自动合并"), tr("项目记忆已自动合并。此账号原来的内容已另存为带后缀的文件，备份也已保留。")],
  plugins_separate: [tr("插件单独保留"), tr("插件市场来源不同，此账号的插件单独保留。来源一致后会恢复共享。")],
  removal_blocked: [tr("已恢复未确认的删除"), tr("这些条目消失时没有卸载记录，已恢复。如确需删除，请再执行一次删除。")],
  registry_corrupt: [tr("插件登记已重建"), tr("无法读取的插件登记已移到一旁并重新建立。如有插件缺失，请重新安装。")],
  mcp_kept: [tr("已保留此账号的 MCP 服务器"), tr("共享的 MCP 服务器在没有删除记录的情况下消失，已保留此账号中的副本。")],
});

// The item, paths and unrecognized messages come from the environment;
// redact hides account addresses in them while the privacy mask is on.
// A failure on a card, in the three lines of a FailureCard; tools only
// where the card can run them.
function CardFailure({ failure, onTool, busy }) {
  return <div className="claude-profile-failure">
    <FailureCard compact failure={onTool ? failure : { ...failure, tools: [] }} onTool={onTool} busy={busy} />
  </div>;
}

function ProfileNotices({ notices, redact = (text) => text }) {
  const tr = useTranslation();
  if (!notices?.length) return null;
  const texts = noticeTexts(tr);
  return notices.map((notice) => {
    const [title, advice] = texts[notice.kind] || [tr("账号配置提示"), redact(notice.message)];
    return <p className="field-help claude-profile-notice" role="status" key={notice.id}
      title={notice.since ? timeLabel(notice.since) : undefined}>
      <strong>{title}</strong>{notice.item && <>{" · "}<code>{redact(notice.item)}</code></>}
      {notice.local && <><br />{tr("此账号：")}<code>{redact(notice.local)}</code></>}
      {notice.shared && <><br />{tr("共享位置：")}<code>{redact(notice.shared)}</code></>}
      {(advice || notice.message) && <><br />{advice || redact(notice.message)}</>}
    </p>;
  });
}

const accountNumber = number => "#" + String(number).padStart(2, "0");

function accountCaption(profile, masked) {
  const label = accountName(profile, masked);
  // An account browser not yet signed in has its number only.
  return profile.number ? [accountNumber(profile.number), label].filter(Boolean).join(" ") : label;
}

// Asked before the core restarts for an account's route, or before the
// account's Desktop, and its browser, close for it;
// recovery is the backend's question (routeConsent in
// account-exit.mjs).
export const accountRouteDialog = (recovery = "account-route-confirm") => ({
  title: translate("应用账号线路？"),
  body: translate({
    "account-route-confirm-close": "该账号的浏览器和 Desktop 会关闭。",
    "account-route-confirm-restart-close": "代理核心会重启，所有连接会断开。该账号的浏览器和 Desktop 会关闭。",
    "account-route-confirm-close-desktop": "该账号的 Desktop 会关闭。",
    "account-route-confirm-restart-close-desktop": "代理核心会重启，所有连接会断开。该账号的 Desktop 会关闭。",
    // The restored default Desktop runs as the account (review S4).
    "account-route-confirm-close-default": "该账号的浏览器、Desktop 和默认 Desktop 会关闭。",
    "account-route-confirm-restart-close-default": "代理核心会重启，所有连接会断开。该账号的浏览器、Desktop 和默认 Desktop 会关闭。",
    "account-route-confirm-close-desktop-default": "该账号的 Desktop 和默认 Desktop 会关闭。",
    "account-route-confirm-restart-close-desktop-default": "代理核心会重启，所有连接会断开。该账号的 Desktop 和默认 Desktop 会关闭。",
    // The account's own Desktop is the default Desktop.
    "account-route-confirm-close-browser-default": "该账号的浏览器和默认 Desktop 会关闭。",
    "account-route-confirm-restart-close-browser-default": "代理核心会重启，所有连接会断开。该账号的浏览器和默认 Desktop 会关闭。",
    "account-route-confirm-close-default-only": "默认 Desktop 会关闭。",
    "account-route-confirm-restart-close-default-only": "代理核心会重启，所有连接会断开。默认 Desktop 会关闭。",
  }[recovery] || "代理核心会重启，所有连接会断开。"),
  confirm: translate("应用"),
});

// The import of the Desktop's local Code sessions chosen with 更换绑定账号
// (upstream d9349f03) that did not run: a failure in three parts, the
// parts translated here (the card's FailureCard leaves them as they are).
function desktopImportFailure(tr, profile, masked) {
  const email = accountEmail(profile, masked);
  const [reason, next] = {
    login: [tr("原因是导入时 Desktop 或 Code 的登录变了，原会话没有改动"), tr("在 Desktop 中重新登录 {0}", email)],
    owner: [tr("原因是认不出换绑前 Desktop 登录的账号，原会话没有改动"), tr("在 Desktop 中先登录一次换绑前的账号，再登录 {0}", email)],
  }[profile.desktop_import_failure] || [tr("原因未识别，原会话没有改动"), tr("在 Desktop 中重新登录 {0}", email)];
  return { level: "error", lead: tr("导入 Desktop 本地会话失败"), reason, next, tools: ["open-desktop"] };
}

// A Desktop signed in as an identity that is not its account's (upstream
// 3fef1ebc): which card it belongs to, when one does, in three parts.
function desktopConflict(tr, profile, accounts, masked) {
  const failure = (reason, next, tools = []) => ({ level: "error", lead: tr("绑定 Desktop 登录失败"), reason, next, tools });
  const other = profile.desktop_conflict && accounts?.find((a) => a.id === profile.desktop_conflict);
  if (other) {
    const name = accountCaption(other, masked);
    return failure(tr("原因是登录身份已属于「{0}」", name),
      profile.email ? tr("在账号浏览器中换回原账号后重新授权") : tr("在账号浏览器中登录另一个账号后重新授权"));
  }
  // After 更换绑定账号 the Desktop still has the earlier login.
  if (profile.rebound && profile.email) {
    return failure(tr("原因是 Desktop 登录的不是换绑后的账号"), tr("在 Desktop 中退出登录，再登录 {0}", accountEmail(profile, masked)), ["open-desktop"]);
  }
  return profile.email
    ? failure(tr("原因是登录身份不是此账号的"), tr("在账号浏览器中换回原账号后重新授权"))
    : failure(tr("原因是登录身份已属于另一张账号卡片"), tr("在账号浏览器中登录另一个账号后重新授权"));
}

function AccountNameForm({ profile, busy, perform, change }) {
  const tr = useTranslation();
  const [draft, setDraft] = useState(null);
  const saved = profile.name || "";
  const value = draft ?? saved;
  return <form className="claude-account-setting-form" noValidate onSubmit={event => {
    event.preventDefault();
    if (!busy && value.trim() && value !== saved) perform(async () => {
      const accounts = (await change({ action: "update", id: profile.id, name: value }))?.accounts;
      if (!accounts?.some(account => account.id === profile.id && account.name === value)) {
        throw new Error(tr("当前后台没有提供所需功能。请确认应用与后台已完成更新。"));
      }
      setDraft(null);
    });
  }}>
    <label><span>{tr("账号命令名")}</span>
      <input dir="auto" autoCapitalize="none" autoComplete="off" spellCheck={false}
        placeholder="sarah" value={value} readOnly={busy} onChange={event => setDraft(event.target.value)}
        onKeyDown={event => { if (event.key === "Escape" && !busy && !event.nativeEvent.isComposing) { event.preventDefault(); setDraft(null); } }} />
    </label>
    <button type="submit" aria-label={tr("保存名称")} disabled={busy || !value.trim() || value === saved}>{tr("保存")}</button>
  </form>;
}

// 「不用前置」 in the 前置 list; "" there stands for 「未选择」.
const noVia = "none";

function ProfileCard({ proxySources, ferryManaged, ferryVia, desktopNetwork, onFerrySignIn, profile, accounts, browserRunning, importedDesktop, environment, usageEnvironment, busy, active, defaultActive, perform, change, changeRoute, login, rebind, reopenDesktop, cancelDraft, removeAccount, openAccountBrowser, openAccountDesktop, showSettings = false, onSettingsShown }) {
  const tr = useTranslation();
  const masked = usePrivacyMask();
  const [renaming, setRenaming] = useState(false);
  const [configOpen, setConfigOpen] = useState(false);
  // Opened from a failure it opens at once: the scroll below needs its height.
  const [configAtOnce, setConfigAtOnce] = useState(false);
  // A failure's 账号出口 button opens 设置 here, in view.
  const card = useRef(null);
  useEffect(() => {
    if (!showSettings) return;
    setConfigAtOnce(true);
    setConfigOpen(true);
    requestAnimationFrame(() => card.current?.scrollIntoView({ block: "nearest" }));
    onSettingsShown?.();
  }, [showSettings, onSettingsShown]);
  const [label, setLabel] = useState("");
  // The mask closes an open note editor and drops its draft.
  useEffect(() => { if (masked) { setRenaming(false); setLabel(""); } }, [masked]);
  const [group, setGroup] = useState(profile.handoff_group || "");
  useEffect(() => { setGroup(profile.handoff_group || ""); }, [profile.handoff_group]);
  const displayName = accountNameOrNumber(profile, masked);
  const caption = accountCaption(profile, masked);
  const fromTerminal = profile.source === "default";
  const isDraft = !fromTerminal && !profile.email && ["pending", "signed_out", "duplicate"].includes(profile.status);
  const savedLabel = label.trim() || profile.email;
  const usage = useUsageCheck(profile, usageEnvironment, perform, change);
  const codeStatusTitle = profile.code_unlinked ? tr("Code 待授权") : "Code · " + (statusLabels[profile.status] ? tr(statusLabels[profile.status]) : tr("状态未知"));
  const conflict = profile.desktop_status === "identity_conflict";
  // A Code login of another identity waiting for 更换绑定账号.
  const rebindPending = !fromTerminal && profile.status === "changed";
  const desktopStatusTitle = profile.desktop_status === "ready" ? tr("Desktop 已授权")
    : conflict ? tr("Desktop 登录身份不符")
    : profile.desktop_instance_id ? tr("Desktop 待登录") : tr("Desktop 首次使用时授权");
  // The account browser (upstream 3fef1ebc), for every account: the
  // 普通终端 account's and one on the default Desktop in a display of their
  // own (upstream b1b9c671), a manual network's in its numbered Desktop's.
  const canOpenBrowser = Boolean(openAccountBrowser) && desktopNetwork;
  const boundNode = nodeName(proxySources, profile.proxy_node_id) ? profile.proxy_node_id : "";
  const boundFerry = ferryNode(proxySources, boundNode);
  const savedVia = profile.proxy_via_id || "";
  const viaName = viaUsable(proxySources, profile.proxy_node_id, savedVia) ? nodeName(proxySources, savedVia) : "";
  const viaSwitch = useId();
  // The exit a 前置 is being chosen for, not saved yet; null when none is.
  const [choosing, setChoosing] = useState(null);
  const [applying, setApplying] = useState(false);
  useEffect(() => { setChoosing(null); }, [profile.proxy_via_id, profile.proxy_node_id]);
  const exit = choosing ?? boundNode;
  const setRoute = (route) => perform(async () => {
    setApplying(true);
    try { await changeRoute({ action: "update", id: profile.id, ...route }); }
    finally { setApplying(false); }
  });
  const chooseExit = (node) => {
    // Back at the saved exit, its 前置 included: nothing is left to save.
    if (choosing !== null && savedVia && node === boundNode) { setChoosing(null); return; }
    const ferry = !node || ferryNode(proxySources, node);
    // The 前置 stays with the new exit; one that cannot is chosen again
    // before anything is saved.
    if (!ferry && (choosing !== null || savedVia && !viaUsable(proxySources, node, savedVia))) setChoosing(node);
    else setRoute({ proxy_node_id: node });
  };
  // On only once the route is in use: until then the account does not go
  // through the 前置.
  const viaOn = Boolean(savedVia) && choosing === null && !profile.route_pending && !applying;
  const switchVia = () => {
    if (choosing !== null) setChoosing(null);
    else if (viaOn) setRoute({ proxy_node_id: boundNode, proxy_via_id: "" });
    else if (savedVia) setRoute({ proxy_node_id: boundNode, proxy_via_id: savedVia });
    else setChoosing(boundNode);
  };
  // 「不用前置」 saves the exit shown without one, whether or not the saved
  // route is in use.
  const chooseVia = (via) => {
    if (via !== noVia) setRoute({ proxy_node_id: exit, proxy_via_id: via });
    else if (exit === boundNode && !savedVia) setChoosing(null);
    else setRoute({ proxy_node_id: exit, proxy_via_id: "" });
  };
  // The chip names the whole account route: 「香港 01 → VPS 日本」.
  const boundNodeName = useMemo(() => {
    if (!profile.proxy_node_id) return profile.desktop_dedicated_network ? tr("已有手动网络") : "";
    const exit = nodeName(proxySources, profile.proxy_node_id);
    // A Ferry exit kept after this computer was signed out of Ferry.
    if (profile.ferry_exit_off || !exit) return tr(profile.ferry_exit_off ? "Ferry 出口已停用" : "已绑定节点不可用");
    const via = boundFerry ? ferryVia : savedVia ? viaName || tr("前置节点不可用") : "";
    const route = via ? `${via} → ${exit}` : exit;
    return profile.route_pending ? tr("{0}（未应用）", route) : route;
  }, [profile.proxy_node_id, savedVia, profile.desktop_dedicated_network, profile.route_pending, profile.ferry_exit_off, proxySources, boundFerry, ferryVia, viaName, tr]);
  const hasRoutingConfig = Boolean((desktopNetwork && boundNodeName) || profile.handoff_group);
  return <article ref={card} className="claude-profile" aria-label={caption} data-enabled={profile.enabled}>
    <div className="claude-profile-heading">
      <span className="claude-profile-avatar" aria-hidden="true"><img src={crabIcon} alt="" /></span>
      <div className="claude-profile-identity">
        {renaming ? <form className="claude-profile-rename" onSubmit={(e) => {
          e.preventDefault();
          perform(async () => { await change({ action: "update", id: profile.id, label: savedLabel }); setRenaming(false); });
        }}>
          <input autoFocus aria-label={tr("账号备注")} maxLength={64} placeholder={masked ? tr("账号名称") : profile.email || tr("账号名称")} value={label} onChange={(e) => setLabel(e.target.value)} />
          <button disabled={busy || !savedLabel} aria-label={tr("保存备注")}><Check size={15} /></button>
          <button type="button" disabled={busy} onClick={() => setRenaming(false)}>{tr("取消")}</button>
        </form> : <div className="claude-profile-name">
          <h4 title={caption}>{caption}</h4>
          {profile.plan && <span className="claude-profile-plan">{profile.plan}</span>}
          {active > 0 && <span className="claude-profile-active-chip" title={active + " " + tr("个终端仍在运行")}>{active} {tr("运行中")}</span>}
          <button type="button" className="icon-button claude-profile-edit" disabled={busy} aria-label={tr("修改 {0} 的备注", (displayName))}
            title={tr("账号备注")}
            onClick={() => { setLabel(noteDraft(profile, masked)); setRenaming(true); }}><Pencil size={13} /></button>
        </div>}
        <div className="claude-profile-meta">
          <span className="claude-status-pill" data-ready={!profile.code_unlinked && profile.status === "ready"} title={codeStatusTitle}>{profile.code_unlinked ? codeStatusTitle : "Code"}</span>
          <span className="claude-status-pill" data-ready={profile.desktop_status === "ready"} data-conflict={conflict || undefined} title={desktopStatusTitle}>{conflict ? desktopStatusTitle : "Desktop"}</span>
          {browserRunning && <span className="claude-status-pill" data-ready="true">{tr("浏览器运行中")}</span>}
          {!masked && profile.email && (profile.email !== displayName || profile.organization) && <span className="claude-profile-email" title={[profile.email, profile.organization].filter(Boolean).join(" · ")}>
            {[profile.email !== displayName && profile.email, profile.organization].filter(Boolean).join(" · ")}
          </span>}
        </div>
      </div>
      <label className="check-line claude-participation" title={profile.enabled ? tr("参与分配") : tr("仅手动选择")}>
        <input type="checkbox" aria-label={tr("参与自动分配")} checked={profile.enabled} disabled={busy}
          onChange={(e) => { const enabled = e.target.checked; perform(() => change({ action: "update", id: profile.id, enabled })); }} />
        <span className="claude-switch-track" aria-hidden="true" />
      </label>
    </div>
    <p className="claude-profile-command">
      <span>{tr(profile.name ? "终端" : "账号命令名")}</span>
      {profile.name ? <code dir="ltr">cage {profile.name}</code> : <span>{tr("未设置")}</span>}
    </p>
    <ProfileUsage quota={profile.quota} state={usage.state} />
    <Fold open={hasRoutingConfig && !configOpen}>
      <div className="claude-config-chips">
        {desktopNetwork && boundNodeName && (
          <button type="button" className="claude-config-chip" onClick={() => setConfigOpen(true)} title={tr("账号出口")}>
            <Globe2 size={12} /><span>{boundNodeName}</span>
          </button>
        )}
        {profile.handoff_group && (
          <button type="button" className="claude-config-chip" onClick={() => setConfigOpen(true)} title={tr("接续分组")}>
            <Layers size={12} /><span>{profile.handoff_group}</span>
          </button>
        )}
      </div>
    </Fold>
    <Fold open={configOpen} instant={configAtOnce}>
      <div className="claude-profile-config">
        {/* 「单独保存历史」 at the top right, beside what identifies the account. */}
        <div className="claude-profile-config-head">
        <dl className="claude-account-details">
          {!!profile.number && <div><dt>{tr("Cage lite 编号")}</dt><dd><bdi>{accountNumber(profile.number)}</bdi></dd></div>}
          <div><dt>{tr("Cage ID")}</dt><dd><code dir="ltr">{profile.id}</code></dd></div>
          <div><dt>{tr("Claude 邮箱")}</dt><dd>{profile.email ? <bdi>{accountEmail(profile, masked)}</bdi> : "—"}</dd></div>
        </dl>
        {profile.source === "managed" && !profile.code_unlinked && (
          <label className="check-line claude-history-separate"
            title={active > 0 ? tr("请先结束该账号的终端，再切换历史保存方式") : profile.history_isolated ? tr("单独保存历史") : tr("共用历史")}>
            <span>{tr("单独保存历史")}</span>
            <input type="checkbox" role="switch" checked={Boolean(profile.history_isolated)} disabled={busy || !!environment || active > 0}
              onChange={(e) => { const isolated = e.target.checked; perform(() => change({ action: "history", id: profile.id, history_isolated: isolated })); }} />
          </label>
        )}
        </div>
        <AccountNameForm profile={profile} busy={busy} perform={perform} change={change} />
        {desktopNetwork && <div className="claude-config-route">
          <label className="claude-config-field"><span>{tr("账号出口")}</span>
            <InlineSelect aria-label={displayName + " " + tr("的代理节点")}
              value={choosing ?? (profile.proxy_node_id || (profile.desktop_dedicated_network ? "legacy" : ""))} disabled={busy}
              onValueChange={chooseExit}>
              <option value="">{tr("跟随环境出口")}</option>
              {profile.desktop_dedicated_network && <option value="legacy" disabled>{tr("已有手动网络")}</option>}
              {Boolean(profile.proxy_node_id) && !boundNode &&
                <option value={profile.proxy_node_id} disabled>{tr(profile.ferry_exit_off ? "Ferry 出口已停用" : "已绑定节点不可用")}</option>}
              {exitChoices(proxySources, ferryManaged, profile.proxy_node_id).map(source => <optgroup label={source.name} key={source.id}>
                {source.nodes.map(node => <option value={node.id} key={node.id} disabled={Boolean(node.blocked_reason)}>{node.blocked_reason ? tr("{0}（需迁移）", node.name) : nodeLabel(node, tr)}</option>)}
              </optgroup>)}
            </InlineSelect>
            {boundFerry && choosing === null && ferryVia && <small>{tr("经 {0}", ferryVia)}</small>}
          </label>
          {/* One control: the switch sits in the select, which stays (disabled)
              while it is off, so the card keeps its height. */}
          {exit && !ferryNode(proxySources, exit) && <div className="claude-config-field"><label htmlFor={viaSwitch}>{tr("需要前置")}</label>
            <div className="claude-config-via">
              <InlineSelect aria-label={displayName + " " + tr("的前置")} value={choosing === null ? savedVia : ""}
                disabled={busy || choosing === null && !savedVia}
                onValueChange={chooseVia}>
                <option value={noVia}>{tr("不用前置")}</option>
                {(choosing !== null || !savedVia) && <option value="" disabled>{tr("未选择")}</option>}
                {choosing === null && Boolean(savedVia) && !viaName && <option value={savedVia} disabled>{tr("前置节点不可用")}</option>}
                {viaChoices(proxySources, exit).map(source => <optgroup label={source.name} key={source.id}>
                  {source.nodes.map(node => <option value={node.id} key={node.id}>{nodeLabel(node, tr)}</option>)}
                </optgroup>)}
              </InlineSelect>
              <input id={viaSwitch} type="checkbox" role="switch" checked={viaOn} disabled={busy} onChange={switchVia} />
            </div>
          </div>}
          {applying ? <div className="claude-config-pending" role="status"><span>{tr("正在应用…")}</span></div>
            : profile.ferry_exit_off && choosing === null ? <div className="claude-config-pending">
              <span role="status">{tr("Ferry 出口已停用")}</span>
              {onFerrySignIn && <button type="button" disabled={busy} onClick={onFerrySignIn}>{tr("登录 Ferry")}</button>}
            </div>
            : choosing !== null && choosing !== boundNode ? <div className="claude-config-pending">
              <span role="status">{tr("未保存")}</span>
              <button type="button" disabled={busy} onClick={() => setChoosing(null)}>{tr("放弃修改")}</button>
            </div>
            : profile.route_pending && choosing === null ? <div className="claude-config-pending">
              <span role="status">{tr("线路未应用")}</span>
              <button type="button" disabled={busy} onClick={() => setRoute({ proxy_node_id: profile.proxy_node_id, proxy_via_id: savedVia })}>{tr("应用")}</button>
            </div>
            // The backend's judgment for the exit the account's browser goes
            // out through: its own, or the environment's.
            : profile.language_mismatch && choosing === null && <div className="claude-config-pending" title={languageExitRoute(profile.language_mismatch, tr, activeInterfaceLanguage())}>
              <StatusIcon state="warn" size={14} />
              <span role="status">{tr("与出口国家不一致")}</span>
            </div>}
        </div>}
        <form className="claude-account-setting-form" onSubmit={event => { event.preventDefault(); perform(() => change({action:"update",id:profile.id,handoff_group:group})); }}>
          <label><span>{tr("接续分组")}</span><input aria-label={tr("{0} 的接续分组", (displayName))} value={group} maxLength={32} placeholder={tr("未分组，不跨账号接续")} onChange={event => setGroup(event.target.value)} /></label>
          <button disabled={busy || group === (profile.handoff_group || "")}>{tr("保存")}</button>
        </form>
      </div>
    </Fold>
    {!fromTerminal && defaultActive > 0 && <p className="field-help">
      {tr("其中") + " "}{defaultActive}{" " + tr("个工作终端仍使用普通终端的登录。若普通终端已换号，请重新打开这些会话确认身份。")}
    </p>}
    {fromTerminal && ["changed", "signed_out"].includes(profile.status) && <p className="field-help">
      {profile.status === "changed" ? tr("普通终端已换号，此账号暂不参与分配。新身份将单独归档。") : tr("普通终端已退出。要继续使用此账号，请先重新登录原身份。")}
      {active > 0 && " " + tr("原工作终端仍保留首次分配的标签。请重新打开工作会话确认身份。")}
    </p>}
    {/* A Code login of another identity waits for 更换绑定账号 (upstream 1374c0a0). */}
    {rebindPending && <div className="claude-rebind-pending">
      <span role="status">{tr("登录身份已改变")}</span>
      <button type="button" disabled={busy || !!environment || active > 0 || masked}
        title={masked ? tr("关闭隐私打码后可更换") : active > 0 ? tr("请先关闭该账号的终端") : undefined}
        onClick={event => perform(() => rebind(profile, event.currentTarget))}>{tr("更换绑定账号")}</button>
    </div>}
    {profile.status === "duplicate" && <p className="field-help">{tr("同一订阅只参与一次分配。请在此位置登录另一个账号。")}</p>}
    {/* 打开 Claude Desktop is the card's own Claude Desktop button, offered
        once: under the first of the two failures. */}
    {conflict && <CardFailure failure={desktopConflict(tr, profile, accounts, masked)}
      onTool={openAccountDesktop && (() => perform(() => openAccountDesktop(profile)))} busy={busy || !!environment} />}
    {profile.desktop_import_failure && <CardFailure failure={desktopImportFailure(tr, profile, masked)}
      onTool={!conflict && openAccountDesktop ? () => perform(() => openAccountDesktop(profile)) : undefined} busy={busy || !!environment} />}
    {/* Imported after the Desktop window listed its sessions: it shows them once reopened. */}
    {importedDesktop && reopenDesktop && <div className="claude-rebind-pending">
      <span role="status">{tr("已导入 {0} 条本地 Code 会话", importedDesktop.imported_sessions)}</span>
      <button type="button" disabled={busy || !!environment}
        onClick={event => perform(() => reopenDesktop(importedDesktop, event.currentTarget))}>{tr("重新打开 Desktop")}</button>
    </div>}
    <ProfileNotices notices={profile.notices} redact={accountRedactor({ accounts }, masked)} />
    <div className="claude-profile-actions">
      {fromTerminal ? <span className="claude-profile-source">{tr("普通终端账号")}</span> :
        // The sign-in opens in the account's own browser where the
        // environment has them, made for it if needed (upstream b1b9c671).
        <button className="quiet-button" disabled={busy || !!environment || active > 0} onClick={() => perform(() => login(profile.id))}>
          <TerminalSquare size={14} />{profile.status === "ready" || profile.status === "changed" ? tr("重新授权 Code") : tr("授权 Code")}</button>}
      {canOpenBrowser && <button className="quiet-button" disabled={busy || !!environment} onClick={() => perform(() => openAccountBrowser(profile))}>
        <Globe2 size={14} />{tr("账号浏览器")}</button>}
      {/* The account's own Desktop (upstream baf4ff158), named as 打开 ▾ names it. */}
      {openAccountDesktop && <button className="quiet-button" disabled={busy || !!environment} title={tr("打开 Desktop")}
        onClick={() => perform(() => openAccountDesktop(profile))}>
        <Monitor size={14} />Claude Desktop</button>}
      <button className="quiet-button" disabled={busy || !!usageEnvironment || profile.code_unlinked || usage.state === "checking"} onClick={usage.check}>
        <RefreshCw size={14} className={usage.state === "checking" ? "spin" : undefined} />{tr("检查状态")}</button>
      <button type="button" className={`quiet-button claude-config-toggle ${configOpen ? "open" : ""}`} aria-expanded={configOpen} onClick={() => { setConfigAtOnce(false); setConfigOpen(!configOpen); }}>
        <SlidersHorizontal size={13} />{tr("设置")}
        {hasRoutingConfig && <i className="claude-config-dot" aria-hidden="true" />}
      </button>
      <UsageNote profile={profile} state={usage.state} quiet={rebindPending} />
      {isDraft ? (
        !active && <button className="text-button" disabled={busy} onClick={() => perform(() => cancelDraft(profile))}>{tr("撤销添加")}</button>
      ) : (
        <button
          type="button"
          className="icon-button claude-profile-delete"
          disabled={busy || active > 0}
          aria-label={tr("删除账号")}
          title={active > 0 ? tr("请先关闭该账号的终端，再删除账号") : tr("删除账号")}
          onClick={(event) => perform(() => removeAccount(profile, event.currentTarget))}
        >
          <Trash2 size={14} />
        </button>
      )}
    </div>
  </article>;
}

export function ClaudeAccountsPanel({ proxySources, ferryManaged = false, ferryVia = "", desktopNetwork, store, running, environmentBusy, tabs, login, enrollmentID, returnToLogin, cancelLogin, onConfirm, openAccountBrowser, openAccountDesktop, reopenImportedDesktop, runningDesktops, onLoginTab, onLoginFailure, onStatus, terminalVisible, onFerrySignIn, settingsOf = "", onSettingsShown }) {
  const tr = useTranslation();
  const masked = usePrivacyMask();
  const { accounts, detected, detectionStatus, detectionError, loginNotice, usageRunning, usageUnavailable, load, error } = store;
  const redact = useMemo(() => accountRedactor({ accounts, detected }, masked), [accounts, detected, masked]);
  const [busy, setBusy] = useState(false);
  // One toolbar menu at a time: { kind: "scheduling" | "add", anchor }.
  const [menu, setMenu] = useState(null);
  // The list keeps room for its scrollbar on the right: the toolbar above
  // keeps the same, so both end where the cards do (--claude-list-gutter).
  const listRef = useRef(null);
  const [listGutter, setListGutter] = useState(0);
  useListMotion(listRef, (accounts || []).map((account) => account.id),
    { rows: (node) => [...node.querySelectorAll(":scope > .claude-profile:not(.claude-detected)")], height: false });
  useEffect(() => {
    const list = listRef.current;
    if (!list || typeof ResizeObserver === "undefined") return;
    const measure = () => setListGutter(Math.max(0, list.offsetWidth - list.clientWidth));
    const observer = new ResizeObserver(measure);
    observer.observe(list);
    measure();
    return () => observer.disconnect();
  }, []);
  const [openLoginTerminal, setOpenLoginTerminal] = useState("");
  const [node, setNode] = useState("");
  // null: 「需要前置」 off; "": on, nothing chosen yet.
  const [via, setVia] = useState(null);
  const exitChoice = Boolean(desktopNetwork && proxySources.length);
  const [requestingUsage, setRequestingUsage] = useState(false);
  const [actionError, setActionError] = useState("");
  const visibleProfiles = useMemo(() => detected ? [detected, ...(accounts || [])] : accounts, [accounts, detected]);
  const environment = !running || detectionStatus === "offline" ? "offline" :
    detectionStatus === "update_required" ? "update_required" : "";
  const usageEnvironment = environment || (usageUnavailable ? "blocked" : "");
  const checking = !usageEnvironment && (usageRunning || visibleProfiles?.some((profile) => profile.usage_checking));
  // The running display of an account's browser; the 普通终端 account without
  // a network of its own has 普通终端's.
  const browserOf = (profile) => profile.browser_profile
    ? runningDesktops?.get(profile.browser_instance_id || profile.desktop_instance_id)
    : [...(runningDesktops?.values() || [])].find((item) => item.terminal_browser && item.account_id === profile.id);
  const activeCounts = useMemo(() => {
    const counts = new Map();
    for (const tab of tabs) {
      if (!tab.claude_account_id || tab.closed) continue;
      const count = counts.get(tab.claude_account_id) || { all: 0, fromDefault: 0 };
      count.all++;
      if (tab.claude_account_source === "default") count.fromDefault++;
      counts.set(tab.claude_account_id, count);
    }
    return counts;
  }, [tabs]);
  useEffect(() => {
    let requested = false, mounted = true;
    const openPanel = () => {
      if (requested || document.hidden) return;
      requested = true;
      setRequestingUsage(running);
      if (running) {
        load({ action: "usage_panel" })
          .catch(() => {})
          .finally(() => { if (mounted) setRequestingUsage(false); });
      } else load();
    };
    openPanel();
    document.addEventListener("visibilitychange", openPanel);
    return () => { mounted = false; document.removeEventListener("visibilitychange", openPanel); };
  }, [load, running]);
  useEffect(() => {
    const timer = setInterval(() => { if (!document.hidden) load(undefined, true); }, checking ? 2000 : 12000);
    return () => clearInterval(timer);
  }, [load, checking]);
  const perform = async (operation) => {
    if (busy) return;
    setBusy(true);
    setActionError("");
    try { await operation(); }
    catch (e) { setActionError(e.message); }
    finally { setBusy(false); }
  };
  const addDisabled = busy || !!enrollmentID || environmentBusy || !!environment;
  // The add menu must not come back by itself when adding is possible again.
  useEffect(() => {
    if (addDisabled) setMenu(current => current?.kind === "add" ? null : current);
  }, [addDisabled]);
  const toggleMenu = (kind, event) => {
    const anchor = event.currentTarget;
    setMenu(current => current?.kind === kind ? null : { kind, anchor });
  };
  const closeMenu = useCallback(() => setMenu(null), []);
  const changeRoute = async (input) => {
    try {
      await changeAccountRoute({
        send: load,
        confirm: (recovery) => onConfirm(accountRouteDialog(recovery)),
        waitJob: (id) => waitForJob(api, id),
      }, input);
    } finally {
      await load(); // Shows whether the route is in.
    }
  };
  const startLogin = () => {
    setMenu(null);
    perform(() => login(undefined, exitChoice ? node : "", exitChoice && node && !ferryNode(proxySources, node) ? via || "" : ""));
  };
  // 添加账号 → 账号浏览器 (upstream 3fef1ebc, version A of the mock-up): a new
  // account on the chosen route, exit and 前置, that opens its own browser
  // before it signs in. Named by its number until it signs in.
  const startBrowser = () => {
    setMenu(null);
    const exit = exitChoice ? node : "";
    perform(async () => {
      let entry = null;
      try {
        const done = await changeAccountRoute({
          send: async (input) => (entry = await api("/claude-account-browsers", input)),
          confirm: (recovery) => onConfirm(accountRouteDialog(recovery)),
          waitJob: (id) => waitForJob(api, id),
        }, { proxy_node_id: exit, ...(exit && !ferryNode(proxySources, exit) ? { proxy_via_id: via || "" } : {}) });
        if (!done) entry = null;
      } finally {
        await load();
      }
      if (entry) await openAccountBrowser(entry);
    });
  };
  // 撤销添加 while the draft's browser or Desktop runs closes them first,
  // once the user agreed in its one question (live test 12-13).
  const cancelDraft = async (profile) => {
    const last = accounts.length === 1;
    const unit = runningDesktops?.get(profile.desktop_instance_id || profile.id);
    const closes = !unit ? "" : unit.browser_only ? "browser" : "desktop";
    await undoAccountDraft({
      ask: (closing) => onConfirm({ title: translate("撤销添加「{0}」？", accountNameOrNumber(profile, privacyMasked())),
        privateTitle: translate("撤销添加「{0}」？", accountNameOrNumber(profile, true)),
        body: closing === "browser" ? "账号浏览器将关闭，请确认你的工作已保存。"
          : closing === "desktop" ? "Claude Desktop 里未保存的工作将丢失，请确认你的工作已保存。"
          : last
            ? "这是列表中的最后一个账号。撤销后，新建 Claude 终端会沿用环境原有的登录。虚拟机中的资料会保留。"
            : "此账号会从列表中移除，虚拟机中的资料会保留。",
        confirm: "撤销添加" }),
      send: (consent) => load({ action: "cancel", id: profile.id, ...consent }),
    }, closes, profile.browser_profile ? "browser" : "desktop");
  };
  const removeAccount = async (profile, anchor) => {
    const last = accounts.length === 1;
    const displayName = accountNameOrNumber(profile, privacyMasked());
    const hasIsolatedDesktop = Boolean(profile.desktop_instance_id && profile.desktop_instance_id !== "default");
    await onConfirm({
      title: translate("删除账号「{0}」？", displayName),
      privateTitle: translate("删除账号「{0}」？", accountNameOrNumber(profile, true)),
      body: last
        ? translate("这是列表中的最后一个账号。删除后会从账号管理与调度中移除，新建 Claude 终端将沿用环境原有的登录。虚拟机内的会话历史和资料会保留。")
        : hasIsolatedDesktop
          ? translate("删除后会从账号管理、调度和 Desktop 列表中移除此账号。请先关闭该账号的终端与 Desktop；虚拟机内的会话历史和资料会保留。")
          : translate("删除后会从账号管理与调度中移除此账号。虚拟机内的会话历史和资料会保留。"),
      confirm: translate("删除账号"),
      pendingLabel: translate("正在删除…"),
      danger: true,
      anchor,
      submit: async () => {
        await load({ action: "delete", id: profile.id });
      },
    });
  };
  // 更换绑定账号 (upstream 1374c0a0): the login the card's directory has now,
  // read again, confirmed under the button; the card keeps everything else.
  const rebind = async (profile, anchor) => {
    const next = await api("/claude-accounts", { action: "preview_rebind", id: profile.id });
    const sameEmail = (next.email || "").toLowerCase() === (profile.email || "").toLowerCase();
    const named = (email, organization) => sameEmail ? [email, organization].filter(Boolean).join(" · ") : email;
    const before = named(profile.email, profile.organization), after = named(next.email, next.organization);
    // The card's Desktop keeps its local Code sessions under the earlier
    // login; they can come along (upstream d9349f03), on by default.
    const importable = Boolean(openAccountDesktop && profile.desktop_instance_id && profile.organization);
    let changed = false;
    await onConfirm({
      title: translate("更换「{0}」的绑定账号？", accountNameOrNumber(profile, privacyMasked())),
      privateTitle: translate("更换「{0}」的绑定账号？", accountNameOrNumber(profile, true)),
      body: translate("此账号卡片将从 {0} 换到 {1}，继续旧会话时对话历史将发给 {1}。", before, after),
      privateBody: translate("此账号卡片将换到新登录的账号，继续旧会话时对话历史将发给新账号。"),
      ...(importable ? { check: translate("导入原 Desktop 的本地 Code 会话"), checked: true } : {}),
      confirm: translate("更换"),
      pendingLabel: translate("正在更换…"),
      anchor,
      submit: async (answer) => {
        await load({ action: "rebind", id: profile.id, identity: next.identity, import_desktop_history: Boolean(importable && answer?.checked) });
        changed = true;
      },
    });
    // The new identity's quota, unless quotas are checked by hand only.
    if (changed && !store.scheduling?.manual_usage_only) await load({ action: "refresh", id: profile.id }).catch(() => {});
  };
  const reopenDesktop = async (entry, anchor) => {
    await onConfirm({
      title: translate("重新打开 Desktop？"),
      body: entry.browser_profile
        ? translate("Claude Desktop 将重新打开，账号浏览器的窗口将关闭，请确认你的工作已保存。")
        : translate("Claude Desktop 将重新打开，未保存的工作将丢失，请确认你的工作已保存。"),
      confirm: translate("重新打开"),
      pendingLabel: translate("正在重新打开…"),
      anchor,
      submit: () => reopenImportedDesktop(entry),
    });
  };
  const joinDetected = async () => {
    try { await load({ action: "join", identity: detected.identity }); }
    catch (e) {
      await load(); // The identity shown when the user clicked may no longer be signed in.
      throw e;
    }
  };
  return <section className="claude-profiles" aria-label={tr("Claude 账号管理")} style={{ "--claude-list-gutter": `${listGutter}px` }}>
    <div className="claude-toolbar">
      <div className="claude-toolbar-title">
        <h4>{tr("账号列表")}<span>{visibleProfiles?.length ?? "—"}</span></h4>
        {requestingUsage || checking ? (
          <small className="claude-toolbar-status" role="status"><RefreshCw size={12} className="spin" />{tr("正在查询账号用量…")}</small>
        ) : accounts?.length > 0 && (
          <small className="claude-toolbar-status">{accounts.filter((a) => a.enabled).length}{" " + tr("个启用调度")}</small>
        )}
      </div>
      <div className="claude-toolbar-actions">
        <button type="button" className="claude-scheduling-trigger" aria-haspopup="menu" aria-expanded={menu?.kind === "scheduling"}
          onClick={event => toggleMenu("scheduling", event)}>
          <SlidersHorizontal size={14} />
          <span>{store.scheduling.mode === "sequential" ? tr("顺序优先") : tr("均衡分配")}</span>
        </button>
        <button type="button" className="primary" disabled={addDisabled}
          aria-haspopup={exitChoice ? "menu" : undefined} aria-expanded={exitChoice ? menu?.kind === "add" : undefined}
          onClick={event => exitChoice ? toggleMenu("add", event) : startLogin()}><Plus size={15} />{tr("添加账号")}</button>
      </div>
    </div>
    {menu?.kind === "scheduling" && <SchedulingMenu anchor={menu.anchor} onClose={closeMenu} scheduling={store.scheduling} busy={busy}
      accounts={(accounts || []).map(profile => ({ id: profile.id, caption: accountCaption(profile, masked) }))}
      onChange={(scheduling, order) => perform(() => load({ action: "scheduling", scheduling, ...(order ? { order } : {}) }))} />}
    {menu?.kind === "add" && !addDisabled && <AddAccountMenu anchor={menu.anchor} onClose={closeMenu} proxySources={exitChoices(proxySources, ferryManaged)}
      ferryVia={ferryVia} node={node} onNode={(id) => { setNode(id); setVia(viaForExit(proxySources, id, via)); }} via={via} onVia={setVia} disabled={busy} onStart={startLogin}
      onBrowser={openAccountBrowser ? startBrowser : undefined} />}
    {enrollmentID && <div className="claude-add-profile"><span role="status">{tr("正在等待 Claude 授权…")}</span>
      {returnToLogin && <button type="button" onClick={returnToLogin}>{tr("返回登录窗口")}</button>}
      <button type="button" onClick={() => setOpenLoginTerminal(enrollmentID)}>{tr("打开授权终端")}</button>
      <button onClick={() => perform(cancelLogin)}>{tr("取消授权")}</button></div>}
    {enrollmentID && openLoginTerminal === enrollmentID && <Modal title="Claude 账号登录" wide onClose={() => setOpenLoginTerminal("")}>
      <div className="claude-login-terminal">
        <TerminalView key={enrollmentID} session={{id: enrollmentID, kind: "claude-login"}}
          visible={terminalVisible} onStatus={onStatus} onLoginTab={onLoginTab} onLoginFailure={onLoginFailure} />
      </div>
    </Modal>}
    {(actionError || error) && <p className="account-error" role="alert">{redact(actionError || error)}</p>}
    {!enrollmentID && loginNotice && <p className="claude-profile-note" role="status">{redact(localizeBackendMessage(loginNotice, tr))}</p>}
    {detectionError && <p className="account-error" role="alert">{redact(localizeBackendMessage(detectionError, tr))}</p>}
    {usageUnavailable && !environment && <p className="claude-profile-note" role="status">{redact(usageUnavailable)}</p>}
    {!running ? <p className="claude-profile-note">{tr("环境未运行")}</p> :
      detectionStatus === "offline" ? <p className="claude-profile-note">{tr("环境尚未就绪")}</p> :
      detectionStatus === "signed_out" && !accounts?.length && <p className="claude-profile-note">{tr("普通终端尚未登录")}</p>}
    <div className="claude-profile-list" ref={listRef} role="region" aria-label={tr("账号列表")} tabIndex={0}>
      {accounts === null && !error && <p role="status">{tr("正在读取账号…")}</p>}
      {accounts?.length === 0 && !detected && <div className="claude-profile-empty">
        <img src={crabIcon} alt="" /><p>{tr("尚未添加账号")}</p>
      </div>}
      <QuotaClock accounts={visibleProfiles}>
        {detected && <DetectedProfile key={detected.identity} profile={detected} usageEnvironment={usageEnvironment} busy={busy || environmentBusy || !!environment}
          perform={perform} change={load}
          join={() => perform(joinDetected)} />}
        {accounts?.map((profile) => <ProfileCard proxySources={proxySources} ferryManaged={ferryManaged} ferryVia={ferryVia} desktopNetwork={desktopNetwork} onFerrySignIn={onFerrySignIn} key={profile.id} profile={profile} environment={environment} usageEnvironment={usageEnvironment}
          accounts={accounts} browserRunning={Boolean(browserOf(profile)?.browser_running)} openAccountBrowser={openAccountBrowser} openAccountDesktop={openAccountDesktop} rebind={rebind}
          reopenDesktop={reopenImportedDesktop && reopenDesktop} importedDesktop={profile.desktop_instance_id && runningDesktops?.get(profile.desktop_instance_id)?.imported_sessions > 0 && runningDesktops.get(profile.desktop_instance_id).account_id === profile.id ? runningDesktops.get(profile.desktop_instance_id) : null}
          busy={busy || environmentBusy || Boolean(enrollmentID)} perform={perform} change={load} changeRoute={changeRoute} login={login} cancelDraft={cancelDraft} removeAccount={removeAccount}
          showSettings={settingsOf === profile.id} onSettingsShown={onSettingsShown}
          active={activeCounts.get(profile.id)?.all || 0} defaultActive={activeCounts.get(profile.id)?.fromDefault || 0} />)}
      </QuotaClock>
    </div>
  </section>;
}
