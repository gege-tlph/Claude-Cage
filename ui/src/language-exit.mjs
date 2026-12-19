import { accountName } from "./privacy-mask.mjs";
import { regionLabel } from "./proxy-region.mjs";

// 与出口国家不一致 (internal/workbench language_exit.go). The backend judges
// which browsers' language does not match their exit's country; these only
// name what it sent. An exit is the environment's, or an account's own when
// it carries the account.

const plain = (text, ...values) => values.reduce((out, value, i) => out.replace(`{${i}}`, value), text);

// The exit in 设置 › 时区与语言's hover list: 环境出口, or the account as its
// card names it (「#02 备用账号」), masked as the card is.
export function languageExitName(exit, tr = plain, masked = false) {
  if (!exit?.account) return tr("环境出口");
  const number = exit.number ? "#" + String(exit.number).padStart(2, "0") : "";
  return [number, accountName(exit, masked)].filter(Boolean).join(" ");
}

// 「环境出口：美国；#02 备用账号：日本」
export function languageExitList(exits, tr = plain, masked = false, locale) {
  return (exits || []).map((exit) => tr("{0}：{1}", languageExitName(exit, tr, masked), regionLabel(exit.country, locale))).join(tr("；"));
}

// On an account's card, the exit its browser goes out through:
// 「环境出口：美国」 or 「账号出口：日本」.
export function languageExitRoute(exit, tr = plain, locale) {
  return tr("{0}：{1}", exit?.account ? tr("账号出口") : tr("环境出口"), regionLabel(exit?.country, locale));
}
