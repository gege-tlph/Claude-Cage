import React, {
  createContext,
  useContext,
  useEffect,
  useId,
  useRef,
  useState,
} from "react";
import {
  AppWindow,
  Archive,
  ArrowRight,
  Pencil,
  Check,
  Eye,
  EyeOff,
  Blocks,
  ChevronLeft,
  Copy,
  Download,
  Fingerprint,
  Folder,
  GitBranch,
  Globe2,
  HardDrive,
  Info,
  KeyRound,
  Languages,
  LoaderCircle,
  LockKeyhole,
  LogOut,
  Monitor,
  Moon,
  Network,
  Palette,
  Server,
  Settings,
  ShieldAlert,
  ShieldCheck,
  Smartphone,
  SquareTerminal,
  Sun,
  UserRound,
} from "lucide-react";
import { api, holdWorkbenchRequests, native, nativeAvailable, writeClipboard } from "./api";
import { ActionButton, usePhase } from "./action-button.jsx";
import { getClientContext, isRemoteClient } from "./client-context.mjs";
import { CageLogo } from "./cage-logo.jsx";
import { useAppearance } from "./appearance.jsx";
import { useLanguageChoice } from "./language-settings.jsx";
import { shortcut } from "./platform.mjs";
import { StartupBrand } from "./startup-brand.jsx";
import "./account.css";
import { Modal } from "./modal";
import { TokenUsagePanel } from "./token-usage.jsx";
import { translate, useTranslation } from "./interface-language.mjs";
import { localizeBackendMessage } from "./backend-message.mjs";
import { FerryCard, FerrySetup, SetupBack, SetupChooser } from "./ferry-setup.jsx";
import { chooseFerryManual } from "./ferry-chain.mjs";
import { StatusIcon } from "./status-icon";
import { onCloseMenus } from "./menu-placement.mjs";
import { isInert } from "./inert.mjs";
import { useTypingBack } from "./typing-focus.js";
import { PageLayer, overPage, useCoversPage } from "./page-layer.js";
import { useTrayState } from "./tray-page";
import { gateState } from "./tray-state.mjs";
import { AccountLockContext } from "./account-lock.js";
import { VerifyButton } from "./system-verify";
import { createSessionBootstrapper } from "./workbench-dialog-state.mjs";
import { stepFailure } from "./error-message.mjs";
import { lockLimitMs } from "./quit-lock.mjs";
import { usePress } from "./use-press.js";
import { useWindowVisibility } from "./window-visibility";
import { workbenchConnection } from "./workbench-connection.mjs";

const AccountContext = createContext(null);
export const useAccount = () => useContext(AccountContext);
const localDesktop = () => getClientContext().desktop_gateway && !isRemoteClient();
const trustedLogin = (action, password, systemProof) => api("/client/trusted-login", {
  action, password, system_proof: systemProof || undefined, connection_id: getClientContext().connection_id,
});
const credentialPresent = (status) => status === "available" || status === "authentication_required";
// The backend's answer to a wrong password (account_store.go).
const wrongPassword = (error) => error?.status === 400 &&
  ["密码不正确", translate("密码不正确")].some((text) => String(error.message).includes(text));
const says = (error, text) => [text, translate(text)].some((value) => String(error?.message || "").includes(value));
// The backend's wrong-key refusal (account_recovery.go errRecoveryKeyWrong),
// in either language: the message is translated before it gets here.
const keyWrong = (error) => says(error, "恢复密钥不正确或已失效，请核对保存的最新密钥");
// What refused a proof (AccountProof): the password, the account name, or a
// system proof that was used or too old (account_proof.go). Each shows in
// its own control, not on a line of its own.
export const proofRefusal = (error) => wrongPassword(error) ? "password"
  : says(error, "账户名不一致") ? "name"
    : says(error, "系统账户验证已失效，请重新验证") ? "expired" : "";
// useProof holds what confirms an action in a dialog (AccountProof) and its
// refusals: refuse(error) answers whether the error was the proof's.
export function useProof() {
  const [proof, setProof] = useState({});
  const [refusals, setRefusals] = useState({ wrong: 0, nameWrong: 0, invalidate: 0 });
  const refuse = (error) => {
    const kind = proofRefusal(error);
    if (!kind) return false;
    setProof({});
    const field = { password: "wrong", name: "nameWrong", expired: "invalidate" }[kind];
    setRefusals((previous) => ({ ...previous, [field]: previous[field] + 1 }));
    return true;
  };
  const reset = () => { setProof({}); setRefusals({ wrong: 0, nameWrong: 0, invalidate: 0 }); };
  return { proof, setProof, refusals, refuse, reset };
}

export function AccountProvider({ children }) {
  const [account, setAccount] = useState(null);
  // Why the session could not begin or be taken up again (重新连接), and why
  // the account cannot be read any more: that by the workbench's own rule for
  // a lost connection, so a break of a second is not said on the lock either.
  const [error, setError] = useState("");
  const [lost, setLost] = useState("");
  const link = useRef(null);
  const windowVisible = useWindowVisibility();
  useEffect(() => { link.current?.watch(windowVisible); }, [windowVisible]);
  const [deviceCheck, setDeviceCheck] = useState(null);
  const deviceKey = JSON.stringify([account?.device_binding, account?.devices?.automatic, account?.devices?.biometric]);
  const deviceSupport = deviceCheck?.key === deviceKey ? deviceCheck.value : null;
  const [deviceNotice, setDeviceNotice] = useState("");
  const [recovery, setRecovery] = useState(null);
  // Counts sign-outs: the workbench kept under the lock closes with one.
  const unlockedRef = useRef(false);
  useEffect(() => { unlockedRef.current = Boolean(account?.unlocked); }, [account?.unlocked]);
  const sequence = useRef(0);
  const reconnectRef = useRef(null);
  const refresh = async () => {
    const current = ++sequence.current;
    const value = await api("/account");
    if (sequence.current === current) {
      setAccount(value);
      setError("");
    }
    return value;
  };
  // 锁定 covers the workbench from the press on (AccountGate), and the lock
  // takes the cover's place once the backend has locked. An account read
  // that left before it still says unlocked: only the answer counts, or a read
  // that says locked, as the answer can take longer or get lost.
  const lockPress = usePress();
  const lockSeen = useRef(null);
  useEffect(() => { if (account && !account.unlocked) lockSeen.current?.(); }, [account?.unlocked]);
  const lock = () => lockPress.run(async () => {
    // The workbench's requests wait from now, so the ones the lock cuts short
    // are read again after unlocking (api.js).
    holdWorkbenchRequests({ kept: true, locked: true });
    const request = new AbortController();
    const seen = new Promise((resolve) => { lockSeen.current = resolve; });
    // A backend that does not answer keeps nobody behind the cover.
    const timer = setTimeout(() => request.abort(new Error(translate("后台 {0} 秒内没有回答", lockLimitMs / 1000))), lockLimitMs);
    try {
      const view = await Promise.race([api("/account/lock", {}, undefined, {}, { signal: request.signal }), seen]);
      if (view) { ++sequence.current; setAccount(view); }
    } catch (e) {
      // It is locked already; api() has said so.
      if (e.status === 423) return;
      // It can have locked all the same, with only its answer lost.
      refresh().catch(() => {});
      throw new Error(stepFailure("锁定失败，原因是{0}", "/account/lock", e.message, translate), { cause: e });
    } finally {
      clearTimeout(timer);
      lockSeen.current = null;
    }
  });
  const act = async (action, input = {}) => {
    if (action === "lock") return lock();
    const current = ++sequence.current;
    const value = await api(`/account/${action}`, input);
    const { recovery_key: recoveryKey, ...view } = value;
    if (recoveryKey) {
      // A status read started during this write must not replace its result or
      // discard the only response containing the newly generated secret.
      ++sequence.current;
      setRecovery({ key: recoveryKey, binding: view.device_binding, username: view.username, created: action === "create",
        reset: action === "recovery-reset" || action === "forgot-reset", cleared: action === "forgot-reset" });
      setAccount(view);
    } else if (sequence.current === current) setAccount(view);
    return value;
  };
  useEffect(() => {
    if (recovery && account && (recovery.binding !== account.device_binding || (!recovery.reset && !account.unlocked))) setRecovery(null);
  }, [account?.device_binding, account?.unlocked, recovery]);
  useEffect(() => {
    if (!account || deviceSupport !== null) return;
    if (!nativeAvailable()) { setDeviceCheck({ key: deviceKey, value: { supported: false } }); return; }
    let live = true;
    native("accountDevice", { operation: "status" })
      .then((value) => { if (live) setDeviceCheck({ key: deviceKey, value: value || { supported: false } }); })
      .catch(() => { if (live) setDeviceCheck({ key: deviceKey, value: { supported: false } }); });
    return () => { live = false; };
  }, [Boolean(account), deviceKey, deviceSupport]);
  const deviceAction = async (operation, kind) => {
    if (!deviceSupport?.device_status) throw new Error("当前应用启动器需要更新，请重新安装完整的 Cage lite 应用后再设置快捷登录。");
    try {
      await native("accountDevice", { operation, kind });
    } finally {
      // Failed enrollment may have revoked its server record. Reconcile both
      // sides after failures too, including a credential removed while open.
      await refresh();
      setDeviceCheck(null);
    }
  };
  useEffect(() => {
    let live = true,
      timer;
    const connection = link.current = workbenchConnection({
      send: (signal) => api("/account", undefined, undefined, {}, { signal }),
      onChange: setLost,
      watching: windowVisible,
    });
    const poll = async () => {
      const current = ++sequence.current;
      try {
        const value = await connection.read();
        if (sequence.current === current) {
          setAccount(value);
          setError("");
        }
      } catch {
        /* Keep the last state; the connection says why (lost). */
      }
      if (live) timer = setTimeout(poll, document.hidden ? 10000 : 2500);
    };
    // A failed first /session keeps its token: reconnecting retries it and
    // then starts polling, rather than only refreshing a session never made.
    const bootstrap = createSessionBootstrapper({
      initialToken: location.hash.slice(1),
      postSession: (token) => api("/session", { token }),
      clearHash: () => history.replaceState(null, "", location.pathname),
      onReady: () => window.dispatchEvent(new Event("cage-session-ready")),
      startPolling: () => { if (live) void poll(); },
      refresh,
      onError: (message) => { if (live) setError(message); },
    });
    reconnectRef.current = () => bootstrap().catch(() => {});
    const locked = () => {
      // The workbench stays under the lock and its reads are refused until
      // unlock: only the first refusal is news.
      if (!unlockedRef.current) return;
      // A 423 can follow a controller restart or directory change. Do not
      // auto-unlock using the previous account's cached Keychain status.
      setDeviceCheck(null);
      setAccount((previous) =>
        previous ? { ...previous, unlocked: false } : previous,
      );
      refresh().catch(() => {});
    };
    void bootstrap().catch(() => {});
    window.addEventListener("cage-account-locked", locked);
    return () => {
      live = false;
      sequence.current++;
      clearTimeout(timer);
      connection.dispose();
      link.current = reconnectRef.current = null;
      window.removeEventListener("cage-account-locked", locked);
    };
  }, []);
  // The Windows shell reloads the page with a fresh session token; elsewhere
  // the first session is retried in place.
  const reconnect = () => {
    if (nativeAvailable()) {
      void native("reconnect").catch(() => reconnectRef.current?.());
      return;
    }
    void reconnectRef.current?.();
  };
  return (
    <AccountContext.Provider value={{ account, error: lost || error, refresh, reconnect, act, lockPhase: lockPress.phase, deviceSupport, deviceAction, deviceNotice, setDeviceNotice, recovery: recovery?.binding === account?.device_binding ? recovery : null, dismissRecovery: () => setRecovery(null), recheckDevices: () => setDeviceCheck(null) }}>
      {children}
    </AccountContext.Provider>
  );
}

