import React, { useEffect, useLayoutEffect, useMemo, useRef, useState } from "react";
import { createPortal } from "react-dom";
import { TerminalSquare } from "lucide-react";
import { AgentIcon } from "./agent-icon";
import { useTranslation } from "./interface-language.mjs";
import { accountName, usePrivacyMask } from "./privacy-mask.mjs";
import { onCloseCommand, onCloseMenus, useAnchoredPlacement } from "./menu-placement.mjs";
import { focusChecked, MenuGroup, moveFocus, RadioItem, SwitchItem } from "./popup-menu";
import { TERMINAL_LIMIT } from "./session-order.mjs";
import {
  autoSelectionUnavailable,
  browserSignIn,
  defaultTerminalAccount,
  eligibleAutoAccounts,
  reconcileTerminalAccount,
  terminalWorktreeNameProblem,
  terminalWorktreeRequest,
} from "./terminal-menu-state.mjs";
import { composingKey } from "./ime-key.mjs";
import { isInert } from "./inert.mjs";
import { useTypingBack } from "./typing-focus.js";

// projects/onProject: only where the button does not belong to a project
// (the start card). The menu then lists the projects, the current one marked,
// so it is clear where the terminal opens, and the choice can change here.
// installRunning: a Claude Desktop install runs; terminals open beside it,
// but an account whose choice starts its own browser's sign-in waits
// (browserSignIn).
export function TerminalMenu({ choice, busy, installRunning = false, atLimit = false, profiles, usesOfficialCLI, projects, onProject, onClose, onSelect }) {
  const tr = useTranslation();
  const masked = usePrivacyMask();
  // An account browser not yet signed in has no Code login to start with
  // (upstream 3fef1ebc).
  const codeAccounts = useMemo(() => profiles.accounts?.filter((profile) => !profile.browser_profile || profile.email) ?? null, [profiles.accounts]);
  const popup = useRef(null);
  const menu = useRef(null);
  const [configuring, setConfiguring] = useState(false);
  const [account, setAccount] = useState("auto");
  const [handoff, setHandoff] = useState(false);
  const [worktree, setWorktree] = useState(false);
  const [worktreeName, setWorktreeName] = useState("");
  const worktreeField = useRef(null);
  const manualAccount = useRef(false);
  const manualHandoff = useRef(false);
  const close = useRef(onClose);
  close.current = onClose;
  // The menu floats under the button that opened it, wherever that is (start
  // card, project row, pane header), instead of growing the card or row.
  useAnchoredPlacement(popup, choice.anchor);
  const typing = useTypingBack(true, popup, choice.anchor);
  useLayoutEffect(() => {
    const node = menu.current;
    const anchor = choice.anchor;
    if (!anchor?.isConnected) {
      close.current();
      return;
    }
    anchor.setAttribute("aria-expanded", "true");
    anchor.setAttribute("aria-controls", "terminal-create-menu");
    focusChecked(node);
    const dismiss = (restoreFocus = false) => {
      if (restoreFocus) anchor.focus();
      close.current();
    };
    const outside = (event) => {
      if (!node.contains(event.target) && !anchor.contains(event.target)) dismiss();
    };
    const keydown = (event) => {
      if (event.defaultPrevented || composingKey(event) || isInert(node)) return;
      if (event.key === "Escape" || !configuring && event.key === "Tab") {
        if (event.key === "Escape") event.preventDefault();
        // Tab goes on from the button.
        else typing.current = null;
        event.stopPropagation();
        dismiss(true);
      } else if (node.contains(document.activeElement)) {
        moveFocus(node, event);
      }
    };
    const closeCommand = () => dismiss(true);
    // Only scrolling that moves the button closes the menu; a terminal
    // printing output scrolls its own viewport and must not.
    const scroll = (event) => {
      if (!node.contains(event.target) && event.target.contains?.(anchor)) dismiss();
    };
    const resize = () => dismiss();
    document.addEventListener("click", outside, true);
    // A right click, which is no click, can open another menu.
    document.addEventListener("contextmenu", outside, true);
    document.addEventListener("keydown", keydown);
    document.addEventListener("scroll", scroll, true);
    window.addEventListener("resize", resize);
    const stopListening = onCloseMenus(closeCommand);
    const stopCommand = onCloseCommand(closeCommand);
    return () => {
      stopListening();
      stopCommand();
      anchor.setAttribute("aria-expanded", "false");
      anchor.removeAttribute("aria-controls");
      document.removeEventListener("click", outside, true);
      document.removeEventListener("contextmenu", outside, true);
      document.removeEventListener("keydown", keydown);
      document.removeEventListener("scroll", scroll, true);
      window.removeEventListener("resize", resize);
    };
  }, [choice, configuring]);

  const applyAccount = (id, { userInitiated = false } = {}) => {
    if (userInitiated) {
      manualAccount.current = true;
      manualHandoff.current = false;
    }
    setAccount(id);
    if (userInitiated || !manualHandoff.current) {
      setHandoff(id === "auto" && profiles.scheduling.switch_policy === "allow");
    }
  };
  const selectAccount = (id) => applyAccount(id, { userInitiated: true });
  useEffect(() => {
    if (!configuring) return;
    const next = reconcileTerminalAccount({
      account,
      accounts: codeAccounts,
      manual: manualAccount.current,
    });
    if (next !== account) applyAccount(next);
  }, [configuring, account, codeAccounts, profiles.scheduling?.switch_policy]);
  const configureCode = () => {
    if (!usesOfficialCLI) { onSelect("claude"); return; }
    manualAccount.current = false;
    manualHandoff.current = false;
    applyAccount(defaultTerminalAccount(codeAccounts));
    setWorktree(false);
    setWorktreeName("");
    setConfiguring(true);
    void profiles.load();
  };
  // One shell for both steps, so it stays in place when 「Claude 终端」 opens
  // the account step; useAnchoredPlacement moves it when its size changes.
  const float = (content) => createPortal(
    <div ref={popup} className="popup-menu terminal-create-popup">{content}</div>,
    document.body,
  );
  if (configuring) {
    const accounts = codeAccounts || [];
    const eligible = eligibleAutoAccounts(codeAccounts);
    const autoDisabled = autoSelectionUnavailable(codeAccounts);
    const sources = account === "auto" ? eligible : accounts.filter(a => a.id === account);
    const hasBackup = sources.some(a => a.handoff_group && eligible.some(other =>
      other.id !== a.id && other.handoff_group === a.handoff_group));
    const handoffNote = account === "login" ? "登录后按该账号的接续分组查找备用账号。"
      : hasBackup ? "使用同一接续分组内的可用账号。"
      : "目前没有同组备用账号。在账号管理中设置接续分组并启用备用账号后生效。";
    const accountLabel = (a) => `#${String(a.number).padStart(2, "0")} ${accountName(a, masked)}${a.status === "ready" ? "" : " · " + tr("需要登录")}`;
    const signInWaits = (a) => installRunning && browserSignIn(a);
    const chosenWaits = signInWaits(accounts.find(a => a.id === account));
    const worktreeProblem = worktree ? terminalWorktreeNameProblem(worktreeName, choice.path) : "";
    const worktreeInvalid = Boolean(worktreeProblem);
    const createDisabled = busy || chosenWaits || (autoDisabled && account === "auto") || worktreeInvalid;
    const create = () => onSelect("claude", account, handoff, terminalWorktreeRequest(worktree, worktreeName));
    return float(<div ref={menu} id="terminal-create-menu" className="terminal-create-menu terminal-create-form"
      role="group" aria-label={tr("新建 Claude Code 终端")}>
      <div className="popup-menu-scroll">
        <MenuGroup role="radiogroup" label={tr("启动账号")}>
          <RadioItem role="radio" value="auto" checked={account === "auto"} disabled={busy || autoDisabled}
            onSelect={() => selectAccount("auto")}>{tr("自动选择账号")}</RadioItem>
          {accounts.map(a => <RadioItem role="radio" key={a.id} value={a.id} checked={account === a.id} disabled={busy || signInWaits(a)}
            title={accountLabel(a)} onSelect={() => selectAccount(a.id)}>{accountLabel(a)}</RadioItem>)}
          <RadioItem role="radio" value="login" checked={account === "login"} disabled={busy}
            onSelect={() => selectAccount("login")}>{tr("在此终端登录")}</RadioItem>
        </MenuGroup>
      </div>
      <div className="popup-menu-separator" role="separator" />
      <SwitchItem checked={handoff} disabled={busy} label={tr("额度用尽后自动接续")}
        onChange={checked => { manualHandoff.current = true; setHandoff(checked); }} />
      {handoff && <p className="popup-menu-note">{tr(handoffNote)}</p>}
      <SwitchItem checked={worktree} disabled={busy} label={tr("独立工作树")}
        title={tr("在项目的 .claude/worktrees/ 下新建 Git 工作树，Claude 在里面工作")}
        onChange={checked => { setWorktree(checked); if (checked) requestAnimationFrame(() => worktreeField.current?.focus()); }} />
      {worktree && <div className="terminal-worktree-name">
        <input ref={worktreeField} type="text" value={worktreeName} disabled={busy} maxLength={64}
          spellCheck={false} autoComplete="off" aria-label={tr("工作树名称")} placeholder={tr("自动")}
          title={tr("英文字母、数字、- 和 _，字母或数字开头，最多 64 个字符，不能全是数字")}
          aria-invalid={worktreeInvalid || undefined} aria-describedby={worktreeInvalid ? "terminal-worktree-state" : undefined}
          onChange={event => setWorktreeName(event.target.value)}
          onKeyDown={event => { if (event.key === "Enter" && !composingKey(event) && !createDisabled) { event.preventDefault(); create(); } }} />
        {worktreeInvalid && <small id="terminal-worktree-state" role="status">{worktreeProblem === "reserved" ? tr("Windows 保留名称") : tr("名称无效")}</small>}
      </div>}
      <div className="popup-menu-footer">
        <button type="button" className="primary" disabled={createDisabled}
          onClick={create}>{tr("创建 Claude Code 终端")}</button>
      </div>
    </div>);
  }
  return float(
    <div ref={menu} id="terminal-create-menu" className="terminal-create-menu" role="menu" aria-label={choice.split?.side === "right" ? tr("向右拆分") : choice.split?.side === "bottom" ? tr("向下拆分") : tr("新建终端")}
      aria-describedby={atLimit ? "terminal-limit-note" : undefined}>
      {atLimit && <p id="terminal-limit-note" className="terminal-limit-note">
        {tr("最多同时运行 {0} 个终端，请先关闭或归档不用的会话", TERMINAL_LIMIT)}
      </p>}
      {projects?.length > 0 && <>
        <div className="popup-menu-scroll terminal-create-projects">
          <MenuGroup label={tr("项目")}>
            {projects.map(project => <RadioItem key={project.path} value={project.path} checked={project.path === choice.path}
              disabled={busy} title={project.path} onSelect={() => onProject(project.path)}>{project.name}</RadioItem>)}
          </MenuGroup>
        </div>
        <div className="popup-menu-separator" role="separator" />
      </>}
      <button type="button" role="menuitem" className="popup-menu-item" disabled={busy || atLimit} onClick={() => onSelect("shell")}>
        <TerminalSquare size={16} /><span>{tr("普通终端")}</span>
      </button>
      <button type="button" role="menuitem" className="popup-menu-item" disabled={busy || atLimit} onClick={configureCode}>
        <AgentIcon size={16} /><span>{tr("Claude 终端")}</span>
      </button>
    </div>,
  );
}
