import React, { useEffect, useRef, useState } from "react";
import { ArrowRight, Building2, ChevronDown, ChevronLeft, CircleHelp, ClipboardPaste, X } from "lucide-react";
import { api, readClipboard } from "./api";
import { CageLogo } from "./cage-logo.jsx";
import { useTranslation } from "./interface-language.mjs";
import { localizeBackendMessage } from "./backend-message.mjs";
import { translate } from "./message-catalog.mjs";
import { RELAY_SOURCE, applyWorkingChain, chainCandidates, chainFailure, chooseFerryManual, exclusiveFerryRun, exitsToStayAt, chainOf, ferryExitOf, ferrySourceOf, loginWays, measureNearExits, orderedExits, pageLeft, relaySourceOf, routeIs, routeNodes, savedRoute, settleRoute, startCore, usesSource } from "./ferry-chain.mjs";
import { measureNodes, noWorkingNode } from "./node-delays.mjs";
import { ferryAddress, ferryConfig, ferryOwnLink } from "./ferry-link.mjs";
import { withHttps } from "./web-address.mjs";
import { regionLabel } from "./proxy-region.mjs";
import { runFerryJob } from "./failure-flows.mjs";
import { deviceState, sortDevices } from "./ferry-devices.mjs";
import { InlineSelect } from "./inline-select";
import { localRelays, nodeLinks, relayLabels, sameLocal } from "./ferry-relay.mjs";
import { StatusIcon } from "./status-icon";
import { Modal } from "./modal";
import "./ferry-setup.css";

// The Ferry mark, as the Ferry console draws it: a hull on the water and a sail.
export function FerryMark({ size = 64, className = "" }) {
  return (
    <svg className={`ferry-mark ${className}`} width={size} height={size} viewBox="0 0 48 48" aria-hidden="true">
      <path d="M24 7v23" fill="none" stroke="#2f8cf6" strokeWidth="5" strokeLinecap="round" />
      <path d="M28.5 10.5 38 27.5H28.5z" fill="#1fd27a" stroke="#1fd27a" strokeWidth="3" strokeLinejoin="round" />
      <path d="M8 33.5h32l-4.5 7.5h-23z" fill="#2f8cf6" stroke="#2f8cf6" strokeWidth="3" strokeLinejoin="round" />
    </svg>
  );
}

// The first screen of a new profile: set up by hand, or from the
// organisation's Ferry panel (its exits, behind the employee's own relay).
export function SetupChooser({ onCage, onFerry }) {
  const tr = useTranslation();
  return (
    <section className="setup-chooser" aria-label={tr("首次设置")}>
      <button type="button" className="setup-choice" onClick={onCage}>
        <CageLogo className="setup-choice-logo" mood="idle" hello="setup" />
        <span>{tr("从 Cage 配置")}</span>
      </button>
      <button type="button" className="setup-choice" onClick={onFerry}>
        <FerryMark size={64} />
        <span>{tr("从 Ferry 配置")}</span>
      </button>
    </section>
  );
}

// The back button of every first-run card, in its top left corner.
export function SetupBack({ onClick, disabled }) {
  const tr = useTranslation();
  return (
    <button type="button" className="setup-back" disabled={disabled} onClick={onClick}>
      <ChevronLeft size={16} />{tr("返回")}
    </button>
  );
}

// What the company may collect once 企业上报 is on: told before signing in,
// behind 「?」 and behind 受组织管理 above the button.
const REPORT_HELP = [
  "公司可以开启「企业上报」：Cage 会把公司的 Claude 账号在哪里登录、额度读数、哪些回答被 Claude 安全机制拦截、环境里有没有反代等非官方程序在使用、出口 IP、电脑配置和操作失败的原因报给公司的 Ferry。",
  "上报默认不包含对话内容、项目和文件。公司另外开启「会话标题」时，被拦截的会话会带上标题；另外开启「拦截原文」时，被严重拦截的那一次提问和回答会经加密连接上传，公司的管理员可以查看。每一条记录都可以在「设置 → 网络与代理」查看。",
  "公司也可以停用部分插件，插件页会显示「公司已停用」。",
];

// What each page of the first run is for, behind its 「?」:
// the page itself only names things.
export const FERRY_HELP = {
  // 从 Cage 配置 (account.jsx); its next page is the welcome's, below.
  account: ["创建账户", [
    "这个账户只用来解锁 Cage，和 Claude 账号无关。Claude 账号在环境装好后另外登录。",
    "密码至少 8 个字符。创建后会显示恢复密钥，忘记密码时用它重置。",
    "勾选「记住我」，以后在这台电脑上打开 Cage 不用再输入密码。",
    "之后依次设置存储目录和网络代理，再安装环境。",
  ]],
  relay: ["Ferry 配置和前置", [
    "管理员从 Ferry 后台复制给你的配置是 ferry1_ 开头的一行。复制后点「粘贴」，Cage 会填好其中的地址、用户名和密码。配置里有你的密码，不要转发给别人。",
    "没有配置时，填公司管理员给的 Ferry 地址，例如 https://ferry.example.com:8443，用户名和密码在下一页填。粘贴 Ferry 的订阅链接也可以，Cage 会取出其中的地址。",
    "在国内直接连不上 Ferry，Cage 先经前置连到外网，再经它连接 Ferry。前置可以是订阅链接（例如机场订阅）或节点链接（ss://、vmess:// 等），你自己的、公司给的都行。",
    "下拉列表是这台电脑上代理软件里已有的配置，例如 Clash Verge、FlClash。只有选中并继续后才会导入，不会改动原来的软件。列表里没有的软件，请在它里面复制订阅链接。",
    "继续后，Cage 会连接前置里的节点并逐个测速，不通的话在这里写明原因。粘贴过配置时会接着登录 Ferry，并创建这台电脑上的 Cage 账户。",
  ]],
  login: ["登录 Ferry", [
    "用 Ferry 管理员给你的用户名和密码登录。登录经刚才连好的前置进行，成功后导入 Ferry 的出口。",
    "登录成功后，用这个密码创建这台电脑上的 Cage 账户；之后两边的密码各改各的，互不影响。",
    "勾选「记住我」，以后在这台电脑上打开 Cage 不用再输入密码。",
    ...REPORT_HELP,
  ]],
  managed: ["受组织管理", REPORT_HELP],
  welcome: ["保存恢复密钥", [
    "恢复密钥是忘记 Cage 密码时唯一的找回方式，只在这里完整显示一次。",
    "请复制或下载后保存到安全的地方，例如密码管理器。",
    "Cage 密码和恢复密钥都丢失后，这台电脑上加密保存的资料（Claude 登录状态、网站密码）无法找回。",
  ]],
  run: ["组成代理链", [
    "Cage 把前置和 Ferry 出口连成一条代理链：先到前置，再到出口。网站看到的是 Ferry 出口的 IP 和地区。",
    "会逐个尝试「前置 → 出口」的组合，实际测到出口才算通过。优先用和出口同一地区的前置；没有的话用最近地区的前置，并比较整条链路的延迟。",
  ]],
  summary: ["代理链已就绪", [
    "代理已经配置好：前置负责连出去，出口决定网站看到的 IP 和地区。",
    "之后可以在「设置 → 网络与代理」查看或更换。点「继续」进入环境安装。",
  ]],
  devices: ["已登录的电脑", [
    "这个 Ferry 账号同时登录的电脑数有上限，现在已经登满，这台电脑不在其中。",
    "注销其中一台后，这台电脑会自动登录。被注销的电脑立即断开 Ferry 出口，外网暂停；之后可以在那台电脑上重新登录 Ferry。",
    "列表里的名称是各台电脑的计算机名。",
  ]],
};