export function AccountAvatar({ account, large = false }) {
  const initial = Array.from(
    account?.username?.trim() || "C",
  )[0].toLocaleUpperCase();
  return (
    <span
      className={`account-avatar ${large ? "large" : ""}`}
      aria-hidden="true"
    >
      {account?.avatar ? <img src={account.avatar} alt="" /> : initial}
    </span>
  );
}

function PasswordField({
  label,
  value,
  onChange,
  autoComplete = "current-password",
  // The lock names the field inside it and carries its submit button there.
  inline = false,
  action = null,
  // Counts wrong passwords: each one shakes the field, emptied, and says so
  // where the name stood, in red until typing starts again.
  wrong = 0,
  // Inline fields take the focus; the second of a pair does not.
  focus = inline,
  // What the emptied field says after a wrong entry.
  wrongText = "密码不正确",
  // What is wrong with it, at the end of its name's line (ferry-setup.css).
  state = "",
  onKeyDown,
}) {
  const tr = useTranslation();
  const [visible, setVisible] = useState(false);
  const [shaking, setShaking] = useState(false);
  const input = useRef(null);
  const id = useId();
  useEffect(() => {
    if (!wrong) return;
    setShaking(true);
    input.current?.focus();
  }, [wrong]);
  return (
    <div className="account-field">
      <span className={inline ? "sr-only" : "ferry-label"}><label htmlFor={id}>{label}</label>
        {state && <span className="account-error ferry-field-state" role="alert">{state}</span>}</span>
      <span className={`password-input${action ? " with-action" : ""}${shaking ? " wrong" : ""}`}>
        <input
          ref={input}
          id={id}
          type={visible ? "text" : "password"}
          value={value}
          aria-invalid={shaking || undefined}
          onChange={(e) => { setShaking(false); onChange(e.target.value); }}
          onKeyDown={onKeyDown}
          autoComplete={autoComplete}
          autoFocus={focus || undefined}
          placeholder={shaking ? tr(wrongText) : inline ? label : undefined}
          maxLength={1024}
        />
        <button
          type="button"
          className="icon-button"
          aria-label={tr(visible ? "隐藏{0}" : "显示{0}", label)}
          onClick={() => setVisible(!visible)}
        >
          {visible ? <EyeOff size={16} /> : <Eye size={16} />}
        </button>
        {action}
      </span>
    </div>
  );
}

export function AccountGate({ children }) {
  const tr = useTranslation();
  const { account, error: connectionError, refresh, act, lockPhase, deviceSupport, deviceAction, setDeviceNotice, recovery } = useAccount();
  // The Ferry first run waits here while its new account's recovery key is
  // shown, then goes on with its steps.
  const recoveryWaiters = useRef([]);
  useEffect(() => {
    if (!recovery) recoveryWaiters.current.splice(0).forEach((resolve) => resolve());
  }, [recovery]);
  const [username, setUsername] = useState("");
  const [password, setPassword] = useState("");
  const [confirmation, setConfirmation] = useState("");
  const [rememberLogin, setRememberLogin] = useState(null);
  const [busy, setBusy] = useState(false);
  const { error, lost, setError, fail } = useFailure(connectionError);
  const [recovering, setRecovering] = useState(false);
  // First run: null (choose), "cage" (the form below), "ferry" (FerrySetup),
  // "done" (Ferry finished or left). Then the official first run continues:
  // the recovery key of the account just made, then initialization.
  const [setupMode, setSetupMode] = useState(null);
  // 从 Cage 配置 made the account: its welcome, before there is a workbench.
  // A later new key (设置 → 账户) shows over the workbench instead.
  const welcoming = setupMode === "cage" && Boolean(recovery?.created);
  const [wrong, setWrong] = useState(0);
  const unlocked = Boolean(account?.unlocked);
  // Once open, the workbench stays on the page under the lock:
  // locking lays a veil over it and unlocking lifts the veil. Signing out
  // closes it; the next sign-in opens a new one.
  const [kept, setKept] = useState(false);
  useEffect(() => { if (unlocked) setKept(true); }, [unlocked]);
  const covering = !unlocked && kept && Boolean(account?.exists);
  // 锁定 was pressed and is not answered yet. Not locked, so the workbench
  // goes on under the veil, but it can be neither seen nor used.
  const locking = lockPhase !== "idle" && (unlocked || covering);
  const veiled = covering || locking;
  // The workbench's requests wait under the lock (api.js). Checked again at
  // every account read, so a hold from a stale refusal ends with it.
  useEffect(() => { holdWorkbenchRequests({ kept: unlocked || covering, locked: veiled }); }, [unlocked, covering, veiled, account]);
  useEffect(() => () => holdWorkbenchRequests({ kept: false, locked: false }), []);
  // The veil and a new recovery key are drawn over the whole page, SSH
  // dialogs included (page-layer.js).
  const { place } = useContext(PageLayer);
  useCoversPage(setupMode !== "ferry" && !welcoming && (veiled || (unlocked && Boolean(recovery))));
  // The veil fades out over the workbench after unlocking.
  const [lifting, setLifting] = useState(false);
  const wasVeiled = useRef(false);
  useEffect(() => {
    const lifted = wasVeiled.current && !veiled && unlocked;
    wasVeiled.current = veiled;
    if (!lifted) return;
    setLifting(true);
    const timer = setTimeout(() => setLifting(false), 220);
    return () => clearTimeout(timer);
  }, [veiled, unlocked]);
  useTrayState(gateState({ account, disconnected: Boolean(connectionError), ferrySetup: setupMode === "ferry", recoveryKey: Boolean(recovery) }));
  const automaticAttempt = useRef("");
  const gateAcknowledged = useRef(false);
  const trustedAttempt = useRef(false);
  const enterTrusted = async (action) => {
    setBusy(true); setError("");
    try { await trustedLogin(action); await refresh(); }
    catch (e) {
      // While an account is deleted it is read as locked first: signing in
      // then fails for want of it, which is no news to the first setup.
      const left = e.unreachable ? null : await refresh().catch(() => null);
      if (left?.exists !== false) fail(e);
    }
    finally { setBusy(false); }
  };
  // An account deleted while this window is open leaves nothing it had
  // typed, chosen or failed at to the next first setup.
  const hadAccount = useRef(false);
  useEffect(() => {
    if (!account) return;
    if (hadAccount.current && !account.exists) {
      setSetupMode(null); setRecovering(false); setRememberLogin(null);
      setUsername(""); setPassword(""); setConfirmation(""); setError("");
    }
    hadAccount.current = Boolean(account.exists);
  }, [account]);
  useEffect(() => {
    if (account?.unlocked) { trustedAttempt.current = false; setRememberLogin(null); return; }
    if (!account || !localDesktop() || trustedAttempt.current || account.require_authentication) return;
    if (!(account.trusted_local || account.trusted_login)) return;
    trustedAttempt.current = true;
    void enterTrusted("resume");
  }, [account?.unlocked, account?.exists, account?.guest_system, account?.trusted_local, account?.trusted_login, account?.require_authentication]);
  useEffect(() => {
    if (!account || account.unlocked || connectionError || gateAcknowledged.current || !nativeAvailable()) return;
    // A working lock/setup screen is a valid upgraded UI. Waiting for the
    // user's password would incorrectly leave the native update unconfirmed.
    native("workbenchReady").then((accepted) => {
      if (accepted === true) gateAcknowledged.current = true;
    }).catch(() => {});
  }, [Boolean(account), account?.unlocked, connectionError]);
  useEffect(() => {
    const id = account?.devices?.automatic;
    if ((account?.trusted_login && localDesktop()) || !id || account.unlocked || account.require_authentication || !deviceSupport?.supported || deviceSupport.device_status?.automatic !== "available" || automaticAttempt.current === id) return;
    automaticAttempt.current = id;
    setBusy(true);
    deviceAction("unlock", "automatic").catch(fail).finally(() => setBusy(false));
  }, [account?.unlocked, account?.devices?.automatic, account?.require_authentication, deviceSupport]);
  // After creating an account: remember this computer (desktop) or enrol automatic login.
  const rememberAfterCreate = async (remember, secret) => {
    if (localDesktop()) {
      try {
        await trustedLogin(remember ? "enable" : "disable", secret);
        await refresh();
      } catch (e) {
        setDeviceNotice(remember ? translate("已登录，记住我未能开启：{0}。可在「设置 → 账户」中重试。", e.message) : translate("已登录，记住我未能关闭：{0}。可在「设置 → 账户」中重试。", e.message));
      }
    } else if (remember && deviceSupport?.supported && deviceSupport.device_status) {
      try { await deviceAction("enable", "automatic"); }
      catch (e) { setDeviceNotice(translate("账户已创建，记住登录未能开启：{0}。可在「设置 → 账户」中重试。", e.message)); }
    }
  };
  const quitButton = nativeAvailable() && (
    <button
      className="text-button account-exit-app"
      onClick={() => native("quitNow").catch((e) => setError(e.message))}
    >
      {account?.background_running ? tr("退出应用，后台继续运行") : tr("退出 Cage lite")}
    </button>
  );
  if (setupMode === "ferry") return (
    <main className="account-gate">
      <StartupBrand label={tr("首次设置")} />
      {recovery && <FirstRunWelcome ferry />}
      {/* Kept mounted under the recovery key: its steps wait for it. */}
      <div style={{ display: recovery ? "none" : "contents" }}>
        <FerrySetup
          account={account}
          act={act}
          rememberLogin={rememberAfterCreate}
          waitRecovery={() => new Promise((resolve) => recoveryWaiters.current.push(resolve))}
          onBack={() => setSetupMode(null)}
          onManual={() => setSetupMode("done")}
          onDone={() => setSetupMode("done")}
        />
      </div>
    </main>
  );
  if (welcoming) return (
    <main className="account-gate">
      <StartupBrand label={tr("首次设置")} />
      <FirstRunWelcome />
    </main>
  );
  // The same two places whether locked or not, so the workbench keeps its
  // state: first the workbench, then the veil over it.
  const workbench = (unlocked || covering) && (
    <div key="workbench" className="account-workbench" inert={veiled || Boolean(recovery) || undefined}>
      <AccountLockContext.Provider value={covering}>{children}</AccountLockContext.Provider>
    </div>
  );
  const lockFrame = (content) => covering
    ? <>{workbench}{overPage(<main key="veil" className="account-gate account-veil">{content}{quitButton}</main>, place, "veil")}</>
    : <main className="account-gate"><StartupBrand label="" />{content}{quitButton}</main>;
  // A new recovery key over the workbench, which keeps its place (设置 →
  // 账户 stays open under it); with no workbench, on its own.
  if (recovery) return workbench ? <>{workbench}{overPage(<RecoveryKeyScreen key="veil" veil />, place, "veil")}</> : <RecoveryKeyScreen />;
  // The veil is the lock's own: AccountLock then comes into it as it stands.
  if (locking) return <>{workbench}{overPage(<main key="veil" className="account-gate account-veil">
    <p className="account-lock-wait" role="status">{lockPhase === "busy" && <><StatusIcon state="busy" />{tr("正在锁定")}</>}</p>
  </main>, place, "veil")}</>;
  if (unlocked) return <>{workbench}{lifting && overPage(<div key="veil" className="account-gate account-veil lifting" aria-hidden="true" />, place, "veil")}</>;
  if (recovering) return lockFrame(<AccountRecovery onBack={() => setRecovering(false)} onReset={() => { setRecovering(false); setPassword(""); setConfirmation(""); setRememberLogin(false); setError(""); }} />);
  const creating = account && !account.exists;
  if (creating && !account.trusted_local && setupMode === null) return (
    <main className="account-gate">
      <StartupBrand label={tr("首次设置")} />
      <SetupChooser onCage={() => { chooseFerryManual(true); setSetupMode("cage"); }} onFerry={() => setSetupMode("ferry")} />
    </main>
  );
  const rememberThisDevice = rememberLogin ?? Boolean(creating || account?.trusted_login || account?.devices?.automatic);
  // 创建 waits for the name and both passwords, 解锁 for the password: its
  // button stays off and Enter does nothing, with no bubble of the
  // browser's own (UI scan 12-14).
  const ready = creating ? Boolean(username.trim() && password && confirmation) : Boolean(password);
  const submit = async (event) => {
    event?.preventDefault();
    if (busy || !ready) return;
    if (creating && password !== confirmation) {
      setError("两次密码不一致");
      return;
    }
    setBusy(true);
    setError("");
    try {
      await act(
        creating ? "create" : "unlock",
        creating
          ? { username, password, confirm_password: confirmation }
          : { password },
      );
      if (localDesktop() || creating) await rememberAfterCreate(rememberThisDevice, password);
      setPassword("");
      setConfirmation("");
    } catch (e) {
      // A wrong password shakes the field, cleared for the next try.
      if (!creating && wrongPassword(e)) { setPassword(""); setWrong((count) => count + 1); }
      else fail(e);
    } finally {
      setBusy(false);
    }
  };
  if (!creating) return lockFrame(<AccountLock
    account={account} connectionError={connectionError} busy={busy} error={error} lost={lost}
    password={password} setPassword={setPassword} submit={submit} wrong={wrong}
    remember={localDesktop() ? rememberThisDevice : null} setRemember={setRememberLogin}
    deviceSupport={deviceSupport} enterTrusted={enterTrusted}
    unlockBiometric={async () => {
      setBusy(true); setError("");
      try { await deviceAction("unlock", "biometric"); }
      catch (e) { fail(e); }
      finally { setBusy(false); }
    }}
    onForgot={() => { setPassword(""); setError(""); setRecovering(true); }}
  />);
  const createLabel = isRemoteClient() ? tr("创建云端账户") : tr("创建本地账户");
  const firstRun = (card) => (
    <main className="account-gate">
      <StartupBrand label={tr("首次设置")} />
      {card}
    </main>
  );
  const head = (title) => <>
    <CageLogo className="ferry-card-mark account-welcome-logo" mood="idle" hello="setup" />
    <h1>{title}</h1>
  </>;
  if (account.trusted_local) return firstRun(
    <FerryCard
      label={createLabel}
      head={head(createLabel)}
      body={!localDesktop() && <p className="account-create-note">{tr("请回到受信任的桌面设置账户密码，再从此处登录。")}</p>}
      status={error ? <p className="account-error" role="alert">{tr(error)}</p> : <LocalNote />}
      actions={localDesktop() && <button type="button" className="primary account-submit" disabled={busy} onClick={() => enterTrusted("resume")}>{busy ? tr("正在进入…") : tr("重新进入本机工作区")}</button>}
    />
  );
  // Two passwords that differ are said beside the second one.
  const differ = error === "两次密码不一致";
  const failure = differ ? connectionError : error || connectionError;
  return firstRun(
    <FerryCard
      className="account-create"
      label={createLabel}
      help="account"
      back={<SetupBack disabled={busy} onClick={() => { setError(""); setSetupMode(null); }} />}
      head={head(tr("从 Cage 配置"))}
      onSubmit={submit}
      body={<fieldset disabled={busy}>
        <label className="account-field">
          {tr("用户名")}
          <input
            autoFocus
            autoComplete="username"
            maxLength={40}
            value={username}
            onChange={(e) => setUsername(e.target.value)}
            placeholder={tr("你希望怎样被称呼")}
          />
        </label>
        <PasswordField label={tr("设置密码")} value={password} onChange={setPassword} autoComplete="new-password" />
        <PasswordField label={tr("确认密码")} value={confirmation} onChange={setConfirmation} autoComplete="new-password" state={differ && tr(error)} />
      </fieldset>}
      // Above the button, where a failure takes the note's place: the fields
      // stay where they are.
      status={<>
        {(localDesktop() || (deviceSupport?.supported && deviceSupport.device_status)) && (
          <label className="account-device-option check-line">
            <span><strong>{localDesktop() ? tr("记住我") : tr("记住登录")}</strong></span>
            <input type="checkbox" role="switch" disabled={busy} checked={rememberThisDevice} onChange={(e) => setRememberLogin(e.target.checked)} />
          </label>
        )}
        {failure ? <p className="account-error" role="alert">{localizeBackendMessage(failure, tr)}</p>
          : deviceSupport?.supported && !deviceSupport.device_status ? <p className="field-help" role="status">{tr("当前应用启动器需要更新，暂时无法检查快捷登录状态。请先用密码进入，并重新安装完整的 Cage lite 应用。")}</p>
            : <LocalNote />}
      </>}
      actions={<button
        className="primary account-submit"
        disabled={busy || !ready || (!localDesktop() && nativeAvailable() && deviceSupport === null)}
      >
        {busy ? tr("正在创建账户…") : createLabel}
      </button>}
    />
  );
}

