// A Claude Desktop install or update (更新 / 修复安装 runs the install
// again). The user starts it for the Desktop alone, so its progress belongs
// to the Claude Desktop page alone: the page's veil with the bar
// (claude-desktop.jsx, user 12-12). Elsewhere the workbench is not busy for
// it: no install card or progress line, no step in the status bar, the tray
// says the environment runs, and what needs no job (opening a page, claude.ai,
// the browser) stays usable. The backend still runs one job at a time, and
// refuses terminals, projects and the editor while one runs: those wait.
export const DESKTOP_INSTALL_JOBS = ["claude-desktop-install", "claude-desktop-update"];

export function desktopInstallJob(job) {
  return Boolean(job?.kind) && DESKTOP_INSTALL_JOBS.includes(job.kind);
}