// FerryDevices is the dialog of a sign-in refused because every computer the
// account may use is signed in (409 device_limit): those computers, each
// with 注销. Signing one out signs this computer in (onRevoke does both).
export function FerryDevices({ limit, devices, thisName, onRevoke, onClose }) {
  const tr = useTranslation();
  const [working, setWorking] = useState("");
  const [error, setError] = useState("");
  const revoke = async (id) => {
    if (working) return;
    setWorking(id);
    setError("");
    try {
      await onRevoke(id);
    } catch (e) {
      setError(e.message);
      setWorking("");
    }
  };
  return (
    <Modal
      title={tr("已登录的电脑")}
      icon={<StatusIcon state="warn" size={20} />}
      onClose={() => { if (!working) onClose(); }}
      footer={<button type="button" className="ferry-confirm-cancel" autoFocus disabled={Boolean(working)} onClick={onClose}>{tr("取消")}</button>}
    >
      <div className="ferry-devices">
        <p className="ferry-devices-state">
          <span>{tr("已达上限 · {0} 台", limit)}</span>
          {thisName && <span className="ferry-muted">{tr("本机")} · {thisName}</span>}
          <FerryHelp topic="devices" className="ferry-devices-help" />
        </p>
        <ul className="ferry-device-list" aria-label={tr("已登录的电脑")}>
          {sortDevices(devices).map((device) => {
            const [state, ...values] = deviceState(device);
            return (
              <li key={device.id} data-online={device.online || undefined}>
                <StatusIcon state={device.online ? "done" : "idle"} size={16} />
                <span className="ferry-device-text">
                  <span className="ferry-device-name">{device.name || tr("未命名电脑")}</span>
                  <span className="ferry-muted">{tr(state, ...values)}</span>
                </span>
                <button type="button" className="ferry-device-revoke" disabled={Boolean(working)} aria-busy={working === device.id || undefined} onClick={() => revoke(device.id)}>
                  {working === device.id && <StatusIcon state="busy" size={14} className="ferry-button-spin" />}
                  {tr(working === device.id ? "正在注销…" : "注销")}
                </button>
              </li>
            );
          })}
        </ul>
        {error && <p className="account-error" role="alert">{localizeBackendMessage(error, tr)}</p>}
      </div>
    </Modal>
  );
}

// FerryHelp is a page's 「?」 and the dialog it opens; with children, those
// words are the button instead.
export function FerryHelp({ topic, className = "", children }) {
  const tr = useTranslation();
  const [open, setOpen] = useState(false);
  const [title, lines] = FERRY_HELP[topic] || [];
  if (!title) return null;
  return <>
    {children ? <button type="button" className={className} onClick={() => setOpen(true)}>{children}</button>
      : <button type="button" className={`ferry-help ${className}`} aria-label={tr("帮助")} title={tr("帮助")} onClick={() => setOpen(true)}>
        <CircleHelp size={17} />
      </button>}
    {open && (
      <Modal title={title} onClose={() => setOpen(false)} footer={<button type="button" className="primary" autoFocus onClick={() => setOpen(false)}>{tr("知道了")}</button>}>
        <div className="ferry-help-text">{lines.map((line) => <p key={line}>{tr(line)}</p>)}</div>
      </Modal>
    )}
  </>;
}

// FerryCard is every page of the first run, from Ferry or from Cage, the
// welcome with the recovery key included: one size, and the same rows in the
// same places (the heading, the page's fields, its progress or failure, its
// buttons), so nothing moves when a step starts, ends or fails. With onSubmit the fields
// and the buttons are one form. The top right holds the page's 「?」.
export function FerryCard({ className = "", label, back, help, head, body, status, actions, onSubmit, onPaste, children }) {
  const rows = <>
    <div className="ferry-card-body">{body}</div>
    <div className="ferry-card-status">{status}</div>
    <div className="ferry-card-actions">{actions}</div>
  </>;
  return (
    <section className={`account-entry ferry-card ${className}`.trim()} aria-label={label}>
      <div className="ferry-card-top">
        {back}
        <span className="ferry-card-tools">{help && <FerryHelp topic={help} />}</span>
      </div>
      <div className="ferry-card-head">{head}</div>
      {onSubmit ? <form className="ferry-card-form" noValidate onPaste={onPaste} onSubmit={(event) => { event.preventDefault(); onSubmit(); }}>{rows}</form> : rows}
      {children}
    </section>
  );
}

const STEPS = [
  ["relay", "导入前置订阅"],
  ["connect", "连接前置"],
  ["ferry", "登录 Ferry"],
  ["exit", "导入出口"],
  ["account", "创建账户"],
  ["chain", "组成代理链"],
  // 更换前置 while signed out: the exit answers nobody, so there is no chain to
  // try; the new 前置 takes the old one's place for the sign-in to go through.
  ["swap", "组成代理链"],
];
// What a step's button says while it runs (literal, for the translations).
const RUNNING = {
  relay: "正在导入前置订阅…",
  connect: "正在连接前置…",
  ferry: "正在登录 Ferry…",
  exit: "正在导入出口…",
  account: "正在创建账户…",
  chain: "正在组成代理链…",
  swap: "正在组成代理链…",
  // A run whose page was left is finishing its job (exclusiveFerryRun).
  wait: "正在结束上一次操作…",
};
// The steps each page runs: the relay page checks the link for real, the
// sign-in page signs in to Ferry and only then makes the account.
const RELAY_STEPS = ["relay", "connect"];
const CHANGE_STEPS = ["relay", "connect", "chain"];
const LOGIN_STEPS = ["relay", "connect", "ferry", "exit", "account"];
const STATE_ICON = { running: "busy", done: "done", failed: "fail" };
export { RELAY_SOURCE } from "./ferry-chain.mjs";
const FERRY_SOURCE = "Ferry";
// Chrome takes a host with spaces in it.
const httpsAddress = (value) => {
  if (/\s/.test(value.trim())) return false;
  try { const u = new URL(value.trim()); return u.protocol === "https:" && Boolean(u.hostname); } catch { return false; }
};
const newSource = (before, after) => after.sources.find((s) => !before.sources.some((b) => b.id === s.id)) || null;
// Ferry's own subscription refused as the relay (ferry-link.mjs).
const RELAY_IS_FERRY = "前置订阅不能用 Ferry 的订阅链接";
// The sign-in's refusals by their code (X-Cage-Recovery): the message is
// translated by then, so the English page cannot match the Chinese text
// (audit 12-12 M1). An older backend sends no code: 409 and the text.
const relayIsFerry = (e) => e?.recovery === "ferry-relay-is-ferry"
  || !e?.recovery && e?.status === 409 && [RELAY_IS_FERRY, translate(RELAY_IS_FERRY)].includes(e.message?.trim());
const ferryUnreachable = (e) => e?.recovery === "ferry-unreachable";