// LocalNote says where the account is kept.
function LocalNote() {
  const tr = useTranslation();
  return <p className="account-local-note"><LockKeyhole size={13} aria-hidden="true" />{isRemoteClient() ? tr("账户存于云端主机") : tr("账户仅存于本机")}</p>;
}

// useFailure holds why the last action on the lock failed. lost: the backend
// could not be reached; that goes once it can be again, at the account's next
// read (each gives a new account) or once connectionError, theirs, is over.
function useFailure(connectionError) {
  const { account } = useAccount();
  const [failure, setFailure] = useState({ error: "", lost: false });
  const setError = (error) => setFailure({ error, lost: false });
  const fail = (e) => setFailure({ error: e.message, lost: Boolean(e.unreachable || [502, 504].includes(e.status)) });
  useEffect(() => {
    if (!connectionError) setFailure((previous) => previous.lost ? { error: "", lost: false } : previous);
  }, [connectionError, account]);
  return { ...failure, setError, fail };
}
// LockFailure says why it failed, or that the backend cannot be reached. Then
// 重新连接 goes under it: the page's own is beneath the veil.
function LockFailure({ error, lost }) {
  const tr = useTranslation();
  const { error: connectionError, reconnect } = useAccount();
  if (!error && !connectionError) return null;
  return <>
    <p className="account-error" role="alert">{localizeBackendMessage(error || connectionError, tr)}</p>
    {(lost || connectionError) && <button type="button" onClick={reconnect}>{tr("重新连接")}</button>}
  </>;
}

// AccountLock unlocks an account that exists: the page at start, and the veil
// over the workbench once it has been open. Names and states
// only: the account, whether its environment runs, the password.
function AccountLock({
  account, connectionError, busy, error, lost, password, setPassword, submit, wrong,
  remember, setRemember, deviceSupport, enterTrusted, unlockBiometric, onForgot,
}) {
  const tr = useTranslation();
  // Shown once the account is read, at its final size (no jump).
  if (!account && !connectionError) return <div className="account-entry-pending"><p className="sr-only" role="status">{tr("正在连接 Cage lite")}</p></div>;
  const status = deviceSupport?.device_status || {};
  const stored = isRemoteClient() ? tr("存于云端主机") : tr("仅存于本机");
  return (
    <section className="account-lock" aria-label={tr("解锁 Cage lite")}>
      {account ? <>
        <AccountAvatar account={account} large />
        <h1>{account.username}</h1>
        {account.background_running && <p className="account-lock-state"><i aria-hidden="true" />{tr("环境运行中")}</p>}
      </> : <h1>{tr("正在连接 Cage lite")}</h1>}
      {account?.trusted_local && <div className="account-trust-choice">
        <p>{!localDesktop() && tr("请回到受信任的桌面设置账户密码，再从此处登录。")}</p>
        {localDesktop() && <button className="quiet-button" disabled={busy} onClick={() => enterTrusted("resume")}>{busy ? tr("正在进入…") : tr("重新进入本机工作区")}</button>}
        <LockFailure error={error} lost={lost} />
      </div>}
      {account && !account.trusted_local && (
        <form noValidate onSubmit={submit}>
          <fieldset disabled={busy}>
            <PasswordField
              label={tr("账户密码")}
              value={password}
              onChange={setPassword}
              inline
              wrong={wrong}
              action={<button className="account-lock-go" aria-label={tr("解锁 Cage lite")} title={tr("解锁 Cage lite")} disabled={busy || !password}>
                {busy ? <LoaderCircle size={16} className="spin" /> : <ArrowRight size={16} />}
              </button>}
            />
            {/* Said to screen readers only; the field shows it. */}
            {wrong > 0 && <p key={wrong} className="sr-only" role="alert">{tr("密码不正确")}</p>}
            <LockFailure error={error} lost={lost} />
            {Object.values(status).includes("missing") && (
              <p className="field-help" role="status">{tr("当前目录的快捷登录凭据缺失或已失效。请用密码解锁，再到「设置 → 账户 → 登录与解锁」重新开启。")}</p>
            )}
            {Object.values(status).includes("unavailable") && (
              <p className="field-help" role="status">{tr("暂时无法检查系统钥匙串，请先用密码解锁。快捷登录授权记录已保留。")}</p>
            )}
            {deviceSupport?.supported && !deviceSupport.device_status && (
              <p className="field-help" role="status">{tr("当前应用启动器需要更新，暂时无法检查快捷登录状态。请先用密码进入，并重新安装完整的 Cage lite 应用。")}</p>
            )}
            {deviceSupport?.supported && credentialPresent(status.biometric) && account.devices?.biometric && (
              <button type="button" className="quiet-button account-submit" disabled={busy} onClick={unlockBiometric}>
                <Fingerprint size={18} />{tr("使用 Touch ID 解锁")}
              </button>
            )}
            <div className="account-lock-options">
              {remember !== null && <label className="account-lock-remember">
                <input type="checkbox" role="switch" checked={remember} onChange={(e) => setRemember(e.target.checked)} />
                {tr("记住我")}
              </label>}
              <button type="button" className="text-button" onClick={onForgot}>{tr("忘记密码？")}</button>
            </div>
          </fieldset>
        </form>
      )}
      {!account && <LockFailure />}
      <p className="account-lock-note">
        <LockKeyhole size={13} aria-hidden="true" />
        <span>{stored}</span>
        {account && !account.trusted_local && !account.recovery_ready && <>
          <span aria-hidden="true">·</span>
          <span title={tr("此账户尚未设置恢复密钥。登录后前往「设置 → 账户」设置。")}>{tr("未设置恢复密钥")}</span>
        </>}
      </p>
    </section>
  );
}

