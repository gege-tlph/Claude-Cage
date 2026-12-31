import React, { useEffect, useRef, useState } from "react";
import { LoaderCircle } from "lucide-react";
import { Modal } from "./modal";
import { StatusIcon } from "./status-icon";
import { api } from "./api";
import { useAccount } from "./account";
import { FerryMark, FerrySetup } from "./ferry-setup.jsx";
import { FerryTelemetry } from "./ferry-telemetry.jsx";
import { exitRegion } from "./relay-pick.mjs";
import { regionLabel } from "./proxy-region.mjs";
import { InlineSelect } from "./inline-select.jsx";
import { RELAY_SOURCE, exclusiveFerryRun, ferrySkippedExits, ferrySourceOf, ferryUsageExpired, relaySourceOf, restoreFerryChain, takeFerryExit } from "./ferry-chain.mjs";
import { useTranslation } from "./interface-language.mjs";
import { runFerryJob } from "./failure-flows.mjs";
import { localizeBackendMessage } from "./backend-message.mjs";
import { hopsFromProxy, isGroup } from "./relay-group.mjs";
import { useHeightMotion } from "./list-motion.mjs";

// The subscription's expiry is past (ferryUsageExpired).
const usageExpired = (usage) => ferryUsageExpired(usage);

async function proxyJob(action, input, tr) {
  return runFerryJob(api, await api(`/proxy/${action}`, input), { tr });
}

