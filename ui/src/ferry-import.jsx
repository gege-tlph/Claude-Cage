import React, { useEffect, useRef, useState } from "react";
import { LoaderCircle } from "lucide-react";
import { Modal } from "./modal";
import { StatusIcon } from "./status-icon";
import { api } from "./api";
import { useAccount } from "./account";
import { FerryMark, FerrySetup } from "./ferry-setup.jsx";
import { FerryTelemetry } from "./ferry-telemetry.jsx";
import { exitRegion } from "./relay-pick.mjs";
import { exclusiveFerryRun, ferrySkippedExits, ferryUsageExpired, relaySourceOf, restoreFerryChain } from "./ferry-chain.mjs";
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
export function FerryImport({ proxy, busy, onChanged, resume = false, onResumed, revokedAt = 0 }) {
  const tr = useTranslation();
  const { account } = useAccount();
  const [open, setOpen] = useState(false);
  const [known, setKnown] = useState(null);
  const [working, setWorking] = useState(false);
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
  const ferrySource = sources.find((source) => source.id && source.id === known?.source) || sources.find((source) => source.name === "Ferry" && source.remote) || null;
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
  // Signed out of an account limited to some computers (ferry_revoke.go):
  // the Ferry exits stopped, the route moved to the relay alone (fallback)
  // and the Ferry source went; 登录 Ferry starts again from the relay.
  const revoked = Boolean(known?.revoked);
  // Signed out and still on the shared exits when the account got a limit:
  // Ferry no longer serves them; signing in gives this computer its own.
  const subscriptionOff = Boolean(known?.subscription_off);
  const limited = Number(known?.max_devices) > 0;
  // The Ferry exit the exit watcher could not reach (known.exit_ok false):
  // restore tries the other pairs, Shadowsocks among them.
  const exitDown = Boolean(exitNode && known?.exit_ok === false);
  // The Ferry exit alone, with no 前置 before it (from China it often fails
  // soon): 恢复 builds the chain, as before (review 12-12; only the region
  // tag is left out for it).
  const exitAlone = Boolean(exitNode && route.length < 2);
  const canRestore = Boolean(relaySource && ferrySource && !expired && !revoked && !subscriptionOff && (!exitNode || !sameRegion || exitDown || exitAlone));
  // Once: the settings page forgets it (onResumed), so coming back to the
  // tab does not open the sign-in again after it was closed.
  useEffect(() => {
    if (!resume || !known) return;
    onResumed?.();
    if (!ferrySource) setOpen(true);
  }, [resume, known, ferrySource]);
  const [confirmLogout, setConfirmLogout] = useState(false);
  const [reportOpen, setReportOpen] = useState(false);

  const restore = async () => {
    if (working) return;
    setWorking(true);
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
      setWorking(false);
    }
  };

  // The sign-in takes the card's place: the page moves to its height.
  const box = useRef(null);
  const signingIn = Boolean(open && known);
  useHeightMotion(box, signingIn);
  if (signingIn) {
    return (
      <div ref={box}>
        <FerrySetup
          inline
          account={account}
          known={known}
          relaySource={relaySource}
          onBack={() => setOpen(false)}
          onDone={() => { setOpen(false); onChanged?.(); }}
        />
      </div>
    );
  }
  // Signed in, but the Ferry or relay source was removed by hand: signing
  // in again imports it (退出 Ferry would stop a limited account's exits).
  const notImported = Boolean(known?.signed_in) && !revoked && (!ferrySource || !relaySource);
  const state = [known?.user, revoked ? tr("这台电脑已被注销") : subscriptionOff ? tr("需要重新登录 Ferry") : sessionEnded ? tr("Ferry 登录已失效") : expired ? tr("Ferry 账号已到期或停用") : notImported ? tr("未导入 Ferry 出口") : exitNode ? `${tr("Ferry 出口")} · ${exitNode.name}` : ferrySource ? tr("未使用 Ferry 出口") : ""].filter(Boolean).join(" · ");
  const fallback = revoked && !known?.cleanup && known?.fallback ? known.fallback : "";
  // Ferry's exits the last update could not import; the reasons in the tooltip.
  const skippedExits = revoked ? [] : ferrySkippedExits(ferrySource);
  // No relay to fall back to: the route is still at the stopped exits.
  const changeProxy = revoked && Boolean(known?.cleanup_wait);
  const logout = async () => {
    if (working) return;
    setConfirmLogout(false);
    setWorking(true);
    setError("");
    try {
      setKnown(await api("/ferry/logout", {}));
    } catch (e) {
      setError(e.message);
    } finally {
      setWorking(false);
    }
  };
  return (
    <div ref={box}>
    <section className="ferry-import" aria-label={tr("从 Ferry 导入")}>
      <div className="ferry-import-heading">
        <h4><FerryMark size={20} />{tr("从 Ferry 导入")}</h4>
        <div className="ferry-import-tools">
          {canRestore && (
            <button type="button" disabled={busy || working} onClick={restore}>
              {working && <LoaderCircle size={14} className="spin" />}{tr(exitNode && !exitDown && !exitAlone ? "重新选择前置" : "恢复")}
            </button>
          )}
          {notImported && <button type="button" disabled={busy || working} onClick={() => setOpen(true)}>{tr("登录 Ferry")}</button>}
          {/* One button that also says whether this computer is signed in. */}
          {known?.signed_in
            ? <button type="button" disabled={busy || working} onClick={() => (limited ? setConfirmLogout(true) : logout())}>{tr("退出 Ferry")}</button>
            : <button type="button" disabled={busy || working || !known} onClick={() => setOpen(true)}>{tr("登录 Ferry")}</button>}
        </div>
      </div>
      {state && (
        <p className="ferry-import-state">
          {(revoked || subscriptionOff) && <StatusIcon state="warn" size={14} className="ferry-import-icon" />}
          {state}
          {exitNode && !expired && !revoked && !sameRegion && <span className="ferry-tag">{tr("无同地区前置")}</span>}
          {fallback && <span className="ferry-muted"> · {tr("已改用前置 · {0}", fallback)}</span>}
          {changeProxy && <span className="ferry-tag">{tr("需要更换代理")}</span>}
          {skippedExits.length > 0 && (
            <span className="ferry-tag" title={skippedExits.map((issue) => `${issue.name}：${localizeBackendMessage(issue.reason, tr)}`).join("\n")}>
              {tr("已跳过出口 · {0}", skippedExits.map((issue) => issue.name).join("、"))}
            </span>
          )}
        </p>
      )}
      {known?.server && known?.device && (
        <p className="ferry-import-state ferry-muted">{tr("本机 ID")} · <code>{known.device}</code></p>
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
        // A limited account: signing out stops this computer's Ferry exits.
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
            <p>{tr("Ferry 出口将停用，正在进行的连接将断开，请确认你的工作已保存。")}</p>
          </div>
        </Modal>
      )}
    </section>
    </div>
  );
}