// Copy and save a new recovery key; each answers what to say.
async function copyRecoveryKey(key) {
  try { await writeClipboard(key); return "恢复密钥已复制，请粘贴到密码管理器。"; }
  catch { return "未能复制，请选中上方完整密钥，手动复制并保存。"; }
}
async function saveRecoveryKey(key) {
  try {
    if (nativeAvailable()) return await native("saveRecoveryKey", { key }) ? "恢复密钥文件已保存，请妥善保管。" : "";
    const url = URL.createObjectURL(new Blob([`${key}\n`], { type: "text/plain;charset=utf-8" }));
    const link = document.createElement("a"); link.href = url; link.download = "账户恢复密钥.txt"; link.click();
    setTimeout(() => URL.revokeObjectURL(url), 1000);
    return "请确认恢复密钥文件已保存到安全位置。";
  } catch { return "未能保存文件，请重试或复制完整密钥到密码管理器。"; }
}

// RecoveryKeyCard is a new recovery key with its copy and save buttons, and
// under it what they did. titled: the card names itself.
function RecoveryKeyCard({ recovery, titled = false }) {
  const tr = useTranslation();
  const [notice, setNotice] = useState("");
  return <>
    <div className="account-key-card">
      {titled && <p className="account-key-title"><KeyRound size={15} aria-hidden="true" />{tr("恢复密钥")}<span>{tr("仅显示一次")}</span></p>}
      <code aria-label={tr("恢复密钥")}>{recoveryKeyLines(recovery.key)}</code>
      <div className="account-key-actions">
        <button type="button" onClick={async () => setNotice(await copyRecoveryKey(recovery.key))}><Copy size={15} />{tr("复制")}</button>
        <button type="button" onClick={async () => { const said = await saveRecoveryKey(recovery.key); if (said) setNotice(said); }}><Download size={15} />{tr("下载")}</button>
      </div>
    </div>
    <p className="account-step-note" role="status">{notice ? tr(notice) : !titled && tr("仅显示一次")}</p>
  </>;
}

// RecoveryKeyScreen shows a new recovery key once. The first run shows it in
// its welcome instead (FirstRunWelcome).
function RecoveryKeyScreen({ veil = false }) {
  const tr = useTranslation();
  const { account, recovery, dismissRecovery } = useAccount();
  const [saved, setSaved] = useState(false);
  return <main className={`account-gate${veil ? " account-veil" : ""}`}>
    <section className="account-lock account-steps" aria-label={tr("保存恢复密钥")}>
      <div className="account-step">
        <span className="account-step-icon" aria-hidden="true"><KeyRound size={30} strokeWidth={1.8} /></span>
        <h1>{recovery.reset ? tr("密码已重置") : tr("保存恢复密钥")}</h1>
        <p className="account-step-who"><AccountAvatar account={account || { username: recovery.username }} />{recovery.username}</p>
        {recovery.cleared && <p className="account-step-cleared">{tr("已清除")}{tr("：")}{FORGOT_CLEARED.map(([, name]) => tr(name)).join(tr("、"))}</p>}
        <RecoveryKeyCard recovery={recovery} />
        <label className="account-step-check"><input type="checkbox" checked={saved} onChange={(event) => setSaved(event.target.checked)} /><span>{tr("我已保存恢复密钥")}</span></label>
        <button className="primary account-step-submit" disabled={!saved} onClick={dismissRecovery}>{recovery.reset ? tr("返回登录") : tr("继续使用 Cage lite")}</button>
      </div>
    </section>
  </main>;
}

// FirstRunWelcome: the first run made the account, by hand or (ferry) with the
// password Ferry has just accepted. The welcome, with the recovery key under
// it; ticking 「已保存」 asks once more, with what losing both costs
// (取消 stands out, 确定 does not: the key is worth a second look).
function FirstRunWelcome({ ferry = false }) {
  const tr = useTranslation();
  const { account, recovery, dismissRecovery } = useAccount();
  const [saved, setSaved] = useState(false);
  const [confirming, setConfirming] = useState(false);
  return (
    <FerryCard
      label={tr("保存恢复密钥")}
      help="welcome"
      head={<>
        <AccountAvatar account={account || { username: recovery.username }} large />
        <h1>{tr("欢迎，{0}", recovery.username)}</h1>
        {ferry ? <p className="ferry-card-sub"><StatusIcon state="done" size={14} />{tr("已登录 Ferry")}</p>
          : <p className="ferry-card-sub"><LockKeyhole size={13} aria-hidden="true" />{isRemoteClient() ? tr("账户存于云端主机") : tr("账户仅存于本机")}</p>}
      </>}
      body={<RecoveryKeyCard recovery={recovery} titled />}
      status={<label className="account-device-option check-line">
        <input type="checkbox" checked={saved} onChange={(event) => { if (event.target.checked) setConfirming(true); else setSaved(false); }} />
        <span>{tr("我已保存恢复密钥")}</span>
      </label>}
      actions={<button type="button" className="primary account-submit" disabled={!saved} onClick={dismissRecovery}>{tr("下一步")}</button>}
    >
      {confirming && (
        <Modal
          title="确认已保存恢复密钥"
          icon={<StatusIcon state="warn" size={20} />}
          onClose={() => setConfirming(false)}
          footer={<>
            <button type="button" className="ferry-confirm-cancel" autoFocus onClick={() => setConfirming(false)}>{tr("取消")}</button>
            <button type="button" className="ferry-confirm-ok" onClick={() => { setSaved(true); setConfirming(false); }}>{tr("确定")}</button>
          </>}
        >
          <div className="ferry-confirm">
            {ferry && <p>{tr("从 Ferry 配置时，Cage 初始密码将配置为与 Ferry 密码相同。")}</p>}
            <p className="ferry-confirm-warning">{tr("Cage 密码和恢复密钥都丢失后，这台电脑上加密保存的资料（Claude 登录状态、网站密码）无法找回。")}</p>
          </div>
        </Modal>
      )}
    </FerryCard>
  );
}

// 忘记密码, one question a step in the manner of an Apple
// account sign-in: the account, a title, one field with its arrow inside.
// With a recovery key: the key, then the new password and its confirmation
// on one page. Without
// one, what the password encrypts cannot come back: those four are cleared,
// the rest stays, once the system's own account is verified, so a passer-by
// at the screen cannot (who passes that reads the disk already). Then the
// new recovery key, as after any reset.
// Every sign-in goes, not only what the password encrypts: the
// one who resets is the system's user, not necessarily whoever signed in to
// Claude, the sites and the phone. The network (proxies, Ferry) stays, to
// sign in again with.
const FORGOT_CLEARED = [
  [SquareTerminal, "Claude Code 登录"], [Monitor, "Claude Desktop 登录"], [AppWindow, "插件桌面应用登录"], [Globe2, "浏览器网站登录"],
  [GitBranch, "GitHub 命令行登录"],
  [KeyRound, "密码保险箱"], [Blocks, "插件密钥"], [Network, "Tailscale 登录"], [Server, "SSH 主机凭据"],
  [Smartphone, "手机配对"], [Fingerprint, "快捷解锁"],
];
const FORGOT_KEPT = ["环境", "项目", "会话记录", "浏览器书签与历史", "设置与代理"];
const FORGOT_BACK = { key: null, clear: "key", password: null };
// 删除账户: the account alone, back to creating one, or the
// account and everything Cage lite keeps, back to a first run. The user's own
// project folders and the downloaded setup files stay either way.
const DELETE_ACCOUNT = [[UserRound, "账户资料"], ...FORGOT_CLEARED];
const DELETE_ALL = [
  [LockKeyhole, "账户与全部登录"], [HardDrive, "环境"], [SquareTerminal, "Claude Code 会话记录"],
  [Monitor, "Claude Desktop 数据"], [Globe2, "浏览器数据"], [Folder, "项目列表"], [Settings, "设置与代理"],
];
const DELETE_KEPT = { account: FORGOT_KEPT, all: ["项目文件夹", "已下载的安装文件"] };
// Clearing the sign-ins in a running environment ends what uses them
// (account_wipe.py): said only while it runs. A draft (D-71-7).
const SIGN_IN_WIPE_ENDS = "终端里正在运行的 Claude Code 会话、浏览器、Claude Desktop 和插件桌面应用将结束运行，请确认你的工作已保存。";
// The keyless reset and deleting the account only in the Cage lite app on
// this computer: from a browser or another computer, whoever reaches the
// screen could wipe the account and take the environment. The backend must
// refuse them there as well.
export const onThisComputer = () => nativeAvailable() && !isRemoteClient();
// A recovery key: 64 hex digits in groups of 8, upper case. Typing or
// pasting is shaped so (one line); only a whole key moves on.
// Shown on its own, four groups a line.
const recoveryKeyDigits = (value) => value.replace(/[^0-9a-f]/gi, "").slice(0, 64).toUpperCase();
const recoveryKeyGroups = (value) => recoveryKeyDigits(value).match(/.{1,8}/g) ?? [];
const shapeRecoveryKey = (value) => recoveryKeyGroups(value).join("-");
const recoveryKeyLines = (value) => recoveryKeyGroups(value)
  .reduce((text, group, i) => text + (i === 0 ? "" : i === 4 ? "\n" : "-") + group, "");