// 「从 Ferry 导入」 in the proxy settings: the Ferry steps for an account that
// exists, to finish a first run that stopped part way, or to take an exit
// Ferry changed. The relay subscription imported before is used again.
// The card also says whether the route ends at a Ferry exit: when it does not
// (the user changed it), 恢复 builds the Ferry chain again from the nodes
// already imported; when the relay is not in the exit's region, 重新选择前置.
// An auto 前置 (#1063) before the exit picks its own node: no region to match.
// resume: opened by the first-run wizard after a 从 Ferry 配置 that stopped
// part way: without Ferry's exits the sign-in opens at once (the relay kept);
// with them the card shows, its 恢复 building the chain without a password.
// managed: the proxy is Ferry's (onFerry). The card is then all there is to
// the proxy: the exit, the 前置 in use and 更换前置, the sign-in and, once
// signed out, 不再使用 Ferry. changeRelay: opened by a link on 更换前置.
export function FerryImport({ proxy, busy, onChanged, resume = false, onResumed, revokedAt = 0, managed = false, changeRelay = 0, onChangeRelay, onLeft, onPage, onStatus }) {
  const tr = useTranslation();
  const { account } = useAccount();
  const [open, setOpen] = useState(false);
  const [changing, setChanging] = useState(false);
  const [known, setKnown] = useState(null);
  // What the card is doing: its button turns (restore, exit, moved, logout, leave).
  const [working, setWorking] = useState("");
  const spin = (action) => working === action && <LoaderCircle size={14} className="spin" />;
  const [error, setError] = useState("");
  const [restored, setRestored] = useState(0);
  // Read again with every read of the proxy (a local file): the exit
  // watcher's finding (exit_ok), an ended session or an account turned off
  // show while the page is open, as do a restore, another node and the
  // cleanup after this computer was signed out.
  useEffect(() => {
    let live = true;
    api("/ferry").then((value) => { if (live) setKnown(value); }, () => { if (live) setKnown((current) => current || {}); });
    return () => { live = false; };
  }, [open, restored, proxy, revokedAt]);
  const sources = proxy?.sources || [];
  const alive = useRef(true);
  useEffect(() => {
    alive.current = true;
    return () => { alive.current = false; };
  }, []);
  const relaySource = relaySourceOf(proxy, known);
  const ferrySource = ferrySourceOf(proxy, known);
  const exits = known?.exits || [];
  // proxy.route names an auto 前置 by its core group: read the saved hops.
  const route = hopsFromProxy(proxy) || proxy?.route || [];
  const autoRelay = route.length > 1 && isGroup(route[route.length - 2]);
  const exitNode = ferrySource?.nodes.find((node) => node.id === proxy?.selected) || null;
  const regionOf = (node) => exitRegion(exits.find((exit) => exit.name === node.name) || { name: node.name });
  // The relay before the exit, from whichever source it is; a route of the
  // exit alone has none to match.
  const relayNode = route.length > 1 && !autoRelay ? sources.flatMap((source) => source.nodes || []).find((node) => node.id === route[route.length - 2]) : null;
  const sameRegion = !exitNode || !regionOf(exitNode) || autoRelay || route.length < 2 || (relayNode && exitRegion({ name: relayNode.name }) === regionOf(exitNode));
  // Ferry ended this computer's session, or reported the account disabled
  // or expired (ferry_session.go); the subscription's expiry says so too.
  const sessionEnded = Boolean(known?.session_ended);
  const expired = Boolean(ferrySource && usageExpired(ferrySource.usage)) || Boolean(known?.account_off);
  // Signed out, here or from elsewhere (ferry_revoke.go). held: the route is
  // still at Ferry's exit, and the network closed until the next sign-in.
  const revoked = Boolean(known?.revoked);
  const held = Boolean(known?.held);
  // Signed out and still on the shared exits when the account got a limit:
  // Ferry no longer serves them; signing in gives this computer its own.
  const subscriptionOff = Boolean(known?.subscription_off);
  // The Ferry exit the exit watcher could not reach (known.exit_ok false):
  // restore tries the other pairs, Shadowsocks among them.
  const exitDown = Boolean(exitNode && known?.exit_ok === false);
  // The Ferry exit alone, with no 前置 before it (from China it often fails
  // soon): 恢复 builds the chain, as before (review 12-12; only the region
  // tag is left out for it).
  const exitAlone = Boolean(exitNode && route.length < 2);
  // No pair has reached it yet: the others are still to be tried.
  const untried = Boolean(exitNode && known?.exit_untried);
  const canRestore = Boolean(relaySource && ferrySource && !expired && !revoked && !subscriptionOff && (!exitNode || !sameRegion || exitDown || exitAlone || untried));
  // Once: the settings page forgets it (onResumed), so coming back to the
  // tab does not open the sign-in again after it was closed.
  useEffect(() => {
    if (!resume || !known) return;
    onResumed?.();
    setChanging(false);
    if (!ferrySource || known.revoked) setOpen(true);
  }, [resume, known, ferrySource]);
  useEffect(() => {
    if (!changeRelay || !known) return;
    onChangeRelay?.();
    setChanging(Boolean(exitNode));
  }, [changeRelay, known]);
  const [confirmLogout, setConfirmLogout] = useState(false);
  const [confirmLeave, setConfirmLeave] = useState(false);
  // Another of the exits Ferry gives, chosen and not yet confirmed.
  const [exitAsked, setExitAsked] = useState(null);
  const [movedAsked, setMovedAsked] = useState(false);
  const [logoutFailed, setLogoutFailed] = useState(false);
  const [reportOpen, setReportOpen] = useState(false);

  const restore = async () => {
    if (working) return;
    setWorking("restore");
    setError("");
    try {
      // The relay and exit pairs already imported, the exit in use first,
      // each tried through to the exit (ferry-chain.mjs): no password.
      await exclusiveFerryRun(() => restoreFerryChain(api, (action, input) => proxyJob(action, input, tr), { alive: () => alive.current }));
      setRestored((n) => n + 1);
      await onChanged?.();
    } catch (e) {
      if (e?.name !== "AbortError") setError(e.message);
    } finally {
      setWorking("");
    }
  };

  // Opened by a link, the sign-in is brought up whole: its last field had the
  // focus at the window's very edge.
  const asked = useRef(false);
  if (resume) asked.current = true;
  useEffect(() => {
    if (!open || !asked.current) return undefined;
    asked.current = false;
    const timer = setTimeout(() => box.current?.scrollIntoView({ block: "nearest" }), 260);
    return () => clearTimeout(timer);
  }, [open]);
  // The sign-in takes the card's place: the page moves to its height.
  const box = useRef(null);
  const signingIn = Boolean(open && known);
  useHeightMotion(box, signingIn || changing);
  // A page of steps stays where it is until it is done (ProxySettings).
  useEffect(() => {
    onPage?.(signingIn);
    return () => onPage?.(false);
  }, [signingIn]);
  // The 前置 by where it is from: an airport's host, this computer's software
  // with the configuration's name, or the name the user gave the source.
  const relayOwner = sources.find((source) => relayNode && source.nodes?.includes(relayNode)) || relaySource;
  const relayFrom = relayOwner ? (relayOwner.name === RELAY_SOURCE && relayOwner.host) || relayOwner.name : "";
  const relayName = [relayFrom, relayNode?.name].filter(Boolean).join(" · ");
  if (changing && known && exitNode) {
    return (
      <div ref={box} className="ferry-import-place">
        <FerrySetup
          inline
          known={known}
          relaySource={relaySource}
          change={{ exit: exitNode, exits, source: ferrySource, relay: relayName, held }}
          onBack={() => setChanging(false)}
          onDone={() => { setChanging(false); onChanged?.(); }}
        />
      </div>
    );
  }
  if (signingIn) {
    return (
      <div ref={box} className="ferry-import-place">
        <FerrySetup
          inline
          account={account}
          known={known}
          relaySource={relaySource}
          title={managed ? "登录 Ferry" : ""}
          onBack={() => setOpen(false)}
          onDone={() => { setOpen(false); onChanged?.(); }}
        />
      </div>
    );
  }
  // Signed in, but the Ferry or relay source was removed by hand: signing
  // in again imports it (退出 Ferry would stop a limited account's exits).
  const notImported = Boolean(known?.signed_in) && !revoked && (!ferrySource || !relaySource);
  // 不再使用 Ferry, for whoever cannot go on with it here: signed out, the
  // exits not in use, the account off, or Ferry out of reach for 退出 Ferry.
  const canLeave = managed && (!known?.signed_in || !exitNode || untried || expired || logoutFailed);
  // The company moved the exit to another country, or its address changed:
  // the network is closed until the person takes it (ferry_use.go).
  const moved = managed && known?.exit_moved || null;
  const country = (code) => (code ? regionLabel(code) : "");
  // The company gave several exits: the card's own list, else the one's name.
  const choices = managed && known?.signed_in && exitNode && !expired ? (ferrySource?.nodes || []).filter((node) => !node.blocked_reason) : [];
  const choice = choices.length > 1;
  const state = [known?.user, held ? tr(known.revoked_own ? "已退出 Ferry · 外网已暂停" : "这台电脑已被注销 · 外网已暂停") : revoked ? tr(known.revoked_own ? "已退出 Ferry" : "这台电脑已被注销") : subscriptionOff ? tr("需要重新登录 Ferry") : sessionEnded ? tr("Ferry 登录已失效") : expired ? tr("Ferry 账号已到期或停用") : notImported ? tr("未导入 Ferry 出口") : exitNode ? (choice ? tr("Ferry 出口") : `${tr("Ferry 出口")} · ${exitNode.name}`) : ferrySource ? tr("未使用 Ferry 出口") : ""].filter(Boolean).join(" · ");
  const fallback = revoked && !known?.cleanup && known?.fallback ? known.fallback : "";
  // Ferry's exits the last update could not import; the reasons in the tooltip.
  const skippedExits = revoked ? [] : ferrySkippedExits(ferrySource);
  const logout = async () => {
    if (working) return;
    setConfirmLogout(false);
    setWorking("logout");
    setError("");
    try {
      setKnown(await api("/ferry/logout", {}));
      onStatus?.();
      await onChanged?.();
    } catch (e) {
      setLogoutFailed(true);
      setError(e.message);
    } finally {
      setWorking("");
    }
  };
  const leave = async () => {
    if (working) return;
    setConfirmLeave(false);
    setWorking("leave");
    setError("");
    try {
      await runFerryJob(api, await api("/ferry/leave", {}), { tr });
      onStatus?.();
      await onLeft?.();
    } catch (e) {
      setError(e.message);
      setWorking("");
    }
  };
  const takeExit = async () => {
    const { id } = exitAsked;
    setExitAsked(null);
    setWorking("exit");
    setError("");
    try {
      await exclusiveFerryRun(() => takeFerryExit(api, (action, input) => proxyJob(action, input, tr), proxy, id));
      setRestored((n) => n + 1);
      await onChanged?.();
    } catch (e) {
      setError(e.message);
    } finally {
      setWorking("");
    }
  };
  const takeMoved = async () => {
    setMovedAsked(false);
    setWorking("moved");
    setError("");
    try {
      await runFerryJob(api, await api("/ferry/exit", { country: moved.to }), { tr });
      await onChanged?.();
    } catch (e) {
      setError(e.message);
    } finally {
      setRestored((n) => n + 1);
      setWorking("");
    }
  };
  // Off Ferry's exit, 恢复 is the card's main button and stands last.
  const restoreButton = canRestore && (
    <button type="button" className={managed && !exitNode ? "primary" : undefined} disabled={busy || working} onClick={restore}>
      {spin("restore")}{tr(exitNode && !exitDown && !exitAlone && !untried ? "重新选择前置" : "恢复")}
    </button>
  );
  const title = managed ? "Ferry" : tr("从 Ferry 导入");
  // The 前置's own mark, on its line where there is one.
  const relayLine = managed && exitNode && relayName;
  const regionTag = exitNode && !expired && !revoked && !sameRegion && <span className="ferry-tag">{tr("无同地区前置")}</span>;
  return (
    <div ref={box} className="ferry-import-place">
    <section className="ferry-import" aria-label={title}>
      <div className="ferry-import-heading">
        <h4><FerryMark size={20} />{title}</h4>
        <div className="ferry-import-tools">
          {exitNode && restoreButton}
          {notImported && <button type="button" disabled={busy || working} onClick={() => setOpen(true)}>{tr("登录 Ferry")}</button>}
          {managed && exitNode && <button type="button" disabled={busy || working} onClick={() => setChanging(true)}>{tr("更换前置")}</button>}
          {/* One button that also says whether this computer is signed in. */}
          {known?.signed_in && !held
            ? <button type="button" disabled={busy || working} onClick={() => (exitNode ? setConfirmLogout(true) : logout())}>{spin("logout")}{tr("退出 Ferry")}</button>
            : <button type="button" className={held ? "primary" : undefined} disabled={busy || working || !known} onClick={() => setOpen(true)}>{tr("登录 Ferry")}</button>}
          {!exitNode && restoreButton}
        </div>
      </div>
      {state && (
        <p className={"ferry-import-state" + (choice ? " ferry-import-choice" : "")}>
          {(revoked || subscriptionOff || sessionEnded || expired) && <StatusIcon state="warn" size={14} className="ferry-import-icon" />}
          {choice ? <span>{state} ·</span> : state}
          {choice && <span className="ferry-exit-choice"><InlineSelect aria-label={tr("Ferry 出口")} value={exitNode.id} disabled={busy || working}
            onValueChange={(id) => { if (id !== exitNode.id) setExitAsked(choices.find((node) => node.id === id)); }}>
            {choices.map((node) => <option key={node.id} value={node.id}>{node.name}</option>)}
          </InlineSelect></span>}
          {spin("exit")}
          {!relayLine && regionTag}
          {fallback && <span className="ferry-muted"> · {tr("已改用前置 · {0}", fallback)}</span>}
          {skippedExits.length > 0 && (
            <span className="ferry-tag" title={skippedExits.map((issue) => `${issue.name}：${localizeBackendMessage(issue.reason, tr)}`).join("\n")}>
              {tr("已跳过出口 · {0}", skippedExits.map((issue) => issue.name).join("、"))}
            </span>
          )}
        </p>
      )}
      {moved && (
        <p className="ferry-import-state ferry-exit-moved" role="status">
          <StatusIcon state="warn" size={14} className="ferry-import-icon" />
          <span className="ferry-exit-moved-text">{moved.from && moved.from !== moved.to ? tr("出口已从{0}换到{1}", country(moved.from), country(moved.to)) : tr("出口 IP 已更换 · {0}", country(moved.to))} · {tr("外网已关闭")}</span>
          <button type="button" className="primary" disabled={busy || working} onClick={() => setMovedAsked(true)}>{spin("moved")}{tr("使用新出口")}</button>
        </p>
      )}
      {relayLine && <p className="ferry-import-state ferry-muted">{tr("前置")} · {relayName}{regionTag}</p>}
      {(known?.server || canLeave) && known?.device && (
        <p className="ferry-import-state ferry-muted ferry-import-foot"><span>{tr("本机 ID")} · <code>{known.device}</code></span>
          {canLeave && <button type="button" className="text-button" disabled={busy || working} onClick={() => setConfirmLeave(true)}>{spin("leave")}{tr("不再使用 Ferry")}</button>}</p>
      )}
      {known?.telemetry && (
        // The organisation asked for the report (ferry_telemetry.go).
        <p className="ferry-import-state ferry-muted">
          {tr("企业上报")} · {tr("已开启")}
          <button type="button" className="text-button ferry-report-open" onClick={() => setReportOpen(true)}>{tr("查看记录")}</button>
        </p>
      )}
      {reportOpen && known?.telemetry && <FerryTelemetry server={known.server} onClose={() => setReportOpen(false)} />}
      {error && <p className="account-error ferry-import-error" role="alert">{localizeBackendMessage(error, tr)}</p>}
      {confirmLogout && (
        // At Ferry's exit: signing out stops it, and the network with it.
        <Modal
          title={tr("退出 Ferry")}
          icon={<StatusIcon state="warn" size={20} />}
          onClose={() => setConfirmLogout(false)}
          footer={<>
            <button type="button" className="ferry-confirm-cancel" autoFocus onClick={() => setConfirmLogout(false)}>{tr("取消")}</button>
            <button type="button" className="ferry-confirm-ok" onClick={logout}>{tr("退出")}</button>
          </>}
        >
          <div className="ferry-confirm">
            <p>{tr("退出后外网将暂停，重新登录 Ferry 后恢复。")}</p>
          </div>
        </Modal>
      )}
      {confirmLeave && (
        <Modal
          title={tr("不再使用 Ferry")}
          icon={<StatusIcon state="warn" size={20} />}
          onClose={() => setConfirmLeave(false)}
          footer={<>
            <button type="button" className="ferry-confirm-cancel" autoFocus onClick={() => setConfirmLeave(false)}>{tr("取消")}</button>
            <button type="button" className="ferry-confirm-ok" onClick={leave}>{tr("不再使用")}</button>
          </>}
        >
          <div className="ferry-confirm">
            <p>{tr("Ferry 将从这台电脑移除，配置自己的代理后外网恢复，出口 IP 将改变。")}</p>
          </div>
        </Modal>
      )}
      {movedAsked && moved && (
        <Modal
          title={tr("更换 Ferry 出口")}
          icon={<StatusIcon state="warn" size={20} />}
          onClose={() => setMovedAsked(false)}
          footer={<>
            <button type="button" className="ferry-confirm-cancel" autoFocus onClick={() => setMovedAsked(false)}>{tr("取消")}</button>
            <button type="button" className="ferry-confirm-ok" onClick={takeMoved}>{tr("使用新出口")}</button>
          </>}
        >
          <div className="ferry-confirm">
            <p>{tr("确认后外网将恢复，出口 IP 将变为{0}的地址。", country(moved.to))}</p>
          </div>
        </Modal>
      )}
      {exitAsked && (
        <Modal
          title={tr("更换 Ferry 出口")}
          icon={<StatusIcon state="warn" size={20} />}
          onClose={() => setExitAsked(null)}
          footer={<>
            <button type="button" className="ferry-confirm-cancel" autoFocus onClick={() => setExitAsked(null)}>{tr("取消")}</button>
            <button type="button" className="ferry-confirm-ok" onClick={takeExit}>{tr("更换")}</button>
          </>}
        >
          <div className="ferry-confirm">
            <p>{tr("出口将换成「{0}」，出口 IP 将改变。", exitAsked.name)}</p>
          </div>
        </Modal>
      )}
    </section>
    </div>
  );
}
