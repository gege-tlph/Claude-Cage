// The environment's tools for 设置 › 关于 › 环境组件.
//
// /environment/versions gives each tool's `current` as the first line of its
// --version output ("git version 2.47.3", "2.0.61 (Claude Code)") and its
// `required` as a version number, or as where it comes from ("Debian
// security repository", "官方最新版（下载时解析）") or nothing. Only a
// version number can be compared: those rows say 可更新 or 最新.

export const toolNames = {
  chromium: "浏览器", code_server: "文件编辑器", claude: "Claude Code", mise: "工具版本管理器",
  node: "Node.js", python: "Python", git: "Git", gh: "GitHub CLI", proxy: "代理核心",
};

// What a tool follows when it has no version number, by its short name.
const sources = {
  "Debian security repository": "Debian 安全更新",
  "官方最新版（下载时解析）": "官方最新版",
};

const versionPattern = /\d+(?:\.\d+)+(?:[-+][0-9A-Za-z.]+)?/;

// versionOf picks the version number out of a --version line.
export function versionOf(text) {
  return String(text || "").match(versionPattern)?.[0] || "";
}

// comparable: the managed version is a version number.
export function comparable(required) {
  return /^v?\d+(?:\.\d+)+(?:[-+][0-9A-Za-z.]+)?$/.test(String(required || "").trim());
}

// toolRowsFrom lists the known tools present in `tools`, in toolNames order.
// A row is outdated only while the environment runs (current is read from
// it) and its managed version is a number other than the one installed.
export function toolRowsFrom(tools, running) {
  if (!tools) return [];
  return Object.entries(toolNames)
    .filter(([key]) => tools[key])
    .map(([key, name]) => {
      const raw = String(tools[key].current || "");
      const required = String(tools[key].required || "").trim();
      const current = versionOf(raw) || raw;
      // The proxy row reads the running core: with none running (network
      // paused, no node) there is nothing to compare, and 更新环境工具
      // would not change it (12-09).
      const canCompare = comparable(required) && !(key === "proxy" && !raw);
      const wanted = required.replace(/^v/, "");
      return {
        key, name, raw, current, required: canCompare ? wanted : sources[required] || required,
        comparable: canCompare && Boolean(running),
        outdated: Boolean(running) && canCompare && versionOf(raw) !== wanted,
      };
    });
}