function AccountRecovery({ onBack, onReset }) {
  const tr = useTranslation();
  const { account, act, error: connectionError } = useAccount();
  const first = account.recovery_ready ? "key" : "clear";
  const [step, setStep] = useState(first);
  const [way, setWay] = useState(first);
  const [backwards, setBackwards] = useState(false);
  const [code, setCode] = useState("");
  const [password, setPassword] = useState("");
  const [confirmation, setConfirmation] = useState("");
  const [busy, setBusy] = useState(false);
  const { error, lost, setError, fail } = useFailure(connectionError);
  // A wrong entry shakes its field, emptied, saying why where its name stood.
  const [wrong, setWrong] = useState({ count: 0, text: "", field: "" });
  const [keyShake, setKeyShake] = useState(false);
  const [keyMiss, setKeyMiss] = useState(0);
  // Without a key: the system's own sign-in confirms it; on a computer with
  // none, typing the account name does; away from this
  // computer, nothing does.
  const [system, setSystem] = useState(() => onThisComputer() ? "verify" : "elsewhere");
  const [name, setName] = useState("");
  // What confirmed it, sent with the reset: the proof the launcher got from
  // the system's sign-in, or the account name typed in its place.
  const [confirmed, setConfirmed] = useState({});
  const [nameShake, setNameShake] = useState(false);
  const [nameMiss, setNameMiss] = useState(0);
  // Counts proofs the reset refused (used, or too old): the verify button
  // says 验证已失效 in itself (S3).
  const [invalid, setInvalid] = useState(0);
  useEffect(() => {
    if (system !== "verify") return;
    let live = true;
    native("verifySystemAccount", { operation: "status" })
      .then((result) => { if (live && result?.available === false) setSystem("name"); })
      .catch(() => {});
    return () => { live = false; };
  }, []);
  const go = (next, back = false) => { setBackwards(back); setStep(next); setError(""); setWrong({ count: 0, text: "", field: "" }); setKeyShake(false); setNameShake(false); setInvalid(0); };
  const back = () => {
    const to = step === "password" ? way : FORGOT_BACK[step];
    if (step === "password") { setPassword(""); setConfirmation(""); }
    if (to && (to !== "key" || account.recovery_ready)) go(to, true); else onBack();
  };
  const miss = (field, text) => setWrong((previous) => ({ count: previous.count + 1, text, field }));
  const verified = (proof) => { setConfirmed({ system_proof: proof }); setWay("clear"); go("password"); };
  const missName = () => { setName(""); setNameShake(true); setNameMiss((count) => count + 1); };
  const confirmName = (event) => {
    event.preventDefault();
    if (!name.trim()) return;
    if (name.trim() === account.username) { setConfirmed({ username: name.trim() }); setWay("clear"); go("password"); return; }
    missName();
  };
  const submit = async (event) => {
    event.preventDefault();
    if (busy) return;
    // The key is checked on its own, so a wrong one is known here, not after
    // two passwords. What was typed stays, to correct it.
    if (step === "key") {
      if (recoveryKeyDigits(code).length !== 64) return;
      setBusy(true); setError(""); setKeyShake(false);
      try { await act("recovery-check", { recovery_key: code }); setWay("key"); go("password"); }
      catch (e) { if (keyWrong(e)) { setKeyShake(true); setKeyMiss((count) => count + 1); } else fail(e); }
      finally { setBusy(false); }
      return;
    }
    // As its arrow: both fields first.
    if (!password || !confirmation) return;
    if (Array.from(password).length < 8) { setPassword(""); setConfirmation(""); miss("password", "至少 8 个字符"); return; }
    if (confirmation !== password) { setConfirmation(""); miss("confirm", "两次密码不一致"); return; }
    setBusy(true); setError("");
    try {
      await act(way === "key" ? "recovery-reset" : "forgot-reset",
        { ...(way === "key" ? { recovery_key: code } : confirmed), password, confirm_password: confirmation });
      onReset();
    } catch (e) {
      if (way === "key" && keyWrong(e)) {
        setPassword(""); setConfirmation(""); go("key", true); setKeyShake(true); setKeyMiss((count) => count + 1);
      } else if (way === "clear" && ["expired", "name"].includes(proofRefusal(e))) {
        // The proof is good once, for two minutes: verify again, the button
        // saying so; or the name, emptied, says it in its field.
        setConfirmed({}); setPassword(""); setConfirmation(""); go("clear", true);
        if (proofRefusal(e) === "expired") setInvalid((count) => count + 1); else missName();
      } else fail(e);
    } finally { setBusy(false); }
  };
  const arrow = (ready, label) => <button className="account-lock-go" aria-label={label} title={label} disabled={busy || !ready}>
    {busy ? <LoaderCircle size={16} className="spin" /> : <ArrowRight size={16} />}
  </button>;
  const failure = <LockFailure error={error} lost={lost} />;
  const head = (Icon, title, tone = "") => <>
    <span className={`account-step-icon ${tone}`} aria-hidden="true"><Icon size={30} strokeWidth={1.8} /></span>
    <h1>{title}</h1>
    <p className="account-step-who"><AccountAvatar account={account} />{account.username}</p>
  </>;
  return (
    <section className="account-lock account-steps" aria-label={tr("重置密码")}>
      <button type="button" className="account-step-back" disabled={busy} onClick={back}><ChevronLeft size={18} />{tr("返回")}</button>
      <div key={step} className={`account-step${backwards ? " backwards" : ""}`}>
        {step === "key" && <form noValidate onSubmit={submit}>
          {head(KeyRound, tr("输入恢复密钥"))}
          <div className="account-field">
            <label htmlFor="account-recovery-code" className="sr-only">{tr("恢复密钥")}</label>
            <span key={keyMiss} className={`password-input with-action account-key-input${keyShake ? " wrong" : ""}`}>
              <input id="account-recovery-code" value={code} autoFocus autoComplete="off" spellCheck={false}
                aria-invalid={keyShake || undefined} placeholder={tr("恢复密钥")}
                onChange={(event) => { setKeyShake(false); setCode(shapeRecoveryKey(event.target.value)); }} />
              {/* A wrong key stays, to correct it, so the field
                  says so where its arrow was until typing starts (S5). */}
              {keyShake ? <span className="account-key-miss" aria-hidden="true">{tr("恢复密钥不正确")}</span>
                : arrow(recoveryKeyDigits(code).length === 64, tr("继续"))}
            </span>
          </div>
          {keyShake && <p key={keyMiss} className="sr-only" role="alert">{tr("恢复密钥不正确")}</p>}
          {failure}
          <button type="button" className="text-button account-step-link" onClick={() => go("clear")}>{tr("没有恢复密钥？")}</button>
        </form>}
        {step === "clear" && <div className="account-step-body">
          {head(ShieldAlert, tr("没有恢复密钥"), "danger")}
          <div className="account-step-group" role="group" aria-label={tr("将清除")}>
            <h2>{tr("将清除")}</h2>
            <ul>{FORGOT_CLEARED.map(([Icon, name]) => <li key={name}><Icon size={16} aria-hidden="true" />{tr(name)}</li>)}</ul>
          </div>
          <p className="account-step-kept"><span>{tr("保留")}</span>{FORGOT_KEPT.map((name) => tr(name)).join(tr("、"))}</p>
          {account.background_running && <p className="account-step-ends">{tr(SIGN_IN_WIPE_ENDS)}</p>}
          {failure}
          {system === "elsewhere" ? <p className="account-step-local"><Monitor size={15} aria-hidden="true" />{tr("仅限在本机操作")}</p>
            : system === "name" ? <form className="account-step-name" noValidate onSubmit={confirmName}>
              <div className="account-field">
                <label htmlFor="account-forgot-name" className="sr-only">{tr("账户名")}</label>
                <span key={nameMiss} className={`password-input with-action account-key-input account-name-input${nameShake ? " wrong" : ""}`}>
                  <input id="account-forgot-name" value={name} autoComplete="off" spellCheck={false}
                    aria-invalid={nameShake || undefined} placeholder={nameShake ? tr("账户名不一致") : tr("输入账户名")}
                    onChange={(event) => { setNameShake(false); setName(event.target.value); }} />
                  {arrow(name.trim(), tr("继续"))}
                </span>
              </div>
              {nameShake && <p key={nameMiss} className="sr-only" role="alert">{tr("账户名不一致")}</p>}
            </form>
            : <VerifyButton variant="primary" className="account-step-submit" purpose="重置 Cage lite 密码" disabled={busy}
              showVerified={false} invalidate={invalid} onProof={verified} />}
        </div>}
        {step === "password" && <form noValidate onSubmit={submit}>
          {/* What is cleared and the verification were on the step before. */}
          {head(LockKeyhole, tr("设置新密码"))}
          <div className="account-step-pair">
            {/* Enter here goes on to the confirmation (its arrow waits for both). */}
            <PasswordField label={tr("新密码")} value={password} onChange={setPassword} autoComplete="new-password" inline
              wrong={wrong.field === "password" ? wrong.count : 0} wrongText={wrong.text || "至少 8 个字符"}
              onKeyDown={(event) => {
                if (event.key !== "Enter" || event.nativeEvent.isComposing) return;
                event.preventDefault();
                if (Array.from(password).length < 8) { setPassword(""); miss("password", "至少 8 个字符"); return; }
                event.currentTarget.form?.querySelectorAll("input")[1]?.focus();
              }} />
            <PasswordField label={tr("确认新密码")} value={confirmation} onChange={setConfirmation} autoComplete="new-password" inline focus={false}
              wrong={wrong.field === "confirm" ? wrong.count : 0} wrongText={wrong.text || "两次密码不一致"}
              action={arrow(password && confirmation, way === "clear" ? tr("清除并重置密码") : tr("重置密码"))} />
          </div>
          {wrong.count > 0 && <p key={wrong.count} className="sr-only" role="alert">{tr(wrong.text)}</p>}
          {failure}
        </form>}
      </div>
    </section>
  );
}

