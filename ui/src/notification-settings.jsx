import React, { useEffect, useState } from "react";
import { Bell, BellOff, CheckCircle2, ExternalLink, LoaderCircle, Send } from "lucide-react";
import { api, native, nativeAvailable } from "./api";
import { InlineSelect } from "./inline-select";
import { useTranslation } from "./interface-language.mjs";
import {
  defaultNotificationPreferences,
  normalizeNotificationPreferences,
} from "./notifications.mjs";
import "./notification-settings.css";

function browserPermissionStatus() {
  if (typeof window === "undefined" || typeof window.Notification !== "function") {
    return { supported: false, permission: "unsupported", canOpenSettings: false };
  }
  const value = window.Notification.permission;
  return {
    supported: true,
    permission: value === "granted" ? "authorized" : value === "denied" ? "denied" : "not_determined",
    canOpenSettings: false,
    sound: true,
  };
}

export function NotificationSettings({ onUpdated }) {
  const tr = useTranslation();
  const [prefs, setPrefs] = useState(defaultNotificationPreferences);
  const [loading, setLoading] = useState(true);
  // False until the saved choice was read: the defaults say nothing about it.
  const [known, setKnown] = useState(false);
  const [saving, setSaving] = useState(false);
  const [testing, setTesting] = useState(false);
  const [systemStatus, setSystemStatus] = useState(null);
  const [feedback, setFeedback] = useState("");
  const [error, setError] = useState("");

  const refreshSystemStatus = async () => {
    if (nativeAvailable()) {
      try {
        const result = await native("notificationStatus");
        setSystemStatus(result);
        return result;
      } catch {
        const fallback = { supported: false, permission: "unsupported", canOpenSettings: false };
        setSystemStatus(fallback);
        return fallback;
      }
    }
    const browser = browserPermissionStatus();
    setSystemStatus(browser);
    return browser;
  };

  useEffect(() => {
    const controller = new AbortController();
    Promise.allSettled([
      api("/client/notifications", undefined, undefined, {}, { signal: controller.signal }),
      refreshSystemStatus(),
    ]).then(([savedResult]) => {
      if (controller.signal.aborted) return;
      if (savedResult.status === "fulfilled") {
        setPrefs(normalizeNotificationPreferences(savedResult.value));
        setKnown(true);
      } else {
        setError(savedResult.reason?.message || tr("无法读取通知设置，请重试。"));
      }
      setLoading(false);
    });
    const onFocus = () => {
      void refreshSystemStatus();
    };
    window.addEventListener("focus", onFocus);
    window.addEventListener("cage-window-focus", onFocus);
    return () => {
      controller.abort();
      window.removeEventListener("focus", onFocus);
      window.removeEventListener("cage-window-focus", onFocus);
    };
  }, []);

  const persist = async (patch) => {
    const next = normalizeNotificationPreferences({ ...prefs, ...patch });
    setPrefs(next);
    setSaving(true);
    setError("");
    setFeedback("");
    try {
      const saved = normalizeNotificationPreferences(await api("/client/notifications", next));
      setPrefs(saved);
      setKnown(true);
      onUpdated?.(saved);
      window.dispatchEvent(new CustomEvent("cage-notification-preferences", { detail: saved }));
      const enablesAny = saved.turn_completion !== "off" || saved.approval !== "off";
      if (enablesAny && systemStatus?.supported && systemStatus.permission === "not_determined") {
        await requestPermission();
      }
    } catch (e) {
      setError(e.message || tr("无法保存通知设置，请重试。"));
    } finally {
      setSaving(false);
    }
  };

  const requestPermission = async () => {
    setError("");
    setFeedback("");
    try {
      if (nativeAvailable()) {
        const updated = await native("requestNotificationPermission");
        setSystemStatus(updated);
        return updated;
      }
      if (typeof window.Notification === "function") {
        await window.Notification.requestPermission();
        return refreshSystemStatus();
      }
    } catch (e) {
      setError(e.message || tr("无法请求系统通知权限。"));
    }
    return systemStatus;
  };

  const openSystemSettings = async () => {
    if (!nativeAvailable()) return;
    try {
      await native("openNotificationSettings");
    } catch (e) {
      setError(e.message || tr("无法打开系统通知设置。"));
    }
  };

  const sendTestNotification = async () => {
    setTesting(true);
    setError("");
    setFeedback("");
    try {
      if (nativeAvailable()) {
        // The system permission prompt appears only from this explicit action
        // or from turning notifications on, never from a background event.
        if (systemStatus?.permission === "not_determined") await requestPermission();
        const result = await native("showNotification", {
          id: "cage-test-" + Date.now(),
          title: tr("Cage lite 通知测试"),
          body: tr("Claude Code 完成回复时会像这样提醒你，点击可回到 Cage lite。"),
          terminal_id: "",
          connection_id: "",
          sound: prefs.sound,
        });
        await refreshSystemStatus();
        if (result?.delivered) {
          setFeedback(tr("已发送测试通知。"));
        } else if (result?.permission === "denied" || result?.permission === "not_determined") {
          setError(tr("系统通知权限已关闭，请在系统设置中允许 Cage lite 发送通知。"));
        } else if (result?.permission === "unavailable") {
          setError(tr("未检测到系统通知服务，请确认桌面环境已开启通知后重试。"));
        } else {
          setError(tr("当前环境暂不支持系统原生通知。"));
        }
      } else if (typeof window.Notification === "function") {
        if (window.Notification.permission === "default") {
          await window.Notification.requestPermission();
          await refreshSystemStatus();
        }
        if (window.Notification.permission === "granted") {
          new window.Notification(tr("Cage lite 通知测试"), {
            body: tr("Claude Code 完成回复时会像这样提醒你。"),
            silent: !prefs.sound,
          });
          setFeedback(tr("已发送测试通知。"));
        } else {
          setError(tr("浏览器未授予通知权限，请先允许此页面发送通知。"));
        }
      } else {
        setError(tr("当前环境不支持系统通知。"));
      }
    } catch (e) {
      setError(e.message || tr("发送测试通知失败。"));
    } finally {
      setTesting(false);
    }
  };

  const allOff = prefs.turn_completion === "off" && prefs.approval === "off";
  // Ready is said only while a notification can come. A permission still to be
  // given, or taken away, is said either way.
  const allowed = systemStatus?.permission === "authorized" || systemStatus?.permission === "provisional";
  const permission = known && allOff && allowed ? "off" : systemStatus?.permission || "unknown";
  // Windows follows its own notification sound setting; show the switch only
  // where Cage can actually choose a sound.
  const soundSupported = systemStatus?.sound !== false;

  const modeOptions = [
    ["unfocused", tr("仅未聚焦时")],
    ["always", tr("始终")],
    ["off", tr("关闭")],
  ];

  return (
    <section className="notification-settings" aria-label={tr("通知")}>
      <div className="section-title">
        <h3>{tr("通知")}</h3>
      </div>

      {systemStatus && !loading && (
        <div className="notification-permission-card" data-state={permission}>
          <div className="notification-permission-copy">
            {permission === "off" || permission === "denied" || permission === "unsupported" || permission === "unavailable" ? (
              <BellOff size={18} aria-hidden="true" />
            ) : permission === "authorized" || permission === "provisional" ? (
              <CheckCircle2 size={18} aria-hidden="true" />
            ) : (
              <Bell size={18} aria-hidden="true" />
            )}
            <div>
              <strong>
                {permission === "off"
                  ? tr("已关闭")
                  : permission === "authorized" || permission === "provisional"
                  ? tr("系统通知已就绪")
                  : permission === "not_determined"
                    ? tr("尚未开启系统通知权限")
                    : permission === "denied"
                      ? tr("系统通知权限已关闭")
                      : permission === "unavailable"
                        ? tr("系统通知服务不可用")
                        : tr("当前运行方式暂不支持系统通知")}
              </strong>
            </div>
          </div>
          <div className="notification-permission-actions">
            {permission === "not_determined" && (
              <button type="button" className="secondary-button" onClick={requestPermission} disabled={saving}>
                {tr("允许通知")}
              </button>
            )}
            {permission === "denied" && systemStatus.canOpenSettings && (
              <button type="button" className="secondary-button" onClick={openSystemSettings}>
                <ExternalLink size={14} aria-hidden="true" />
                {tr("打开系统设置")}
              </button>
            )}
          </div>
        </div>
      )}

      <div className="notification-row">
        <div className="notification-row-copy">
          <strong>{tr("回合完成通知")}</strong>
        </div>
        <div className="notification-row-control">
          <InlineSelect
            aria-label={tr("回合完成通知")}
            value={prefs.turn_completion}
            disabled={loading || saving}
            onValueChange={(value) => persist({ turn_completion: value })}
          >
            {modeOptions.map(([value, label]) => (
              <option key={value} value={value}>
                {label}
              </option>
            ))}
          </InlineSelect>
        </div>
      </div>

      <div className="notification-row">
        <div className="notification-row-copy">
          <strong>{tr("等待确认通知")}</strong>
        </div>
        <div className="notification-row-control">
          <InlineSelect
            aria-label={tr("等待确认通知")}
            value={prefs.approval}
            disabled={loading || saving}
            onValueChange={(value) => persist({ approval: value })}
          >
            {modeOptions.map(([value, label]) => (
              <option key={value} value={value}>
                {label}
              </option>
            ))}
          </InlineSelect>
        </div>
      </div>

      {soundSupported && <label className="toggle-row">
        <span>
          <strong>{tr("通知提示音")}</strong>
        </span>
        <input
          role="switch"
          type="checkbox"
          checked={prefs.sound}
          disabled={loading || saving || allOff}
          onChange={(e) => persist({ sound: e.target.checked })}
        />
      </label>}

      <div className="notification-test-row">
        <button
          type="button"
          className="secondary-button"
          onClick={sendTestNotification}
          disabled={loading || testing || permission === "unsupported" || permission === "unavailable"}
        >
          {testing ? <LoaderCircle size={15} className="spin" /> : <Send size={15} />}
          {tr("发送测试通知")}
        </button>
        {feedback && <span className="footnote" role="status">{feedback}</span>}
      </div>

      {error && (
        <p className="error-message" role="alert">
          {tr(error)}
        </p>
      )}
    </section>
  );
}
