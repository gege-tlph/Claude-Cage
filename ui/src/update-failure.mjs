import { failureFromText } from "./failure-text.mjs";

// An update failure the desktop app hands over as joined text (AppUpdater,
// UpdateInstaller; notes/failure-text-audit-2026-11-28.md U1–U5), as the
// failure card draws it. The level follows how far the update got: a
// download failure or a restored version is a warning, a manual install a
// notice; text that does not split (an incomplete recovery) stays as text.
export function updateFailure(message, phase) {
  const failure = failureFromText(message);
  if (!failure) return null;
  if (failure.level === "error") failure.level = "warn";
  // A newer or the same version already installed (UpdateInstaller
  // ALREADY_INSTALLED) takes effect on restart: retrying finds it again.
  const installed = failure.reason.endsWith("不需要这次更新");
  // The Mac App's advice (desktop/Updates.swift, UpdateInstaller.swift) to
  // replace it by hand: a retry fails the same way. The Windows installer's
  // advice starts alike and keeps its retry.
  const byHand = /^从发布页下载(?:安装包，(?:替换当前应用|重新安装 Cage lite)|适合这台 Mac)/.test(failure.next);
  failure.tools = phase === "manual" ? ["releases"] : installed ? [] : byHand ? ["releases", "diagnostics"] : ["retry-update", "diagnostics"];
  return failure;
}

// The failure's first line, for a tooltip or a short notice.
export function updateFailureLine(message) {
  const failure = failureFromText(message);
  return failure ? `${failure.lead}，${failure.reason}` : message;
}