// The account password in 设置 → 账户, or on this computer the system's
// own sign-in in its place (signed in by 记住我 or Touch ID
// with the password forgotten, 删除账户 and the rest asked for a password
// nobody knew). Signed in, the data key is already open, so even a new
// password loses nothing. On a computer without a sign-in of its own, the
// account name. value: { password } | { system_proof } | { username }.
const proofReady = (value, account) => Boolean(value.password || value.system_proof) || value.username?.trim() === account.username;
const proofInput = (value) => value.username ? { username: value.username.trim() } : value;
// NameField is the account name typed in place of a sign-in (a computer
// without one of its own, or 受信任的本机 deleting itself). A wrong name is
// said inside the emptied field, as a wrong password.
function NameField({ id, value, onChange, wrong = 0, autoFocus = false }) {
  const tr = useTranslation();
  const { account } = useAccount();
  const [shaking, setShaking] = useState(false);
  const input = useRef(null);
  useEffect(() => {
    if (!wrong) return;
    setShaking(true);
    input.current?.focus();
  }, [wrong]);
  return <div className="account-field">
    <label htmlFor={id}>{tr("账户名")}</label>
    <span className={`password-input account-name-field${shaking ? " wrong" : ""}`}>
      <input ref={input} id={id} value={value} autoFocus={autoFocus || undefined} autoComplete="off" spellCheck={false}
        aria-invalid={shaking || undefined} placeholder={shaking ? tr("账户名不一致") : account.username}
        onChange={(event) => { setShaking(false); onChange(event.target.value); }} />
    </span>
    {wrong > 0 && <p key={wrong} className="sr-only" role="alert">{tr("账户名不一致")}</p>}
  </div>;
}

// AccountProof confirms an action in a dialog. Refusals show in place:
// wrong counts wrong passwords (the field empties, shakes and
// says 密码不正确), nameWrong wrong account names, invalidate refused system
// proofs (the button says 验证已失效; a click verifies again).
// purpose is what the system's prompt says. systemOnly: the system's
// sign-in alone (an account without a password, in the password vault).
// byName: the account name stands in where the system has no sign-in. Off
// where the backend takes only a password or a system proof (保险箱, 记住我):
// there 忘记密码？ shows only with the system's sign-in.
export function AccountProof({ label, value, onChange, wrong = 0, nameWrong = 0, invalidate = 0, purpose = "验证 Cage lite 账户", systemOnly = false, byName = true }) {
  const tr = useTranslation();
  const [forgot, setForgot] = useState(systemOnly);
  const [system, setSystem] = useState("verify");
  const nameId = useId();
  useEffect(() => {
    if (systemOnly || !onThisComputer() || (byName && !forgot)) return;
    let live = true;
    native("verifySystemAccount", { operation: "status" })
      .then((result) => { if (live && result?.available === false) setSystem(byName ? "name" : "none"); })
      .catch(() => {});
    return () => { live = false; };
  }, [forgot]);
  const swap = (next) => { setForgot(next); onChange({}); };
  if (!forgot) return <div className="account-proof">
    <PasswordField label={label} value={value.password || ""} onChange={(password) => onChange({ password })} wrong={wrong} />
    {/* Said to screen readers only; the field shows it. */}
    {wrong > 0 && <p key={wrong} className="sr-only" role="alert">{tr("密码不正确")}</p>}
    {onThisComputer() && system !== "none" && <button type="button" className="text-button account-proof-switch" onClick={() => swap(true)}>{tr("忘记密码？")}</button>}
  </div>;
  return <div className="account-proof">
    {system === "name"
      ? <NameField id={nameId} value={value.username || ""} onChange={(username) => onChange({ username })} wrong={nameWrong} autoFocus />
      : <VerifyButton purpose={purpose} proven={Boolean(value.system_proof)} invalidate={invalidate}
        onProof={(proof) => onChange({ system_proof: proof })} />}
    {!systemOnly && <button type="button" className="text-button account-proof-switch" onClick={() => swap(false)}>{tr("使用密码")}</button>}
  </div>;
}

// The recovery key in 设置 → 账户: a button, the password in a dialog
// rather than a field opening inside the row; the new key then
// shows on its own screen, once.
function AccountRecoveryRow({ disabled }) {
  const tr = useTranslation();
  const { account, act } = useAccount();
  const [open, setOpen] = useState(false);
  const { proof, setProof, refusals, refuse, reset } = useProof();
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const ready = Boolean(account.recovery_ready);
  const close = () => { if (busy) return; setOpen(false); reset(); setError(""); };
  const submit = async (event) => {
    event.preventDefault();
    if (busy || !proofReady(proof, account)) return;
    setBusy(true); setError("");
    try {
      await act("recovery-generate", proofInput(proof));
      setOpen(false); reset();
    } catch (e) { if (!refuse(e)) setError(e.message); }
    finally { setBusy(false); }
  };
  return (
    <div className="settings-row" aria-label={tr("账户恢复")}>
      <div className="settings-row-copy">
        <strong>{tr("恢复密钥")}</strong>
        {!ready && <small className="account-row-warn">{tr("未生成")}</small>}
      </div>
      <div className="settings-row-control">
        <button type="button" className="quiet-button" disabled={disabled} onClick={() => setOpen(true)}>
          {ready ? tr("重新生成") : tr("生成")}
        </button>
      </div>
      {open && <Modal title={ready ? tr("重新生成恢复密钥") : tr("生成恢复密钥")} onClose={close}>
        <form className="account-password-dialog" noValidate onSubmit={submit}>
          <fieldset disabled={busy}>
            <AccountProof label={tr("账户密码")} value={proof} onChange={setProof} {...refusals} />
            {ready && <p className="account-dialog-note">{tr("旧恢复密钥将失效")}</p>}
            {error && <p className="account-error" role="alert">{localizeBackendMessage(error, tr)}</p>}
            <div className="account-password-actions">
              <button type="button" className="quiet-button" onClick={close}>{tr("取消")}</button>
              <button className="primary" disabled={!proofReady(proof, account)}>
                {busy ? tr("正在生成…") : ready ? tr("重新生成") : tr("生成")}
              </button>
            </div>
          </fieldset>
        </form>
      </Modal>}
    </div>
  );
}

// 删除账户, on this computer only: the account alone or with
// everything (a first run again). The password or the system's sign-in
// confirms it (AccountProof); an account without one (受信任的本机) types
// its name.
function AccountDeleteSettings({ disabled }) {
  const tr = useTranslation();
  const { account, act } = useAccount();
  const [open, setOpen] = useState(false);
  const [scope, setScope] = useState("account");
  const { proof, setProof, refusals, refuse, reset } = useProof();
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const byName = Boolean(account.trusted_local);
  const nameId = useId();
  const ready = byName ? proof.username?.trim() === account.username : proofReady(proof, account);
  const close = () => { if (busy) return; setOpen(false); setScope("account"); reset(); setError(""); };
  const submit = async (event) => {
    event.preventDefault();
    if (busy || !ready || disabled) return;
    setBusy(true); setError("");
    try {
      await act("delete", { scope, ...proofInput(proof) });
      // With all data, the window's own records go too: sizes, folds, last
      // readings and the names they hold.
      if (scope === "all") for (const storage of [globalThis.localStorage, globalThis.sessionStorage]) {
        try { storage?.clear(); } catch { /* Not available: nothing kept. */ }
      }
    }
    catch (e) { if (!refuse(e)) setError(e.message); setBusy(false); }
  };
  return (
    <section className="account-delete-settings" aria-label={tr("删除账户")}>
      <div className="settings-card">
        <div className="settings-row">
          <div className="settings-row-copy"><strong>{tr("删除账户")}</strong></div>
          <div className="settings-row-control">
            <button type="button" className="quiet-button account-danger-text" disabled={disabled} onClick={() => setOpen(true)}>{tr("删除")}</button>
          </div>
        </div>
      </div>
      {open && <Modal title={tr("删除账户")} onClose={close}>
        <form className="account-password-dialog account-delete-dialog" noValidate onSubmit={submit}>
          <fieldset disabled={busy}>
            <p className="account-step-who"><AccountAvatar account={account} />{account.username}</p>
            <div className="account-delete-scope picked-slide" role="radiogroup" aria-label={tr("删除范围")}>
              {[["account", "仅账户"], ["all", "账户和全部数据"]].map(([key, label]) => (
                <button key={key} type="button" role="radio" aria-checked={scope === key} onClick={() => setScope(key)}>{tr(label)}</button>
              ))}
            </div>
            <div className="account-step-group" role="group" aria-label={tr("将删除")}>
              <h2>{tr("将删除")}</h2>
              <ul>{(scope === "all" ? DELETE_ALL : DELETE_ACCOUNT).map(([Icon, label]) => <li key={label}><Icon size={16} aria-hidden="true" />{tr(label)}</li>)}</ul>
            </div>
            <p className="account-step-kept"><span>{tr("保留")}</span>{DELETE_KEPT[scope].map((label) => tr(label)).join(tr("、"))}</p>
            {account.background_running && <p className="account-step-ends">{tr(SIGN_IN_WIPE_ENDS)}</p>}
            {byName
              ? <NameField id={nameId} value={proof.username || ""} onChange={(username) => setProof({ username })} wrong={refusals.nameWrong} />
              : <AccountProof label={tr("账户密码")} value={proof} onChange={setProof} {...refusals} />}
            {error && <p className="account-error" role="alert">{localizeBackendMessage(error, tr)}</p>}
            <div className="account-password-actions">
              <button type="button" className="quiet-button" onClick={close}>{tr("取消")}</button>
              {/* disabled: a job runs (the delete takes the lock alone, account.go),
                  as for 删除 itself; a job may start with the dialog open (audit A8). */}
              <button className="primary danger" disabled={!ready || disabled}>
                {busy ? tr("正在删除…") : scope === "all" ? tr("删除账户和全部数据") : tr("删除账户")}
              </button>
            </div>
          </fieldset>
        </form>
      </Modal>}
    </section>
  );
}

