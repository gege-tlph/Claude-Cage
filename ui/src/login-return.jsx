import React, { useEffect, useState } from "react";
import { AppWindow, Globe2, X } from "lucide-react";
import { desktopTitle } from "./account-desktop-state.mjs";
import { api } from "./api";
import { useTranslation } from "./interface-language.mjs";
import { usePrivacyMask } from "./privacy-mask.mjs";
import { PopupMenu } from "./popup-menu";

const claudeSignIn = /^https:\/\/claude\.(ai|com)\/(cai\/)?login([/?#]|$)/;

// loginReturnTabs: the browser tabs an email verification page can return to,
// the sign-in tabs other than itself.
export function loginReturnTabs(tab, tabs = []) {
  if (!tab?.emailVerification) return [];
  return tabs.filter((item) => item.id !== tab.id && !item.emailVerification && item.kind === "web" &&
    (item.login || claudeSignIn.test(item.url || "")));
}

// 返回登录窗口 (upstream eeda42c2, 91efe7a5, as the approved mock-up M4): a
// button between the reload button and the address bar, its menu floating
// under it. The menu only switches views: reopening the authorization link
// here would discard the original form, and handing a mail link to another
// window could cross accounts. It lists the account browsers a sign-in runs
// in and, on an email verification page, the sign-in tabs; the failed
// verification's HTTP status is read when the menu opens and names the group
// of 取消授权. Shown on an email verification page with somewhere to go, and
// on any other web page while a sign-in's browser is open.
export function LoginReturn({ tab, windows = [], tabs = [], usable = true, select, focus, onCancelLogin }) {
  const tr = useTranslation();
  const masked = usePrivacyMask();
  const [anchor, setAnchor] = useState(null);
  const [status, setStatus] = useState(0);
  const verification = Boolean(tab?.emailVerification);
  useEffect(() => {
    if (!anchor || !verification) return undefined;
    let live = true;
    api("/browser/login-status", { id: tab.id }).then((result) => {
      if (live && result?.status) setStatus(result.status);
    }).catch(() => {}); // An older environment component does not answer; the menu lists the windows alone.
    return () => { live = false; };
  }, [anchor, verification, tab?.id]);
  const returnTabs = loginReturnTabs(tab, tabs);
  const places = windows.length + returnTabs.length;
  if (!tab || tab.login || tab.kind !== "web") return null;
  if (verification ? !places && !onCancelLogin : !windows.length) return null;
  const close = () => { setAnchor(null); setStatus(0); };
  const failed = status > 0;
  return <>
    <button type="button" className="login-return-button" aria-haspopup="menu" aria-expanded={Boolean(anchor)} disabled={!usable}
      title={tr("邮箱验证码填回原登录网页，Claude Code 授权码填入终端")}
      onClick={(event) => anchor ? close() : setAnchor(event.currentTarget)}>{tr("返回登录窗口")}</button>
    {anchor && <PopupMenu anchor={anchor} onClose={close} label={tr("返回登录窗口")} className="login-return-menu">
      {places > 0 && <div role="group" aria-label={tr("登录窗口")} className="popup-menu-group">
        <div className="popup-menu-label" aria-hidden="true">{tr("登录窗口")}</div>
        {windows.map((entry) => <button key={entry.id} type="button" role="menuitem" className="popup-menu-item"
          onClick={() => { close(); focus(entry); }}>
          <AppWindow size={16} aria-hidden="true" /><span>{tr("{0} · 账号浏览器", desktopTitle(entry, masked))}</span>
        </button>)}
        {returnTabs.map((item) => <button key={item.id} type="button" role="menuitem" className="popup-menu-item"
          onClick={() => { close(); select(item.id); }}>
          <Globe2 size={16} aria-hidden="true" /><span>{item.title}</span>
          <small className="popup-menu-hint">{tr("标签页\u0004类型")}</small>
        </button>)}
      </div>}
      {(failed || onCancelLogin) && <>
        {places > 0 && <div className="popup-menu-separator" role="separator" />}
        <div role="group" aria-label={failed ? tr("邮箱验证失败（HTTP {0}）", status) : tr("取消授权")} className="popup-menu-group">
          {failed && <div className="popup-menu-label" role="status">{tr("邮箱验证失败（HTTP {0}）", status)}</div>}
          {onCancelLogin && <button type="button" role="menuitem" className="popup-menu-item"
            onClick={() => { close(); onCancelLogin(); }}>
            <X size={16} aria-hidden="true" /><span>{tr("取消授权")}</span>
          </button>}
        </div>
      </>}
    </PopupMenu>}
  </>;
}