// Ferry first run (2026-11-30), in pages, each doing its part for real before
// the next:
//   1. 前置订阅: 下一步 downloads the employee's own subscription, applies a
//      node and measures them all; a link that does not work stops here.
//   2. Ferry user name and password: 登录 signs in to Ferry through the relay
//      and imports its exits, and only then makes the Cage account, with the
//      password Ferry has just accepted (Cage's and Ferry's are separate
//      afterwards). Before the account exists the backend lets only this
//      window do this much (firstRunRoute).
//   3. The welcome, with the account's recovery key (account.jsx), shown
//      while the steps wait (waitRecovery).
//   4. The proxy chain, then what it is.
// Finished steps are kept, so a retry continues where it stopped. The Ferry
// address has no default: the first page asks for it beside the relay link.
//
// With an account already there (inline, the 「从 Ferry 导入」 card of the proxy
// settings), the same pages run without the account. Either way what was
// filled in before is kept: the relay subscription imported
// before is used again unless replaced (only its host is shown: the link is a
// credential), and the Ferry address and user name last typed come from
// ferry.json (last_server, last_user). The password never is.
// The Ferry source is updated in place.
// title: what the inline card is called (登录 Ferry where the proxy is
// Ferry's). change: 更换前置 alone, { exit, exits, source, held }: the 前置
// field and no sign-in; the new one is chained to the exit in use, no other,
// and until that chain works the old one stays. held: signed out, that exit
// answers nobody: the new 前置 is only connected, for the sign-in to go
// through.
export function FerrySetup({ account, act, rememberLogin, waitRecovery, onBack, onManual, onDone, inline = false, known = {}, relaySource = null, title = "", change = null }) {
  const tr = useTranslation();
  const [page, setPage] = useState(relaySource && !change ? "login" : "relay");
  const [form, setForm] = useState({ server: known.last_server || known.server || "", username: known.last_user || known.user || (inline ? account?.username || "" : ""), password: "", relay: "" });
  // The first run reads what it kept itself (the card passes it in): the
  // backend answers these before the account exists (firstRunRoute).
  const [loaded, setLoaded] = useState(null);
  // A first run starts afresh: a 手动配置 chosen in an earlier one (kept in
  // localStorage, across profiles) does not hold for this one.
  useEffect(() => { if (!inline) chooseFerryManual(false); }, [inline]);
  const keptRelay = relaySource || loaded?.relay || null;
  // 更换前置 names the one before until it is done.
  const [relayBefore] = useState(change?.relay || "");
  // This computer's proxy software (null while it is looked for): only this
  // window may read it, and a computer without any has the link field.
  const [locals, setLocals] = useState(null);
  const readLocals = async () => localRelays((await api("/proxy/local-configs")).configs);
  useEffect(() => {
    let live = true;
    readLocals().catch(() => []).then((found) => { if (live) setLocals(found); });
    return () => { live = false; };
  }, []);
  const local = relayLabels(locals || [], tr);
  // The configuration picked in the 前置 field; its text is its label, in the
  // language of the moment. null: what is typed there (form.relay).
  const [localRelay, setLocalRelay] = useState(null);
  const relayText = localRelay ? local.find(({ config }) => config.id === localRelay.id)?.label || localRelay.name : form.relay;
  const setRelay = (text, config = null) => {
    setLocalRelay(config);
    setForm((current) => ({ ...current, relay: config ? "" : text }));
  };
  useEffect(() => {
    if (inline) return undefined;
    let live = true;
    Promise.all([api("/ferry").catch(() => ({})), api("/proxy").catch(() => ({}))]).then(([ferry, proxy]) => {
      if (!live) return;
      const found = relaySourceOf(proxy, ferry);
      const relay = found?.nodes?.length ? found : null;
      setLoaded({ relay, deviceName: ferry?.device_name || "", server: ferry?.last_server || "" });
      setForm((current) => ({
        ...current,
        server: current.server || ferry?.last_server || "",
        username: current.username || ferry?.last_user || "",
      }));
      if (relay && ferry?.last_server) setPage((current) => (current === "relay" ? "login" : current));
    });
    return () => { live = false; };
  }, [inline]);
  const [remember, setRemember] = useState(true);
  const [states, setStates] = useState({});
  const [running, setRunning] = useState("");
  const [error, setError] = useState("");
  const [loginFailed, setLoginFailed] = useState(false);
  const [summary, setSummary] = useState(null);
  // A sign-in refused because every computer the account may use is signed
  // in: { limit, devices } for the dialog that signs one out.
  const [devices, setDevices] = useState(null);
  const thisName = inline ? known.device_name : loaded?.deviceName;
  // The run's state across retries: the steps done, the sources found, the
  // relay subscriptions a new link replaces (removed once no route uses
  // them), and the route in use before the run first changed it.
  const run = useRef({ done: new Set(), replaced: [] });
  const alive = useRef(true);
  useEffect(() => {
    alive.current = true;
    return () => { alive.current = false; };
  }, []);
  const accountMade = run.current.done.has("account");
  const field = (key) => ({ value: form[key], onChange: (event) => setForm({ ...form, [key]: event.target.value }) });
  // A bare host in either field is an HTTPS address (web-address.mjs): the
  // fields are plain text, with no bubble of the browser's own (UI scan 12-14).
  const server = ferryAddress(form.server);
  const relayNodes = localRelay ? "" : nodeLinks(form.relay);
  const relayLink = localRelay || relayNodes ? "" : withHttps(form.relay);
  // What the relay step would import: a change of it runs the step again.
  const relayKey = localRelay ? `local:${localRelay.id}` : relayNodes || relayLink;
  const serverValid = httpsAddress(server);
  // Inline, an empty field keeps the relay subscription imported before.
  const relayLinkIsFerry = Boolean(relayLink) && ferryOwnLink(relayLink, server);
  const relayValid = Boolean(localRelay || relayNodes) || httpsAddress(relayLink) && !relayLinkIsFerry || Boolean(keptRelay) && !relayKey;
  const stepList = STEPS.filter(([key]) => (key !== "account" || !inline) && (key !== "swap" || change));
  const passwordShort = form.password.length > 0 && [...form.password].length < 8;
  const loginValid = Boolean(form.username.trim()) && [...form.username.trim()].length <= 40 && [...form.password].length >= 8;
  const firstRunAccount = !inline && !account?.exists;

  const mark = (key, state) => setStates((current) => ({ ...current, [key]: state }));
  const waitJob = (job) => runFerryJob(api, job, { tr });
  // keep_pause: a pause the user made by hand is not these steps' to end.
  const proxyJob = async (action, input) => waitJob(await api(`/proxy/${action}`, { ...input, keep_pause: true }));
  const aliveNow = () => alive.current;

  // The route in use before the run first changes it: put back when the run
  // fails (a sign-in Ferry refused must not leave the user on a lone relay,
  // audit 12-12 H2), whether it carried the network or not: at Ferry's exit
  // nothing else may take its place. The first run has none of the user's, only
  // a node of a try before.
  const rememberRoute = (ctx, proxy) => {
    if (ctx.beforeTaken) return;
    ctx.beforeTaken = true;
    ctx.before = inline ? savedRoute(proxy) : null;
  };
  const changeRoute = async (ctx, action, input) => {
    ctx.routeChanged = true;
    await proxyJob(action, input);
  };
  // True only when the route went back: a put-back that failed (its nodes
  // gone meanwhile) leaves the caller to settle (review 12-12 #2).
  const putBack = async (ctx) => {
    if (!ctx.routeChanged || !ctx.before) return false;
    ctx.routeChanged = false;
    return proxyJob(ctx.before.action, ctx.before.input).then(() => true, () => false);
  };
  // A relay subscription a new link replaced goes once neither the route nor
  // the route to put back uses it: until the new one is shown to work, the
  // old one stays (audit 12-12 H1).
  // Nor a Claude account's exit or 前置 (review 12-12 #11): unknown
  // accounts (the list not read) keep it too; before the account exists
  // there are none.
  // With the chain in, so do those of tries before that were given up: they
  // are the ones the backend marks and no link of the user's (Source.Relay).
  const dropReplaced = async (ctx, all = false) => {
    if (!ctx.replaced.length && !all) return;
    const proxy = await api("/proxy");
    for (const source of all ? proxy.sources : []) {
      if (source.relay && !(source.remote && source.name === RELAY_SOURCE) && source.id !== ctx.relaySource?.id && !ctx.replaced.some((item) => item.id === source.id)) ctx.replaced.push(source);
    }
    const accounts = await api("/claude-accounts").catch((e) => (e?.status === 423 ? { accounts: [] } : null));
    if (!accounts) return;
    const ofAccounts = new Set((accounts.accounts || []).flatMap((account) => [account.proxy_node_id, account.proxy_via_id]));
    for (const old of [...ctx.replaced]) {
      const source = proxy.sources.find((item) => item.id === old.id);
      if (source && (usesSource(proxy, source) || usesSource(ctx.before?.input, source) || source.nodes.some((node) => ofAccounts.has(node.id)))) continue;
      // Before the account exists the backend refuses a delete: it is tried
      // again once the chain is in. A subscription the user added as one of
      // their own stays theirs.
      if (source?.relay && !(await proxyJob("delete", { id: old.id }).then(() => true, () => false))) continue;
      ctx.replaced = ctx.replaced.filter((item) => item.id !== old.id);
    }
  };

  const steps = {
    relay: async (ctx) => {
      // The relay in use until now — this run's, or the one kept from before.
      const last = ctx.relaySource || keptRelay;
      const use = (source) => {
        ctx.replaced = ctx.replaced.filter((item) => item.id !== source?.id);
        if (last && source && last.id !== source.id && !ctx.replaced.some((item) => item.id === last.id)) ctx.replaced.push(last);
        ctx.relaySource = source;
      };
      // A new 前置 is imported as a source of its own, and the old one goes
      // only once the route no longer uses it. Updating the old one in
      // place was refused whenever the applied route had one of its nodes
      // (another airport has none of them), which it always does here
      // (audit 12-12 H1); confirming that update would drop the route, and
      // the network, before the new one was shown to work.
      // One this run imported already is used again, not a second copy.
      // Saved, and then the check through the route in use failed: that is
      // the route this 前置 is to replace.
      const savedAnyway = (failure, source) => failure.jobEnded && source?.nodes.length > 0;
      const add = async (key, input) => {
        const before = await api("/proxy");
        const own = before.sources.find((s) => s.id === ctx.imported?.[key]);
        if (own) return own;
        let failure = null;
        await proxyJob("import", input).catch((e) => { failure = e; });
        const added = newSource(before, await api("/proxy"));
        if (failure && !savedAnyway(failure, added)) throw failure;
        if (added) {
          ctx.imported = { ...ctx.imported, [key]: added.id };
          ctx.fresh = [...(ctx.fresh || []), added.id];
        }
        return added;
      };
      if (localRelay) {
        // Read again: its software may have rewritten it since the page
        // opened. The ID goes with the content.
        const found = await readLocals();
        const config = sameLocal(found, localRelay);
        if (!config) {
          setLocals(found);
          setRelay("");
          throw new Error(tr("这份配置已不在 {0} 中", localRelay.client));
        }
        // The same nodes are the same source, also one of a try before.
        const imported = async () => (await api("/proxy")).sources.find((s) => s.id === config.relay_source) || null;
        let source = await imported();
        if (!source) {
          const failure = await proxyJob("import-local", { id: config.id, relay: true }).then(() => null, (e) => e);
          source = await imported();
          if (source) ctx.fresh = [...(ctx.fresh || []), source.id];
          if (failure && !savedAnyway(failure, source)) throw failure;
        }
        use(source);
      } else if (relayKey) {
        use(await add(relayKey, relayNodes ? { name: RELAY_SOURCE, content: relayNodes, relay: true }
          : { name: RELAY_SOURCE, url: relayLink, interval_hours: last?.interval_hours || 24, host_download: true }));
      } else if (change) {
        // 更换前置 with nothing filled in: the same subscription, downloaded
        // anew beside the one in use.
        use(await add(`again:${keptRelay.id}`, { name: RELAY_SOURCE, like: keptRelay.id, host_download: true }));
      } else {
        // An empty field: the one kept from before, whatever was tried since.
        const { sources } = await api("/proxy");
        use(sources.find((s) => s.id === keptRelay?.id) || sources.find((s) => s.id === last?.id) || null);
      }
      ctx.relayChoice = { text: form.relay, config: localRelay };
      ctx.relayKey = relayKey;
      if (!ctx.relaySource?.nodes.length) throw new Error(tr("前置订阅没有可用节点"));
    },
    connect: async (ctx) => {
      const ids = ctx.relaySource.nodes.filter((n) => !n.blocked_reason).map((n) => n.id).slice(0, 300);
      if (!ids.length) throw new Error(tr("前置订阅没有可用节点"));
      const proxy = await api("/proxy");
      rememberRoute(ctx, proxy);
      // Measuring needs the core. A running one has every source's nodes, and a
      // stopped one starts on the route in use: it stays as it is (audit 12-12
      // H2). Only without one a node is applied alone.
      const ferrySource = ferrySourceOf(proxy, known);
      if (!proxy.running) await startCore(api, proxyJob, { proxy, ids, ferrySource });
      const measured = await measureNodes(api, ids, { alive: aliveNow });
      // Left while the nodes were tested: nothing more is applied.
      if (!alive.current) throw pageLeft();
      ctx.relayResults = measured.results;
      if (!measured.best) {
        // Its airport may send others the next time (a plan renewed).
        if (ctx.imported) delete ctx.imported[ctx.relayKey];
        throw new Error(noWorkingNode(measured.results.length, ids.length));
      }
      ctx.bestRelay = measured.best;
      // A lone node of a relay subscription being replaced gives way to the
      // best, which has just been measured working. Not once Ferry gave exits:
      // the chain comes next.
      const alone = !ferrySource?.nodes.length && routeNodes(proxy).length < 2 && (proxy.connecting || proxy.selected);
      if (alone && ctx.replaced.some((old) => old.nodes?.some((node) => node.id === alone))) {
        if (proxy.connecting) await proxyJob("select", { node_id: measured.best, connect_only: true });
        else await changeRoute(ctx, "select", { node_id: measured.best });
      }
      ctx.connected = { relaySource: ctx.relaySource, relayKey: ctx.relayKey, relayChoice: ctx.relayChoice, relayResults: ctx.relayResults, bestRelay: ctx.bestRelay };
      await dropReplaced(ctx);
    },
    ferry: async (ctx) => {
      // The Ferry sign-in only: an account made before keeps its own password.
      const before = await api("/proxy");
      // The relay subscription the chain will use goes along: Ferry's link
      // there is refused. The sign-in goes through the relay nodes just
      // measured, the route in use stays as it is; the ones that reach the
      // internet may still not reach Ferry, so another follows, and the
      // route's own 前置 last.
      const ways = loginWays(ctx.relayResults, ctx.bestRelay);
      if (before.running && routeNodes(before).length > 1 && !ctx.replaced.length) ways.push("");
      let answer;
      try {
        let unreachable = null;
        for (const relay_node of ways) {
          if (!alive.current) throw pageLeft();
          try {
            answer = await api("/ferry/login", { server, username: form.username.trim(), password: form.password, relay_source: ctx.relaySource?.id || "", relay_node });
            ctx.loginRelay = relay_node;
            break;
          } catch (e) {
            ctx.loginRelay = relay_node;
            if (!ferryUnreachable(e)) throw e;
            unreachable ||= e;
          }
        }
        if (!answer) throw unreachable;
      } catch (e) {
        setLoginFailed(e.status === 422);
        if (e.deviceLimit) setDevices(e.deviceLimit);
        if (e?.recovery === "ferry-address") ctx.serverRejected = true;
        if (relayIsFerry(e)) {
          // The relay link must change: its page, and its steps run again.
          ctx.relayRejected = true;
          // Nor is it one to come back to (leaveRelay).
          if (ctx.connected?.relaySource.id === ctx.relaySource?.id) ctx.connected = null;
          for (const key of ["relay", "connect", "chain"]) ctx.done.delete(key);
          ctx.relayKey = "";
        }
        throw e;
      }
      setLoginFailed(false);
      ctx.exits = answer.exits || [];
      ctx.ferryUser = answer.user || "";
      ctx.ferryJob = answer.job;
      ctx.ferryBefore = before;
    },
    exit: async (ctx) => {
      ctx.importFailed = await waitJob(ctx.ferryJob).then(() => null, (e) => e);
      // The source ferry.json records (found by ID, so a renamed one too),
      // a new one, or the one imported before and now updated in place.
      const [after, recorded] = await Promise.all([api("/proxy"), api("/ferry").catch(() => ({}))]);
      ctx.ferrySource = after.sources.find((s) => s.id && s.id === recorded?.source)
        || newSource(ctx.ferryBefore, after) || after.sources.find((s) => s.name === FERRY_SOURCE && s.remote) || null;
      if (ctx.importFailed) {
        // The exits came, and then the check through the route in use failed,
        // its 前置 dead, say: the chain step finds another.
        const old = ctx.ferryBefore.sources.find((s) => s.id === ctx.ferrySource?.id);
        if (!ctx.importFailed.jobEnded || !ctx.ferrySource?.nodes.length || old && old.updated_at === ctx.ferrySource.updated_at) {
          // The failed job cannot be waited for again: retry signs in anew.
          ctx.done.delete("ferry");
          throw ctx.importFailed;
        }
      }
      if (!ctx.ferrySource?.nodes.length) throw new Error(tr("Ferry 账号没有可用出口"));
    },
    account: async () => {
      if (account?.exists) return;
      // The password Ferry has just accepted, and the name as Ferry knows it
      // (Ferry matches names case- and width-insensitively).
      const created = await act("create", { username: run.current.ferryUser || form.username.trim(), password: form.password, confirm_password: form.password });
      // The recovery key is shown once, now (the welcome); the steps go on
      // once it is saved. The wait starts before the login is remembered,
      // which can take a while (the keychain): a key dismissed meanwhile
      // still ends it.
      const saved = created?.recovery_key ? waitRecovery?.() : null;
      await rememberLogin(remember, form.password);
      await saved;
    },
    chain: async (ctx) => {
      // Each relay → exit pair is applied and tried through to the exit
      // (ferry-chain.mjs): a relay in the exit's region is kept at once, else
      // the nearest regions' fastest whole chain.
      // Until settle ran, a failure here puts the route back as any other
      // step's does (runSteps; review 12-12 #5).
      ctx.chainSettled = false;
      // An exit no pair has reached yet is nobody's: the others are tried too.
      const [inUse, now] = await Promise.all([api("/proxy"), api("/ferry").catch(() => ({}))]);
      const current = ferryExitOf(inUse, ctx.ferrySource);
      const exits = exitsToStayAt(orderedExits(ctx.ferrySource.nodes, ctx.exits, current), now?.exit_untried ? null : current).filter(({ node }) => !change || node.id === change.exit.id);
      if (!exits.length) throw new Error(tr("Ferry 账号没有可用出口"));
      const finish = async ({ relay, exit, region }) => {
        chooseFerryManual(false);
        // The company moved the exit meanwhile: the network waits for the
        // person's answer, on the card (toChain).
        ctx.moved = Boolean(inline && (await api("/ferry").catch(() => null))?.exit_moved);
        if (ctx.moved) return;
        setSummary({ relay: relay.node.name, delay: relay.delay, sameRegion: relay.sameRegion, relayRegion: relay.region, exit: exit.name, region });
      };
      // Signed in again: the chain of before, when it carries the new sign-in,
      // stays as it is.
      if (!change && current && !ctx.importFailed && !ctx.replaced.length && routeNodes(inUse).length > 1) {
        const answer = await api("/proxy/delay", { node_id: current.id }).catch(() => null);
        if (answer?.delay > 0) {
          Object.assign(ctx, { before: null, routeChanged: false });
          await dropReplaced(ctx, true).catch(() => {});
          const chain = chainOf(inUse, current, ctx.exits);
          chain.relay.delay = ctx.relayResults.find((result) => result.node_id === chain.relay.node.id)?.delay;
          return await finish(chain);
        }
      }
      ctx.relayResults = await measureNearExits(api, { exits, candidates: ctx.relaySource.nodes, results: ctx.relayResults, alive: aliveNow });
      if (!alive.current) throw pageLeft();
      const pairs = chainCandidates({ exits, candidates: ctx.relaySource.nodes, results: ctx.relayResults });
      if (!pairs.length) throw new Error(tr("前置订阅没有可用节点"));
      // No pair works, or the page was left part way: the route in use
      // before goes back, else the first pair stays (settleRoute). Its own
      // failure would hide why: no pair reached a Ferry exit.
      const settle = async () => {
        ctx.chainSettled = true;
        ctx.routeChanged = false;
        await settleRoute(proxyJob, ctx.before, [...works, ...pairs]);
      };
      const failures = [], works = [];
      ctx.routeChanged = true;
      let chosen;
      try {
        chosen = await applyWorkingChain({
          pairs,
          apply: ({ relay, exit }) => proxyJob("route", { node_ids: [relay.node.id, exit.id] }),
          probe: ({ exit }) => api("/proxy/delay", { node_id: exit.id }),
          inEffect: async (pair) => routeIs(await api("/proxy"), pair),
          alive: aliveNow,
          failures,
          works,
        });
      } catch (e) {
        await settle();
        throw e;
      }
      if (!chosen) {
        await settle();
        throw new Error(chainFailure(pairs, failures));
      }
      // The chain is in: nothing to put back, and a replaced relay goes.
      ctx.before = null;
      ctx.routeChanged = false;
      await dropReplaced(ctx, true).catch(() => {});
      if (change) return;
      await finish(chosen);
    },
    swap: async (ctx) => {
      await changeRoute(ctx, "route", { node_ids: [ctx.bestRelay, change.exit.id] });
      Object.assign(ctx, { before: null, routeChanged: false });
      await dropReplaced(ctx, true).catch(() => {});
    },
  };

  // runSteps runs the given steps not done yet, in order; false when one failed
  // (its message is shown on the page).
  // One run at a time, also across mounts of the card (exclusiveFerryRun):
  // a run whose page was left stops before its next step or pair. A failed
  // run puts the route in use before it back (the chain step does its own).
  // stops: it waits for the user then, who may close the card: the route
  // before goes back meanwhile, and the sign-in takes the new 前置 again.
  const runSteps = async (keys, stops = false) => {
    if (running) return false;
    const ctx = run.current;
    ctx.relayRejected = ctx.serverRejected = false;
    setError("");
    try {
      return await exclusiveFerryRun(async () => {
        let failed = "";
        try {
          for (const [key] of stepList) {
            if (!keys.includes(key) || ctx.done.has(key)) continue;
            if (!alive.current) throw pageLeft();
            setRunning(key);
            mark(key, "running");
            try { await steps[key](ctx); }
            catch (e) { failed = key; mark(key, "failed"); throw e; }
            ctx.done.add(key);
            mark(key, "done");
          }
        } catch (e) {
          if (failed !== "chain" || !ctx.chainSettled) await putBack(ctx);
          throw e;
        }
        if (stops) await putBack(ctx);
        // Signed in, the exits imported and the account made: the password
        // is not needed again.
        if (ctx.done.has("exit") && (inline || ctx.done.has("account"))) setForm((current) => ({ ...current, password: "" }));
        return true;
      }, () => setRunning("wait"));
    } catch (e) {
      if (e?.name !== "AbortError") setError(e.message);
      return false;
    } finally {
      setRunning("");
    }
  };
  const allSteps = stepList.map(([key]) => key);
  const toChain = async () => {
    setPage("run");
    if (await runSteps(allSteps) && run.current.moved) onDone();
  };
  const resetRelay = () => {
    for (const key of ["relay", "connect", "chain"]) { run.current.done.delete(key); mark(key, undefined); }
  };
  // Back from the 前置, to the steps once Ferry has taken the sign-in, else
  // to the sign-in page, which names the 前置 in use: the last one connected,
  // else the one kept from before. What was picked or tried since is dropped.
  const leaveRelay = () => {
    const ctx = run.current;
    const { connected, relaySource: tried } = ctx;
    setError("");
    if (!connected) {
      resetRelay();
      setRelay("");
    } else {
      setRelay(connected.relayChoice.text, connected.relayChoice.config);
      if (!ctx.done.has("connect")) {
        Object.assign(ctx, connected);
        ctx.replaced = ctx.replaced.filter((item) => item.id !== connected.relaySource.id);
        if (tried && tried.id !== connected.relaySource.id && !ctx.replaced.some((item) => item.id === tried.id)) ctx.replaced.push(tried);
        for (const key of RELAY_STEPS) { ctx.done.add(key); mark(key, "done"); }
      }
    }
    setPage(ctx.done.has("ferry") ? "run" : "login");
  };
  const submitRelay = async () => {
    if (running || !relayValid || !serverValid) return;
    const ctx = run.current;
    // A changed 前置 is imported, then measured and chained anew. So is a
    // configuration of this computer's software, which may have updated it,
    // and one without a working node.
    if (ctx.done.has("relay") && (localRelay || !ctx.done.has("connect") || relayKey !== ctx.relayKey && (relayKey || keptRelay))) resetRelay();
    if (!(await runSteps(RELAY_STEPS, !loginValid && !ctx.done.has("ferry")))) return;
    // Signed in already (a 修改 after the chain failed): on to the chain.
    if (ctx.done.has("ferry")) return toChain();
    setPage("login");
    // The user name and the password came along (a setup code): straight on.
    if (loginValid) await submitLogin();
  };
  // 更换前置: the new one, then its chain to the exit in use. One that did not
  // work out goes again, and the next try downloads it anew.
  const again = !relayKey && Boolean(change && keptRelay?.remote);
  const submitChange = async () => {
    if (running || !again && (!relayKey || !relayValid)) return;
    const ctx = run.current;
    resetRelay();
    Object.assign(ctx, { ferrySource: change.source, exits: change.exits });
    if (await runSteps(change.held ? [...RELAY_STEPS, "swap"] : CHANGE_STEPS)) return onDone();
    const tried = ctx.fresh || [];
    Object.assign(ctx, { imported: {}, fresh: [], relaySource: null, relayKey: "", connected: null, replaced: ctx.replaced.filter((source) => !tried.includes(source.id)) });
    const proxy = await api("/proxy").catch(() => null);
    for (const source of (proxy?.sources || []).filter((item) => tried.includes(item.id) && !usesSource(proxy, item))) await proxyJob("delete", { id: source.id }).catch(() => {});
  };
  const submitLogin = async () => {
    if (running || !loginValid || !serverValid) return;
    if (!(await runSteps(LOGIN_STEPS))) {
      if (run.current.relayRejected || run.current.serverRejected && !addressAtLogin) setPage("relay");
      return;
    }
    await toChain();
  };

  // Signs a computer out from the dialog with this sign-in's user name and
  // password, then signs in again: on through the steps.
  const revokeDevice = async (id) => {
    await api("/ferry/devices/revoke", { server, username: form.username.trim(), password: form.password, device_id: id, relay_node: run.current.loginRelay || "" });
    setDevices(null);
    await submitLogin();
  };

  const busy = Boolean(running);
  // The settings card has room for the address above the user name; the first
  // run's card asks for it a page earlier.
  const addressAtLogin = inline && Boolean(keptRelay);
  const addressInput = useRef(null);
  // The administrator's setup code (ferryConfig), from the button or pasted
  // into any field: every value goes to its place at once. False when the
  // text has none.
  const [pasteFailed, setPasteFailed] = useState("");
  // taken: a code filled the fields.
  const [taken, setTaken] = useState(false);
  const takeConfig = (text) => {
    const found = ferryConfig(text);
    if (!found) return false;
    setPasteFailed(found.broken ? "配置不完整，请重新复制" : "");
    if (found.broken) return true;
    run.current.serverRejected = false;
    setError("");
    setLoginFailed(false);
    // The sign-in page names the 前置 in use; another is for 更换.
    const { relay, ...rest } = found;
    if (relay && page === "relay") setRelay(relay);
    setForm((current) => ({ ...current, ...rest }));
    setTaken(Boolean(found.server && found.username));
    return true;
  };
  const pasteConfig = async () => {
    try {
      const text = String(await readClipboard() || "").trim();
      if (takeConfig(text)) return;
      if (!/^https:\/\/\S+$/i.test(text)) return setPasteFailed("剪贴板里没有 Ferry 配置");
      setPasteFailed("");
      setForm((current) => ({ ...current, server: ferryAddress(text) }));
    } catch {
      setPasteFailed("无法读取剪贴板");
    }
  };
  const onPaste = (event) => {
    const text = event.clipboardData.getData("text");
    if (!busy && !run.current.done.has("ferry") && takeConfig(text)) return event.preventDefault();
    // Several node links, a line each: a one-line field would join them.
    const links = event.target.name === "relay" && !busy && nodeLinks(text);
    if (!links || !links.includes("\n")) return;
    event.preventDefault();
    setRelay(links.replaceAll("\n", " "));
  };
  const locked = busy || run.current.done.has("ferry");
  // The Ferry field gives way to what was taken: on to the 前置.
  const relayBox = useRef(null);
  useEffect(() => { if (taken) relayBox.current?.querySelector("input")?.focus(); }, [taken]);
  // Whose setup was taken and where it signs in, in place of the field.
  const takenLine = () => (
    <div className="account-field ferry-field"><span>{tr("Ferry 配置或地址")}</span>
      <div className="ferry-route ferry-taken">
        <FerryMark size={16} />
        <span className="ferry-route-end">{form.username.trim()}</span>
        <span className="ferry-route-end ferry-muted" title={server}>{new URL(server).host}</span>
        {!locked && <button type="button" className="text-button" onClick={() => { setTaken(false); setForm((current) => ({ ...current, server: "", username: "", password: "" })); }}>{tr("更换")}</button>}
      </div>
    </div>
  );
  // What is wrong with a field stands at the end of its name's line: nothing
  // comes between the fields, and none of them moves.
  const fieldState = (text, role) => text && <span className="account-error ferry-field-state" role={role}>{tr(text)}</span>;
  // The way the sign-in takes, in one line: the 前置 in use and, where the
  // address is not asked for below, the Ferry behind it.
  const route = (source, said, withFerry) => {
    const name = source.host || source.name;
    return (
      <div className="ferry-route">
        <StatusIcon state="done" size={16} />
        <span className="sr-only">{tr(said)}</span>
        <span className="ferry-route-end" title={`${tr(said)} · ${name} · ${tr("{0} 个节点", source.nodes?.length || 0)}`}>{name}</span>
        {withFerry && <>
          <ArrowRight className="ferry-route-arrow" size={14} aria-hidden="true" />
          <FerryMark size={16} />
          <span className="ferry-route-end ferry-route-last" title={server}>{new URL(server).hostname}</span>
        </>}
        {changeButton}
      </div>
    );
  };
  // The 前置: this computer's configurations are its list, and a link goes
  // into the same field.
  const custom = tr("自定义");
  const relayField = () => (
    <label className="account-field"><span className="ferry-label">{tr(change ? "新前置" : "前置")}
      {relayLinkIsFerry ? fieldState(RELAY_IS_FERRY, "alert")
        : relayLink && !relayValid ? fieldState("需要 HTTPS 订阅链接")
          : !relayValid && loginValid && serverValid && locals && fieldState("还缺前置", "status")}</span>
      <span className="ferry-relay" ref={relayBox} data-list={local.length > 0 || undefined}>
        <InlineSelect editable listAll aria-label={tr(change ? "新前置" : "前置")} name="relay" type="text" spellCheck={false} autoCapitalize="off" readOnly={busy} disabled={busy} autoFocus={Boolean(change || form.server) && !run.current.serverRejected}
          placeholder={keptRelay && !change ? keptRelay.host || keptRelay.name : tr(local.length ? "填入订阅链接，或下拉导入" : "填入订阅链接")} aria-invalid={!relayValid && Boolean(form.relay.trim()) || Boolean(error && !busy && !run.current.serverRejected && (relayText || !change))}
          value={relayText} onValueChange={(value) => setRelay(value === custom ? "" : value, local.find(({ label }) => label === value)?.config)}>
          {local.map(({ label }) => <option key={label} value={label}>{label}</option>)}
          {local.length > 0 && <option value={custom}>{custom}</option>}
        </InlineSelect>
        {local.length > 0 && <ChevronDown size={14} aria-hidden="true" />}
      </span>
    </label>
  );
  // One quiet line where the Cage card says where its account is kept; what
  // the company may collect is behind it.
  const managedNote = <div className="ferry-managed"><FerryHelp topic="managed" className="ferry-managed-link"><Building2 size={13} aria-hidden="true" />{tr("受组织管理")}</FerryHelp></div>;
  // A page that opens with the wrong address focuses it; the card stays on
  // its page.
  useEffect(() => { if (error && run.current.serverRejected) addressInput.current?.focus(); }, [error]);
  // One field for the setup code and for the address alone.
  const addressField = () => (
    <div className="account-field ferry-field"><span className="ferry-label"><label htmlFor="ferry-address">{tr("Ferry 配置或地址")}</label>
      {pasteFailed ? fieldState(pasteFailed, "status") : form.server.trim() && !serverValid && fieldState("需要 HTTPS 地址")}</span>
      <span className="ferry-code">
        <input id="ferry-address" ref={addressInput} autoFocus={!form.server || Boolean(run.current.serverRejected)} type="text" inputMode="url" autoComplete="url" spellCheck={false} autoCapitalize="off" placeholder="https://ferry.example.com:8443"
          readOnly={locked} aria-invalid={!busy && (Boolean(pasteFailed) || Boolean(form.server.trim()) && !serverValid || Boolean(error && run.current.serverRejected))}
          value={form.server} onChange={(event) => { const { value } = event.target; if (!takeConfig(value)) { setPasteFailed(""); setForm((current) => ({ ...current, server: value })); } }}
          onBlur={() => { if (serverValid && server !== form.server) setForm((current) => ({ ...current, server: ferryAddress(current.server) })); }} />
        <button type="button" disabled={locked} onClick={pasteConfig}><ClipboardPaste size={16} />{tr("粘贴")}</button>
      </span>
    </div>
  );
  // The first run's pages are cards of one size; inline, they fill the card
  // of the proxy settings.
  const frame = ({ label, title, head, help, back, body, status, actions, onSubmit, children }) => inline ? (
    <section className="ferry-import ferry-setup" aria-label={tr(label)}>
      <div className="ferry-import-heading">
        <h4>{tr(title)}</h4>
        <div className="ferry-import-tools">
          {help && <FerryHelp topic={help} className="icon-button" />}
          {back && <button type="button" className="icon-button" aria-label={tr(back.close ? "关闭" : "返回")} title={tr(back.close ? "关闭" : "返回")} disabled={busy} onClick={back.onClick}>{back.close ? <X size={16} /> : <ChevronLeft size={16} />}</button>}
        </div>
      </div>
      <form className="ferry-inline-form" noValidate onPaste={onPaste} onSubmit={(event) => { event.preventDefault(); onSubmit?.(); }}>
        {body}{status}{actions}
      </form>
      {children}
    </section>
  ) : (
    <FerryCard
      label={tr(label)}
      back={back && <SetupBack onClick={back.onClick} disabled={busy} />}
      help={help}
      head={head || <><FerryMark size={56} className="ferry-card-mark" /><h1>{tr(title)}</h1></>}
      body={body}
      status={status}
      actions={actions}
      onSubmit={onSubmit}
      onPaste={onPaste}
    >{children}</FerryCard>
  );
  const stepLine = (key) => {
    const label = STEPS.find(([k]) => k === key)?.[1];
    const state = states[key];
    return (
      <li key={key} data-state={state || "waiting"}>
        <StatusIcon state={STATE_ICON[state] || "idle"} size={16} />
        <span>{tr(label)}</span>
        {key === "relay" && state === "done" && run.current.relaySource && <span className="ferry-muted"> · {tr("{0} 个节点", run.current.relaySource.nodes.length)}</span>}
      </li>
    );
  };
  // A page's progress is its button alone (「正在登录 Ferry…」, 「正在导入出口…」):
  // no list of steps above it. After a failure, the failed step and why.
  const progress = (keys) => {
    if (!error || busy) return null;
    const failed = keys.find((key) => states[key] === "failed");
    return (
      <>
        {failed && <ul className="ferry-progress">{stepLine(failed)}</ul>}
        <p className="account-error ferry-error" role="alert">{localizeBackendMessage(error, tr)}
          {change && <span className="ferry-change-kept">{tr("已保留原来的前置")}</span>}</p>
      </>
    );
  };
  const submit = (idle, valid = true) => (
    <button className="primary account-submit" disabled={busy || !serverValid || !valid} aria-busy={busy || undefined}>
      {busy && <StatusIcon state="busy" size={16} className="ferry-button-spin" />}
      {tr(busy ? RUNNING[running] : idle)}
    </button>
  );

  if (summary) {
    return frame({
      label: title || (inline ? "从 Ferry 导入" : "从 Ferry 配置"),
      title: "代理链已就绪",
      help: "summary",
      body: (
        <dl className="ferry-summary">
          <dt>{tr("前置")}</dt>
          <dd>{summary.relay}{summary.delay > 0 && <span className="ferry-muted"> · {tr("{0} ms", summary.delay)}</span>}{!summary.sameRegion && <span className="ferry-tag">{summary.relayRegion ? tr("无同地区前置 · 就近：{0}", regionLabel(summary.relayRegion)) : tr("无同地区前置")}</span>}</dd>
          <dt>{tr("出口")}</dt>
          <dd>{summary.exit}{summary.region && <span className="ferry-muted"> · {regionLabel(summary.region)}</span>}</dd>
        </dl>
      ),
      actions: <button type="button" className="primary account-submit" onClick={() => onDone()}>{tr(inline ? "完成" : "继续")}</button>,
    });
  }

  // Back: the relay page leaves (the first screen, or closes the card); the
  // sign-in page returns to the relay page unless the relay is kept from
  // before, and the relay page to a sign-in page that knows the address or
  // asks for it. Once the first run made the account there is no first screen to
  // return to: the relay page (修改 after the chain failed) goes back to the
  // steps.
  const relayKept = Boolean(keptRelay);
  let back = null;
  if (page === "relay") back = accountMade || run.current.done.has("ferry") ? { onClick: leaveRelay } : relayKept && (serverValid || addressAtLogin) ? { onClick: leaveRelay } : onBack && { close: inline, onClick: onBack };
  else if (page === "login") back = relayKept ? { close: true, onClick: onBack } : { onClick: () => { setError(""); setPage("relay"); } };
  else if (inline && !busy) back = { close: true, onClick: onBack };
  if (!inline && accountMade && page !== "relay") back = null;
  // From the sign-in page to the relay link and the Ferry address, until
  // Ferry has taken the sign-in.
  const changeButton = !run.current.done.has("ferry") && <button type="button" className="text-button" disabled={busy} onClick={() => { setError(""); setPage("relay"); }}>{tr("更换")}</button>;
  const label = title || (inline ? "从 Ferry 导入" : "从 Ferry 配置");

  if (change) return frame({
    label: "更换前置", title: "更换前置",
    onSubmit: submitChange,
    body: <>
      <dl className="ferry-summary ferry-change-now">
        <dt>{tr("当前前置")}</dt>
        <dd>{relayBefore}</dd>
        <dt>{tr("出口")}</dt>
        <dd>{change.exit.name}<span className="ferry-muted"> · {tr("不变")}</span></dd>
      </dl>
      {relayField()}
    </>,
    status: progress(CHANGE_STEPS),
    actions: <div className="ferry-change-actions">
      <button type="button" disabled={busy} onClick={onBack}>{tr("返回")}</button>
      <button className="primary" disabled={busy || !again && (!relayKey || !relayValid)} aria-busy={busy || undefined}>
        {busy && <StatusIcon state="busy" size={16} className="ferry-button-spin" />}{tr(busy ? RUNNING[running] : again ? "更新" : "更换")}
      </button>
    </div>,
  });

  if (page === "relay") return frame({
    label, title: label, back, help: "relay",
    onSubmit: submitRelay,
    body: <>
      {taken && serverValid && !run.current.serverRejected ? takenLine() : addressField()}
      {relayField()}
    </>,
    status: progress(RELAY_STEPS) || loginValid && managedNote,
    actions: submit(loginValid ? "登录" : "下一步", relayValid),
  });

  if (page === "login") {
    const relayReady = run.current.done.has("connect") && run.current.relaySource;
    return frame({
      label, title: label, back, help: "login",
      onSubmit: submitLogin,
      body: <>
        {relayReady ? route(run.current.relaySource, "已连接前置", !addressAtLogin && serverValid)
          : relayKept && route(keptRelay, "已导入前置订阅", !addressAtLogin && serverValid)}
        {addressAtLogin && addressField()}
        <label className="account-field">{tr("用户名")}
          <input autoFocus={!form.username && !(addressAtLogin && !form.server)} autoComplete="username" maxLength={40} readOnly={busy} {...field("username")} />
        </label>
        <label className="account-field"><span className="ferry-label">{tr("密码")}{passwordShort && !busy && fieldState("密码至少 8 个字符")}</span>
          <input type="password" autoFocus={Boolean(form.username) && !(addressAtLogin && !form.server)} autoComplete="current-password" readOnly={busy} aria-invalid={(loginFailed || passwordShort) && !busy} {...field("password")} />
        </label>
        {firstRunAccount && (
          <label className="account-device-option check-line">
            <span><strong>{tr("记住我")}</strong></span>
            <input type="checkbox" role="switch" checked={remember} disabled={busy} onChange={(e) => setRemember(e.target.checked)} />
          </label>
        )}
      </>,
      // Above the button, where a failure takes its place: the fields above
      // fill their row.
      status: progress(LOGIN_STEPS.filter((key) => key !== "relay" && key !== "connect" || states[key] === "running" || states[key] === "failed"))
        || managedNote,
      actions: submit("登录", loginValid),
      children: devices && !busy && (
        <FerryDevices limit={devices.limit} devices={devices.devices} thisName={thisName} onRevoke={revokeDevice} onClose={() => setDevices(null)} />
      ),
    });
  }

  // The steps, the chain last.
  return frame({
    label, title: label, back, help: "run",
    onSubmit: toChain,
    body: <>
      <ul className="ferry-progress ferry-steps" aria-label={tr("配置步骤")}>{stepList.map(([key]) => stepLine(key))}</ul>
      {error && !busy && <p className="account-error ferry-error" role="alert">{localizeBackendMessage(error, tr)}</p>}
    </>,
    actions: <>
      {submit("重试")}
      {!busy && (
        <div className="ferry-links">
          <button type="button" className="text-button ferry-link" onClick={() => { setError(""); setPage("relay"); }}>{tr("修改")}</button>
          {!inline && accountMade && <button type="button" className="text-button ferry-link" onClick={() => { chooseFerryManual(true); onManual(); }}>{tr("手动配置")}</button>}
        </div>
      )}
    </>,
  });
}