// environment: { mode, label } of the environment's network, shown as a dot
// on the avatar (option B: the sidebar's own status row is gone;
// the status bar's network item opens the checklist).
// No 退出账户: one account per install, so it only locked and
// stopped the environment; 锁定 and stopping the environment are each
// elsewhere already.
export function AccountMenu({ onSettings, onStatus, environment }) {
  const tr = useTranslation();
  const { account, act, deviceNotice, setDeviceNotice } = useAccount();
  useEffect(() => {
    if (deviceNotice) { onStatus(deviceNotice, "error"); setDeviceNotice(""); }
  }, [deviceNotice]);
  const [open, setOpen] = useState(false);
  const root = useRef();
  // The menu holds the way to settings, its account pages, the look and the
  // language, and leaving; the footer's own 设置 button went (mock B).
  // The look and the language switch in place, the menu open.
  const { appearance, update: updateAppearance } = useAppearance();
  const language = useLanguageChoice();
  useEffect(() => { if (language.error) onStatus(language.error, "error"); }, [language.error]);
  const go = (section) => { setOpen(false); onSettings(section); };
  // Before the effect below that takes the focus.
  useTypingBack(open, root);
  // 本地账户 said nothing most of the time: the words after the name are
  // only a state to mind.
  const subtitle = account.trusted_local ? tr("受信任的本机") : isRemoteClient() ? tr("云端账户") : "";
  useEffect(() => {
    if (!open) return;
    root.current.querySelector('[role="menuitem"]').focus();
    const dismiss = (event) => {
      if (isInert(root.current)) return;
      if (
        event.key === "Escape" ||
        (event.type === "click" && !root.current?.contains(event.target))
      ) {
        if (event.key === "Escape") root.current?.querySelector(".account-trigger")?.focus();
        setOpen(false);
      }
    };
    window.addEventListener("click", dismiss);
    window.addEventListener("keydown", dismiss);
    const stopListening = onCloseMenus(() => setOpen(false));
    return () => {
      stopListening();
      window.removeEventListener("click", dismiss);
      window.removeEventListener("keydown", dismiss);
    };
  }, [open]);
  const perform = async (action) => {
    setOpen(false);
    try {
      await act(action);
    } catch (e) {
      onStatus(e.message, "error");
    }
  };
  return (
    <div className="account-menu-root" ref={root}>
      <button
        className="account-trigger"
        aria-label={tr("账户菜单，{0}", (account.username))}
        aria-expanded={open}
        aria-haspopup="menu"
        title={environment?.label || undefined}
        aria-describedby={environment?.label ? "account-environment-state" : undefined}
        onClick={() => setOpen(!open)}
      >
        <span className="account-avatar-status">
          <AccountAvatar account={account} />
          {environment && <i className={`status-dot ${environment.mode} account-status-dot`} aria-hidden="true" />}
        </span>
        {environment?.label && <span id="account-environment-state" hidden>{environment.label}</span>}
        <span className="account-trigger-name">
          <strong>{account.username}</strong>
          {subtitle && <small>{subtitle}</small>}
        </span>
      </button>
      {open && (
        <div className="account-menu" role="menu" aria-label={isRemoteClient() ? tr("云端账户菜单") : tr("本地账户菜单")}
          onKeyDown={(event) => {
            if (event.key !== "ArrowDown" && event.key !== "ArrowUp") return;
            event.preventDefault();
            const items = [...event.currentTarget.querySelectorAll("button:enabled")];
            const step = event.key === "ArrowDown" ? 1 : -1;
            items[(items.indexOf(event.target) + step + items.length) % items.length].focus();
          }}
        >
          <button role="menuitem" onClick={() => go("account")}><UserRound size={16} />{tr("账户")}</button>
          <button role="menuitem" onClick={() => go("vault")}><KeyRound size={16} />{tr("密码保险箱")}</button>
          <button role="menuitem" onClick={() => go("archived-sessions")}><Archive size={16} />{tr("已归档会话")}</button>
          <div className="account-menu-divider" />
          <div className="account-menu-choice">
            <Palette size={16} aria-hidden="true" />
            <span>{tr("外观")}</span>
            <div role="group" aria-label={tr("外观")} className="account-menu-segments picked-slide">
              {[["light", "浅色", Sun], ["dark", "深色", Moon], ["system", "跟随系统", Monitor]].map(([mode, label, Icon]) => (
                <button key={mode} role="menuitemradio" aria-checked={appearance.mode === mode} aria-label={tr(label)} title={tr(label)}
                  onClick={() => { if (appearance.mode !== mode) void updateAppearance((previous) => ({ ...previous, mode })); }}>
                  <Icon size={14} aria-hidden="true" />
                </button>
              ))}
            </div>
          </div>
          <div className="account-menu-choice">
            <Languages size={16} aria-hidden="true" />
            <span>{tr("语言")}</span>
            <div role="group" aria-label={tr("界面语言")} className="account-menu-segments picked-slide">
              {[["zh-CN", "中文"], ["en", "EN"]].map(([id, label]) => (
                <button key={id} role="menuitemradio" aria-checked={language.active === id} aria-busy={language.saving || undefined}
                  disabled={language.saving} onClick={() => { if (language.active !== id) void language.choose(id); }}>
                  {label}
                </button>
              ))}
            </div>
          </div>
          <div className="account-menu-divider" />
          <button role="menuitem" onClick={() => go("keyboard")}><Settings size={16} />{tr("设置")}<small>{shortcut("⌘,")}</small></button>
          <button role="menuitem" onClick={() => go("about")}><Info size={16} />{tr("关于 Cage lite")}</button>
          <div className="account-menu-divider" />
          {account.trusted_local
            ? <button role="menuitem" onClick={() => go("account")}><LockKeyhole size={16} />{tr("设置账户密码")}</button>
            : <button role="menuitem" onClick={() => perform("lock")}><LockKeyhole size={16} />{tr("锁定 Cage lite")}</button>}
          {nativeAvailable() && (
            <button role="menuitem" onClick={() => { setOpen(false); void window.cageWorkbenchAction?.("quit"); }}>
              <LogOut size={16} />{tr("退出 Cage lite")}
            </button>
          )}
        </div>
      )}
    </div>
  );
}

export function AccountSettings({ busy: environmentBusy, usageHeld = false, onDirty, onConfirm }) {
  const tr = useTranslation();
  const { account, act, refresh } = useAccount();
  const [name, setName] = useState(account.username),
    [avatar, setAvatar] = useState(account.avatar || "");
  const { proof, setProof, refusals, refuse, reset: resetProof } = useProof();
  const [password, setPassword] = useState(""),
    [confirmation, setConfirmation] = useState("");
  // A new password too short, or its confirmation different: that field
  // empties, shakes and says why in place (S7).
  const [miss, setMiss] = useState({ count: 0, field: "", text: "" });
  const missed = (field, text) => setMiss((previous) => ({ count: previous.count + 1, field, text }));
  const [busy, setBusy] = useState(false),
    [error, setError] = useState(""),
    [message, setMessage] = useState("");
  const [feedbackTarget, setFeedbackTarget] = useState("profile");
  const [passwordOpen, setPasswordOpen] = useState(false);
  // 修改密码 asks for the current password first; the new one slides out
  // once that passed. 设置账户密码 has nothing to pass.
  const [passed, setPassed] = useState(false);
  const newStage = account.trusted_local || passed;
  // A saved password says so on its own button, as every action does
  // (ActionButton: the arc, then ✓ 完成), and the dialog closes after it;
  // nothing is written under the avatar.
  const { phase: savePhase, start: startSave, finish: finishSave, reset: resetSave } = usePhase();
  const closeSaved = () => finishSave(true, () => {
    setPasswordOpen(false); setPassed(false);
    resetProof(); setPassword(""); setConfirmation(""); setMiss({ count: 0, field: "", text: "" });
  });
  const closePassword = async () => {
    if (busy || savePhase !== "idle") return;
    if ((proof.password || password || confirmation) && !(await onConfirm({ title: "放弃尚未保存的密码修改？", body: "密码修改将被丢弃，账户密码保持原样。", confirm: "放弃修改" }))) return;
    setPasswordOpen(false); setPassed(false);
    resetProof(); setPassword(""); setConfirmation(""); setMiss({ count: 0, field: "", text: "" });
    if (feedbackTarget === "password") { setError(""); setMessage(""); }
  };
  // 下一步: a password is checked here (throttled as 解锁); the system's
  // sign-in or the account name passes at once and is checked at the save,
  // which consumes the proof.
  const passCurrent = async () => {
    if (busy || !proofReady(proof, account)) return;
    setFeedbackTarget("password"); setError(""); setMessage("");
    if (!proof.password) { setPassed(true); return; }
    setBusy(true);
    try { await api("/account/verify-password", { password: proof.password }); setPassed(true); }
    catch (e) { if (!refuse(e)) setError(e.message); }
    finally { setBusy(false); }
  };
  const file = useRef();
  const changed =
    name !== account.username || avatar !== (account.avatar || "");
  useEffect(() => {
    onDirty?.(changed || Boolean(proof.password || password || confirmation));
  }, [changed, proof, password, confirmation]);
  useEffect(() => () => onDirty?.(false), []);
  const upload = async (event) => {
    setFeedbackTarget("profile");
    const selected = event.target.files?.[0];
    event.target.value = "";
    if (!selected) return;
    if (
      selected.size > 2 * 1024 * 1024 ||
      !["image/png", "image/jpeg"].includes(selected.type)
    ) {
      setError("请选择不超过 2 MB 的 PNG 或 JPEG 图片");
      return;
    }
    const reader = new FileReader();
    reader.onload = () => {
      setAvatar(reader.result);
      setError("");
      setMessage("");
    };
    reader.readAsDataURL(selected);
  };
  const save = async (event, changingPassword = false) => {
    event.preventDefault();
    if (busy) return;
    // As the buttons: 保存资料 with a changed name that is not empty (Enter
    // in the field too), 保存密码 with both new fields filled.
    if (changingPassword ? !password || !confirmation : !changed || !name.trim()) return;
    setFeedbackTarget(changingPassword ? "password" : "profile");
    if (changingPassword && Array.from(password).length < 8) {
      setPassword(""); setConfirmation(""); setError(""); missed("password", "至少 8 个字符");
      return;
    }
    if (changingPassword && password !== confirmation) {
      setConfirmation(""); setError(""); missed("confirm", "两次密码不一致");
      return;
    }
    setBusy(true);
    setError("");
    setMessage("");
    if (changingPassword) startSave();
    try {
      if (changingPassword && account.trusted_local) {
        await trustedLogin("protect", password);
        await refresh();
        closeSaved();
        return;
      }
      const value = await act(
        changingPassword ? "password" : "profile",
        changingPassword
          ? {
              ...(proof.password ? { old_password: proof.password } : proofInput(proof)),
              password,
              confirm_password: confirmation,
            }
          : { username: name, avatar },
      );
      if (changingPassword) {
        closeSaved();
      } else {
        setName(value.username);
        setAvatar(value.avatar || "");
        setMessage("账户资料已保存");
      }
    } catch (e) {
      // A proof refused at the save (the password changed meanwhile, the
      // system's sign-in too old): back to the first step, which says it.
      // The new fields go, and come back new: an old miss would shake again.
      if (changingPassword && refuse(e)) { resetSave(); setPassed(false); setMiss({ count: 0, field: "", text: "" }); }
      else { if (changingPassword) finishSave(false); setError(e.message); }
    } finally {
      setBusy(false);
    }
  };
  const feedback = (
    <>
      {error && (
        <p className="account-error" role="alert">
          {localizeBackendMessage(error, tr)}
        </p>
      )}
      {message && (
        <p className="account-saved" role="status">
          <Check size={15} />
          {tr(message)}
        </p>
      )}
    </>
  );
  return (
    <div className="account-settings">
      <form className="account-profile" noValidate onSubmit={(event) => save(event)}>
        <fieldset disabled={busy || environmentBusy}>
          <button type="button" className="account-avatar-edit" aria-label={tr("更换头像")}
            onClick={() => file.current.click()}>
            <AccountAvatar account={{ username: name, avatar }} large />
            <span className="account-avatar-overlay" aria-hidden="true"><Pencil size={24} /></span>
          </button>
          <input ref={file} type="file" accept="image/png,image/jpeg" hidden
            onChange={upload} aria-label={tr("选择头像图片")} />
          {/* The name is edited in place: its edge shows on hover; no pencil.
              The hidden copy sizes the box to the name. */}
          <span className="account-profile-name-field" title={tr("编辑用户名")}
            onClick={(event) => { if (event.target.tagName !== "INPUT") event.currentTarget.querySelector("input").focus(); }}>
            <span className="account-profile-name-size" aria-hidden="true">{name || " "}</span>
            <input className="account-profile-name" aria-label={tr("用户名")} value={name} maxLength={40} size={1}
              autoComplete="username" onChange={(e) => setName(e.target.value)} />
          </span>
          {changed && (
            <div className="account-profile-actions">
              <button className="primary" disabled={!name.trim() || busy}><Check size={16} />{tr("保存资料")}</button>
            </div>
          )}
        </fieldset>
      </form>
      {(feedbackTarget === "profile" || !passwordOpen) && feedback}
      <TokenUsagePanel onConfirm={onConfirm} held={usageHeld} />
      {passwordOpen && <Modal title={account.trusted_local ? tr("设置账户密码") : tr("修改密码")} onClose={closePassword}>
        <form className="account-password-dialog" noValidate
          onSubmit={(event) => { if (newStage) return save(event, true); event.preventDefault(); void passCurrent(); }}>
          <fieldset disabled={busy || environmentBusy}>
            {/* Kept while hidden: a refusal at the save shows in it again. */}
            {!account.trusted_local && <div className="account-current-proof" hidden={passed}>
              <AccountProof label={tr("当前密码")} value={proof} {...refusals}
                onChange={(value) => { setProof(value); if (value.system_proof) setPassed(true); }} />
            </div>}
            {!account.trusted_local && passed && <p className="account-proof-passed" role="status">
              <ShieldCheck size={16} aria-hidden="true" />{tr("已验证")}</p>}
            {newStage && <div className={`account-password-new${account.trusted_local ? "" : " slide"}`}><div>
              <PasswordField label={tr("新密码")} value={password} onChange={setPassword} autoComplete="new-password" focus={passed}
                wrong={miss.field === "password" ? miss.count : 0} wrongText="至少 8 个字符" />
              <PasswordField label={tr("确认新密码")} value={confirmation} onChange={setConfirmation} autoComplete="new-password"
                wrong={miss.field === "confirm" ? miss.count : 0} wrongText="两次密码不一致" />
            </div></div>}
            {miss.count > 0 && <p key={miss.count} className="sr-only" role="alert">{tr(miss.text)}</p>}
            {feedbackTarget === "password" && feedback}
          </fieldset>
          {/* Outside the fieldset: the save button keeps its colour while it
              turns and says 完成 (ActionButton holds clicks meanwhile). */}
          <div className="account-password-actions">
            <button type="button" className="quiet-button" disabled={environmentBusy || savePhase !== "idle"} onClick={closePassword}>{tr("取消")}</button>
            {newStage
              ? <ActionButton type="submit" className="primary" phase={savePhase} busyLabel={tr("正在保存…")}
                disabled={savePhase === "idle" && (busy || environmentBusy || (!account.trusted_local && !proofReady(proof, account)) || !password || !confirmation)}>
                {account.trusted_local ? tr("设置密码并关闭免账号登录") : tr("保存密码")}
              </ActionButton>
              : <button className="primary" disabled={busy || environmentBusy || !proofReady(proof, account)}>
                {busy ? <LoaderCircle size={16} className="spin" aria-hidden="true" /> : null}{tr("下一步")}
              </button>}
          </div>
        </form>
      </Modal>}
      <AccountDeviceSettings
        onOpenPassword={() => {
          setFeedbackTarget("password");
          setError("");
          setMessage("");
          setPassed(false);
          setPasswordOpen(true);
        }}
        passwordDisabled={busy || environmentBusy}
        recoveryDisabled={busy || environmentBusy}
      />
      {onThisComputer() && <AccountDeleteSettings disabled={busy || environmentBusy} />}
    </div>
  );
}

