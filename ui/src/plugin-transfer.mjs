// What the workbench does for the page of the plugin that moves accounts
// between computers (docs/plugins.md, transfer_replies.go), which runs beside
// the environment and has no words for some of what happened:
//   - ui/configureNetwork, before an import: an environment that is online
//     answers at once; one that is stopped is started, once the user agrees;
//   - the notice above the page: what was not carried over, a sign-in to
//     claude.ai that the page leaves open, a Claude Code sign-in that is not
//     confirmed, a failure in three parts, and how an export ended that the
//     page was left during.
// Pure, so it can be tested without React.

import { ERRORS, ProtocolError } from "./plugin-view-host.mjs";
import { failureOf } from "./failure-text.mjs";

// The names of what stays behind, in the order they are told in.
const LEFT = {
  terminal_browser: "普通终端的浏览器",
  own_network_browser: "账号浏览器",
  local_storage: "网站存储",
  firefox_storage: "Firefox 网站存储",
  indexeddb: "网站数据库",
  unreadable_cookies: "读不出的 Cookie",
  container_cookies: "多账户容器的 Cookie",
  isolated_cookies: "按网站隔离的 Cookie",
  session_cookies: "临时 Cookie",
  package_exit: "包内线路",
  cpu_model: "处理器型号",
  region: "地区和时区",
  smbios: "硬件序列号",
};
const OTHER = "其他数据";

// leftNames merges excluded by name: [{ name, count }], count for cookies
// alone (0: none to tell). What a later backend adds has one common name.
export function leftNames(excluded = []) {
  const found = new Map();
  for (const { kind, count } of excluded) {
    const name = Object.hasOwn(LEFT, kind) ? LEFT[kind] : OTHER;
    found.set(name, (found.get(name) || 0) + (kind.endsWith("_cookies") ? count || 0 : 0));
  }
  return [...Object.values(LEFT), OTHER].filter((name) => found.has(name)).map((name) => ({ name, count: found.get(name) }));
}

const PARTS = { browser: "浏览器", code: "Claude Code", desktop: "Claude Desktop" };

// replyNotice is the notice of one answer (its _cage), or null when there is
// nothing to say.
export function replyNotice(cage) {
  if (!cage) return null;
  const left = leftNames(cage.excluded), web = Boolean(cage.claude_web), unconfirmed = Boolean(cage.code_unconfirmed), failure = cage.failure || null;
  return left.length || web || unconfirmed || failure ? { left, web, unconfirmed, failure } : null;
}

// exportNotice is the notice of an export that ended while its page was
// closed (transfer-status), or null. A canceled one has nothing to tell.
export function exportNotice(status) {
  if (status.state === "failed") {
    const failure = status.failure || failureOf({ message: status.error });
    return { failure: failure || { level: "error", lead: status.error, tools: [] } };
  }
  if (status.state !== "done") return null;
  const parts = Object.keys(PARTS).filter((part) => status.included && part in status.included);
  return {
    exported: true,
    included: parts.filter((part) => status.included[part]).map((part) => PARTS[part]),
    absent: parts.filter((part) => !status.included[part]).map((part) => PARTS[part]),
    left: leftNames(status.excluded),
  };
}

export const START_CONFIRM = { title: "启动环境？", body: "导入需要环境正在运行。", confirm: "启动" };

// The calls that begin something else: what the notice says is over.
const BEGINS = new Set(["export_current", "export_package", "preview_package", "cancel_preview", "prepare_network", "use_local_network"]);
const LOOK = 1000;

// createTransfer keeps the notice of one open page, which show draws (null:
// none). seen and markSeen hold when the end of an export was last told, in
// seconds: the page tells it itself if it is still open then.
export function createTransfer({
  api, confirm, start, show, seen, markSeen,
  pause = (ms) => new Promise((resolve) => setTimeout(resolve, ms)), now = () => Date.now(),
}) {
  // told: the end of an export the notice tells about; watching: the turn
  // that waits for one.
  let live = true, turn = 0, leave = null, told = 0, watching = -1;
  const put = (notice) => {
    if (!live) return 0;
    show(notice);
    return ++turn;
  };

  // over puts away what the notice tells about: an export's end counts as told.
  const over = () => {
    if (told) markSeen(told);
    told = 0;
    put(null);
  };

  // open says how the last export ended, unless that was told; one that still
  // runs is waited for, until something else takes the notice.
  const open = async () => {
    let mine = turn, waiting = false;
    for (;;) {
      const status = await api("/host-tools/transfer-status").catch(() => null);
      if (!live || turn !== mine) return;
      if (status?.state === "running") {
        if (!waiting) mine = watching = put({ busy: "正在导出账号数据" });
        waiting = true;
        await pause(LOOK);
        continue;
      }
      const notice = status && status.at > seen() ? exportNotice(status) : null;
      if (notice || waiting) put(notice);
      told = notice ? status.at : 0;
      return;
    }
  };

  // call sends one request of the page and takes the notice out of its answer.
  const call = async (request, send) => {
    if (BEGINS.has(request.name) && turn !== watching) over();
    // The page tells how its export ended by itself.
    const ended = () => { if (live && request.name === "export_status") markSeen(Math.ceil(now() / 1000)); };
    let reply;
    try { reply = await send(); }
    catch (error) { ended(); throw error; }
    if (reply?.structuredContent?.running !== true) ended();
    if (!reply || !Object.hasOwn(reply, "_cage")) return reply;
    const { _cage, ...answer } = reply;
    put(replyNotice(_cage));
    told = 0;
    return answer;
  };

  // configureNetwork answers the page: configured, or not, which takes it
  // back to its preview. A failure is told by the notice.
  const configureNetwork = async () => {
    if (leave) throw new ProtocolError(ERRORS.notAllowed, "network configuration is already open");
    let left = false, started = false, waiting = "";
    const gone = new Promise((resolve) => { leave = () => { left = true; resolve(); }; });
    const done = (configured, notice = null) => {
      if (notice || waiting) put(notice);
      return { configured };
    };
    try {
      for (;;) {
        const network = await api("/host-tools/transfer-network", {});
        if (left) return done(false);
        if (network.ready) return done(true);
        if (network.can_start && !started) {
          // A failure beside it is of an earlier start.
          if (!(await confirm(START_CONFIRM)) || left) return done(false);
          started = true;
          await start();
        } else if (network.failure) return done(false, { failure: network.failure });
        // Refused, which start has told, or stopped by the user.
        else if (!network.waiting) return done(false);
        const text = started ? "正在启动环境" : "正在等待当前任务结束";
        if (waiting !== text) put({ busy: text, wait: true });
        waiting = text;
        await Promise.race([pause(LOOK), gone]);
        if (left) return done(false);
      }
    } catch (error) {
      if (waiting) put(null);
      throw error;
    } finally { leave = null; }
  };

  return {
    open, call, configureNetwork,
    // dismiss puts the notice away: a wait ends, an export counts as told.
    dismiss() {
      if (leave) leave();
      else over();
    },
    close() { leave?.(); live = false; },
  };
}
