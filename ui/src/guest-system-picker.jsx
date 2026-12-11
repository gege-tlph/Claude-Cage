import React, { useEffect, useState } from "react";
import { api } from "./api";
import "./guest-system-picker.css";
import { useTranslation } from "./interface-language.mjs";
import { localizeBackendMessage } from "./backend-message.mjs";

// New environments always use Debian 13. The other names only label an
// installation that an earlier version recorded.
const names = { "debian-12": "Debian 12", "debian-13": "Debian 13", "ubuntu-22.04": "Ubuntu 22.04", "ubuntu-24.04": "Ubuntu 24.04", macos: "macOS", "windows-11": "Windows 11" };
const newEnvironment = { guest_system: "debian-13" };

// guestChoiceFrom turns /environment/guest-systems into the choice the next
// start uses: an installation to continue, a new Debian 13 environment, or
// null for the existing environment.
export function guestChoiceFrom(view) {
  if (view.pending) return { guest_system: view.pending.system, pending: true, resumable: Boolean(view.available) };
  return view.fresh ? newEnvironment : null;
}

// readGuestChoice reads the choice when no picker has (the picker is only on
// home, and only while the environment is stopped). fresh: nothing installed
// yet, which the home page's first steps set up.
export async function readGuestChoice() {
  try {
    const view = await api("/environment/guest-systems");
    return { choice: guestChoiceFrom(view), fresh: Boolean(view.fresh && !view.pending) };
  } catch (e) {
    if (e.status === 403 || e.status === 404) return { choice: null, fresh: false };
    throw e;
  }
}

// GuestSystemPicker reports the system the next start will use. It shows
// nothing for a new environment; for an installation recorded by an earlier
// version it shows that record and, while nothing was created for it, lets
// the user withdraw it.
// refresh changes when the answer may have (a finished job, such as a new
// storage location chosen in settings); onSettings opens the storage settings.
export function GuestSystemPicker({ system, onChange, onReselect, onSettings, refresh, preserveOnUnmount = false }) {
  const tr = useTranslation();
  const [view, setView] = useState(null);
  const [error, setError] = useState("");
  const [attempt, retry] = useState(0);
  useEffect(() => {
    let active = true;
    setError("");
    api("/environment/guest-systems").then((next) => {
      if (!active) return;
      setView(next);
      onChange(guestChoiceFrom(next));
    }).catch((e) => {
      if (!active) return;
      if (e.status === 403 || e.status === 404) onChange(null);
      else setError(e.message);
    });
    return () => { active = false; if (!preserveOnUnmount) onChange(undefined); };
  }, [onChange, attempt, preserveOnUnmount, refresh]);
  if (!view || !system) return error ? <div className="guest-system-picker guest-system-picker-error"><span role="alert">{localizeBackendMessage(error, tr)}</span>
    <div className="guest-system-picker-actions">
      <button type="button" onClick={() => retry((n) => n + 1)}>{tr("重新检查安装状态")}</button>
      {onSettings && <button type="button" onClick={onSettings}>{tr("环境与恢复")}</button>}
    </div></div> : null;
  if (!view.pending) return null;
  return (
    <div className="guest-system-picker">
      <span>{tr("原安装选择")}</span>
      <strong>{names[view.pending.system] || view.pending.system}</strong>
      {view.available && null}
      {view.reason && <small className="guest-install-fields">{view.reason}</small>}
      {view.reselect && <button type="button" className="guest-install-fields" onClick={async () => {
        try {
          await api("/environment/guest-systems", { id: view.pending.id }, "DELETE");
          const next = await api("/environment/guest-systems");
          setView(next);
          onChange(next.fresh ? newEnvironment : null);
          onReselect?.();
        } catch (e) { setError(e.message); }
      }}>{tr("撤销原安装选择，改用 Debian 13")}</button>}
      {error && <p role="alert" className="guest-install-fields">{tr(error)}</p>}
    </div>
  );
}

// validGuestChoice reports whether a start may be requested: a new Debian 13
// environment, an existing environment, or an installation that can continue.
export function validGuestChoice(value) {
  if (!value) return true;
  return value.pending ? Boolean(value.resumable) : value.guest_system === "debian-13";
}
