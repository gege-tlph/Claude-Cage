import React from "react";
import { ActionButton, useAction } from "./action-button";
import { useTranslation } from "./interface-language.mjs";
import { readReason } from "./page-wait.mjs";
import "./page-wait.css";

// PageWait stands where a page's content will be until it is read: nothing
// for a quick answer, then 正在读取… (wait, from useWait), or why it could
// not be read, with 重试. failed: 「读取…失败，原因是{0}」. path: what was
// read. onRetry reads it again and answers whether it did; the reason stays
// until then, and the page's own polling goes on meanwhile.
export function PageWait({ wait, error, failed, path, onRetry, disabled = false, buttonClass = "quiet-button" }) {
  const tr = useTranslation();
  const { phase, run } = useAction(onRetry);
  if (wait) return wait === "shown" ? <p className="page-wait" role="status">{tr("正在读取…")}</p> : null;
  if (!error) return null;
  return <div className="page-wait is-failed">
    <p role="alert">{tr(failed, readReason(path, error, tr))}</p>
    <ActionButton className={buttonClass} phase={phase} disabled={disabled} onClick={() => run()}>{tr("重试")}</ActionButton>
  </div>;
}