// 记住我 (D2): a switch, as 记住登录 and 使用 Touch ID 解锁 in
// the same card. Turning it on asks in a dialog for the password, or the
// system's sign-in in its place; turning it off needs nothing. A failure
// puts the switch back and says why under its name.
function TrustedDeviceRow() {
  const tr = useTranslation();
  const { account, refresh } = useAccount();
  const enabled = Boolean(account.trusted_login || account.devices?.automatic);
  const [open, setOpen] = useState(false);
  const { proof, setProof, refusals, refuse, reset } = useProof();
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const close = () => { if (busy) return; setOpen(false); reset(); };
  const turnOff = async () => {
    setBusy(true); setError("");
    try { await trustedLogin("disable"); await refresh(); }
    catch (e) { setError(e.message); }
    finally { setBusy(false); }
  };
  const submit = async (event) => {
    event.preventDefault();
    if (busy || !(proof.password || proof.system_proof)) return;
    setBusy(true);
    try {
      await trustedLogin("enable", proof.password, proof.system_proof);
      await refresh();
      setOpen(false); reset();
    } catch (e) {
      // A refused password or proof is said in the dialog; anything else
      // closes it, the switch back off, the reason under its name.
      if (!refuse(e)) { setOpen(false); reset(); setError(e.message); }
    } finally { setBusy(false); }
  };
  return <>
    <label className="settings-row settings-switch-row account-security-row">
      <span className="settings-row-copy">
        <strong>{tr("记住我")}</strong>
        {error && <small className="account-row-error" role="alert">{localizeBackendMessage(error, tr)}</small>}
      </span>
      <input type="checkbox" role="switch" checked={enabled || open} disabled={busy}
        onChange={(event) => {
          if (!event.target.checked) { void turnOff(); return; }
          setError(""); setOpen(true);
        }} />
    </label>
    {open && <Modal title={tr("开启记住我")} onClose={close}>
      <form className="account-password-dialog" noValidate onSubmit={submit}>
        <fieldset disabled={busy}>
          <AccountProof label={tr("账户密码")} value={proof} onChange={setProof} byName={false} {...refusals} />
          <div className="account-password-actions">
            <button type="button" className="quiet-button" onClick={close}>{tr("取消")}</button>
            <button className="primary" disabled={!(proof.password || proof.system_proof)}>
              {busy ? <LoaderCircle size={16} className="spin" aria-hidden="true" /> : null}{tr("开启")}
            </button>
          </div>
        </fieldset>
      </form>
    </Modal>}
  </>;
}

function AccountDeviceSettings({ onOpenPassword, passwordDisabled, recoveryDisabled }) {
  const tr = useTranslation();
  const { account, deviceSupport, deviceAction, recheckDevices } = useAccount();
  const [busy, setBusy] = useState(false);
  // A failure is said under the switch that failed, which goes back; a
  // success says nothing, the switch is the answer (S9).
  const [failure, setFailure] = useState({ kind: "", text: "" });
  const showDevice = !account.trusted_local && Boolean(deviceSupport?.supported);
  const legacyLauncher = showDevice && !deviceSupport.device_status;
  const states = deviceSupport?.device_status || {};
  const issueText = (kind) => states[kind] === "missing"
    ? tr("当前目录的凭据缺失或已失效，请重新开启。")
    : states[kind] === "unavailable"
      ? tr("暂时无法检查系统钥匙串，授权记录已保留。请稍后重新检查。")
      : "";
  const biometricNote = states.biometric === "unsupported"
    ? tr("此安装包不支持 Touch ID，请使用密码解锁。")
    : issueText("biometric") || (!deviceSupport?.biometric_available && !credentialPresent(states.biometric) ? tr("请先在 macOS 系统设置中设置 Touch ID。") : "");
  const change = async (kind, enabled) => {
    setBusy(true); setFailure({ kind: "", text: "" });
    try { await deviceAction(enabled ? "enable" : "disable", kind); }
    catch (e) { setFailure({ kind, text: e.message }); }
    finally { setBusy(false); }
  };
  const failed = (kind) => failure.kind === kind && <small className="account-row-error" role="alert">{localizeBackendMessage(failure.text, tr)}</small>;
  return <section className="account-device-settings" aria-label={tr("登录与解锁")}>
    <h4>{tr("登录与解锁")}</h4>
    <div className="settings-card">
      {showDevice && !legacyLauncher && !localDesktop() && (
        <label className="settings-row settings-switch-row">
          <span className="settings-row-copy">
            <strong>{tr("记住登录")}</strong>
            {failed("automatic") || (issueText("automatic") && <small>{issueText("automatic")}</small>)}
          </span>
          <input
            type="checkbox"
            role="switch"
            checked={Boolean(account.devices?.automatic) && states.automatic === "available"}
            disabled={busy || states.automatic === "unavailable"}
            onChange={(event) => change("automatic", event.target.checked)}
          />
        </label>
      )}
      {showDevice && !legacyLauncher && (
        <label className="settings-row settings-switch-row">
          <span className="settings-row-copy">
            <strong>{tr("使用 Touch ID 解锁")}</strong>
            {failed("biometric") || (biometricNote && <small>{biometricNote}</small>)}
          </span>
          <input
            type="checkbox"
            role="switch"
            checked={Boolean(account.devices?.biometric) && credentialPresent(states.biometric)}
            disabled={busy || states.biometric === "unavailable" || (!deviceSupport.biometric_available && !credentialPresent(states.biometric))}
            onChange={(event) => change("biometric", event.target.checked)}
          />
        </label>
      )}
      {localDesktop() && !account.trusted_local && <TrustedDeviceRow />}
      <div className="settings-row">
        <div className="settings-row-copy">
          <strong>{tr("账户密码")}</strong>
        </div>
        <div className="settings-row-control">
          <button type="button" className="quiet-button" disabled={passwordDisabled} onClick={onOpenPassword}>
            {account.trusted_local ? tr("设置密码") : tr("修改密码")}
          </button>
        </div>
      </div>
      {!account.trusted_local && <AccountRecoveryRow disabled={recoveryDisabled} />}
    </div>
    {legacyLauncher && (
      <p className="field-help" role="status">{tr("当前应用启动器需要更新，无法检查快捷登录状态。请重新安装完整的 Cage lite 应用后再设置；现有授权已保留。")}</p>
    )}
    {showDevice && !legacyLauncher && Object.values(states).includes("unavailable") && (
      <button type="button" className="quiet-button" disabled={busy} onClick={recheckDevices}>{tr("重新检查快捷登录")}</button>
    )}
  </section>;
}
