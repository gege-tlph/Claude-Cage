import { hopsFromProxy, routeBody } from "./relay-group.mjs";
import { exclusiveFerryRun, ferryChainInUse, restoreFerryChain } from "./ferry-chain.mjs";

// The flows the failure card's tools run (failure-card.jsx). Each carries
// what the user started through to its end, never only the step that failed:
// a node is applied again and the network checked, a subscription updated
// and its node reapplied (the backend does both in one job).

// TOOL_CANCELED is what a tool returns when the user called it off (a
// confirmation answered no): its button goes back to rest, no 完成.
export const TOOL_CANCELED = "canceled";

// waitForJob polls until job id has ended; the job, also once another one
// has replaced it (GET /agent/jobs/{id} keeps the job before), or null when
// it is no longer known.
export async function waitForJob(api, id, interval = 800) {
  for (;;) {
    const status = await api("/status");
    if (status.job?.id !== id) {
      const job = await api(`/agent/jobs/${encodeURIComponent(id)}`).catch(() => null);
      return job?.id === id && !job.running ? job : null;
    }
    if (!status.job.running) return status.job;
    await new Promise((resolve) => setTimeout(resolve, interval));
  }
}

// patient waits out a backend out of reach: a read (no body) is asked again
// until it answers, as the workbench's own status is. For a wait whose page
// may be gone, where a moment without an answer would end the flow half way.
export const patient = (api, pause = 1000) => async (path, ...request) => {
  for (;;) {
    try { return await api(path, ...request); }
    catch (error) { if (!error.unreachable || request[0] !== undefined) throw error; }
    await new Promise((resolve) => setTimeout(resolve, pause));
  }
};

// runFerryJob waits for a Ferry step's job (accepted: the job the request
// returned): the one waiter of 恢复 Ferry 代理链, the setup and 从 Ferry 导入
// (audit 12-12 UI L6). A replaced job counts by how it ended; one no longer
// known throws, never taken as applied. tr translates the messages of its own.
export async function runFerryJob(api, accepted, { interval = 500, tr = (text) => text } = {}) {
  if (!accepted?.id) throw new Error(tr("操作未返回任务编号，请核对状态后重试。"));
  const job = await waitForJob(api, accepted.id, interval);
  if (!job) throw new Error(tr("操作已被其他任务替代，请查看当前状态"));
  if (job.error) throw Object.assign(new Error(job.error), { failure: job.failure, recovery: job.recovery || "", jobId: job.id, jobEnded: true });
  if (job.canceled) throw new Error(job.message || tr("已取消"));
  return job;
}

// settleJob waits for the job that is running, if any, and returns how it
// ended (null when none ran or another replaced it). The backend runs one job
// at a time: settings saved while a node change restarts the environment
// would be refused (409).
export async function settleJob(api, interval) {
  const status = await api("/status");
  return status.job?.running ? waitForJob(api, status.job.id, interval) : null;
}

// ended throws for a job that failed, so the tool shows 失败 and the job's
// own failure card takes over.
function ended(job) {
  if (job?.error) throw Object.assign(new Error(job.error), { failure: job.failure, jobEnded: true, jobId: job.id });
  if (job?.canceled) throw Object.assign(new Error(job.message || "已取消"), { canceled: true, jobId: job.id });
  return job;
}

// reapplyNode applies the saved node (or chain) again; with the environment
// running the backend then checks the network. A chain with an auto-switch
// 前置 goes back as its hops: proxy.route names the group's Mihomo group
// there (CAGE-RELAY-<i>), which is no node.
export async function reapplyNode(api) {
  const proxy = await api("/proxy");
  const route = hopsFromProxy(proxy) || (proxy.route?.length ? proxy.route : proxy.selected ? [proxy.selected] : []);
  if (!route.length) throw new Error("尚未选择代理节点");
  const job = await api("/proxy/route", { ...routeBody(route), port: proxy.port });
  return ended(await waitForJob(api, job.id));
}

// recheckNetwork runs the network check, or starts the environment when it
// cannot be checked in place.
export async function recheckNetwork(api) {
  const status = await api("/status");
  const job = await api(status.ready && status.safety?.gate ? "/safety/check" : "/start", {});
  return ended(await waitForJob(api, job.id));
}

// ROUTE_REMOVED_CONFIRM asks before an update that drops a node of the
// applied route (#1136): the second update clears the whole route and the
// network stays closed until a node is applied. Untranslated: the page's
// confirm translates it.
export const ROUTE_REMOVED_CONFIRM = {
  title: "断开网络并更新？",
  body: "当前出口或前置不在更新后的订阅里，更新后断网，直到应用新节点。",
  confirm: "断开并更新",
  danger: true,
};

// FERRY_ROUTE_REMOVED_CONFIRM: the same for a Ferry chain, whose 前置 node
// an airport subscription often renames or retires. The chain is paired
// again from the updated nodes right away (restoreFerry), as 恢复 Ferry 代理链
// does, so the network is off only meanwhile.
export const FERRY_ROUTE_REMOVED_CONFIRM = {
  title: "更新订阅并重新配对 Ferry 代理链？",
  body: "代理链将用新节点重新配对，期间网络将断开，请确认你的工作已保存。",
  confirm: "更新并重新配对",
  danger: true,
};

// The same two questions for a configuration imported from this computer,
// which replaces the source instead of updating a subscription.
export const LOCAL_ROUTE_REMOVED_CONFIRM = {
  title: "断开网络并导入？",
  body: "当前出口或前置不在新配置里，导入后断网，直到应用新节点。",
  confirm: "断开并导入",
  danger: true,
};

export const FERRY_LOCAL_ROUTE_REMOVED_CONFIRM = {
  ...FERRY_ROUTE_REMOVED_CONFIRM,
  title: "导入配置并重新配对 Ferry 代理链？",
  confirm: "导入并重新配对",
};

// routeRemoved: a job that kept the old configuration because the update
// dropped a node of the applied route. Where Ferry decides the exit the route is
// not given up for an update: the job's failure offers 更换前置 instead.
export const routeRemoved = (job) => Boolean(job?.error) && job.recovery === "proxy-route-removed"
  && !job.failure?.tools?.includes("settings:ferry-relay");

// confirmRouteRemoved asks before applying an update that dropped a node of
// the applied route (job: the failed update); ferry tells a Ferry chain,
// which is paired again afterwards (repairAfterRouteDropped); local names an
// import from this computer.
export async function confirmRouteRemoved(api, confirm, { local = false } = {}) {
  const [proxy, known] = await Promise.all([api("/proxy").catch(() => null), api("/ferry").catch(() => null)]);
  const ferry = ferryChainInUse(proxy, known);
  const question = local
    ? (ferry ? FERRY_LOCAL_ROUTE_REMOVED_CONFIRM : LOCAL_ROUTE_REMOVED_CONFIRM)
    : (ferry ? FERRY_ROUTE_REMOVED_CONFIRM : ROUTE_REMOVED_CONFIRM);
  return { ferry, ok: Boolean(await confirm(question)) };
}

// repairAfterRouteDropped: after a confirmed update the route is gone. A
// Ferry chain is paired again from the updated nodes and, with recheck, the
// network checked; anything else waits for the user to apply a node. The
// first-run wizard passes recheck false: there a check of a running
// environment that is not ready would start it, which is the install's
// own step (cage-4d). A failed repair throws with routeDropped, so the page
// still leads to the nodes.
export async function repairAfterRouteDropped(api, ferry, job, { recheck = true } = {}) {
  if (!ferry) return job && { ...job, routeDropped: true };
  try {
    if (recheck) await restoreFerry(api);
    else await exclusiveFerryRun(() => restoreFerryChain(api, async (action, input) => runFerryJob(api, await api(`/proxy/${action}`, input))));
  } catch (error) {
    throw Object.assign(error, { routeDropped: true });
  }
  return job && { ...job, ferryRepaired: true };
}

// refreshSource downloads a subscription again: through the computer's own
// network with host, through the selected node with node. When the update
// drops a node of the applied route, confirm (the page's dialog) is asked;
// on yes the backend applies that same download (confirm_refresh names the
// failed job), dropping the route; the job comes back with routeDropped, as
// the page must then lead to choosing a node. Without confirm, or on no, the
// update stays refused.
export async function refreshSource(api, id, host = false, node = false, confirm, { recheck = true } = {}) {
  if (!id) throw new Error("订阅来源不存在");
  const body = { id, host_download: Boolean(host), via_node: Boolean(node) };
  const job = await waitForJob(api, (await api("/proxy/refresh", body)).id);
  if (routeRemoved(job) && confirm) {
    const { ferry, ok } = await confirmRouteRemoved(api, confirm);
    if (!ok) return TOOL_CANCELED;
    const dropped = ended(await waitForJob(api, (await api("/proxy/refresh", { id, confirm_refresh: job.id })).id));
    return repairAfterRouteDropped(api, ferry, dropped, { recheck });
  }
  return ended(job);
}

// enableClientHelloSplit saves the TLS ClientHello split setting, then
// checks the network again with it; a stopped environment starts instead
// (start), so the flow still ends with a checked network.
export async function enableClientHelloSplit(api, start) {
  const settings = await api("/settings");
  const payload = { ...settings, tls_client_hello_split: true };
  delete payload.browser_home_url;
  const job = await api("/settings", payload);
  ended(await waitForJob(api, job.id));
  if ((await api("/status")).vm_running) return recheckNetwork(api);
  if (start) return start();
}

// autoInterface sets 出口网卡 back to 自动 (D31) and carries on as
// enableClientHelloSplit does: a running environment checks its network again,
// a stopped one starts (start) when given.
export async function autoInterface(api, start) {
  const settings = await api("/settings");
  const payload = { ...settings, outbound_interface: "" };
  delete payload.browser_home_url;
  const job = await api("/settings", payload);
  ended(await waitForJob(api, job.id));
  if ((await api("/status")).vm_running) return recheckNetwork(api);
  if (start) return start();
}

// enableInstallTLS12 saves the install TLS 1.2 mode, then continues the
// install (carryOn), which ends where the install ends.
export async function enableInstallTLS12(api, carryOn) {
  const settings = await api("/settings");
  const payload = { ...settings, install_tls12_compat: true };
  delete payload.browser_home_url;
  const job = await api("/settings", payload);
  ended(await waitForJob(api, job.id));
  return carryOn?.();
}

// restartEnvironment restarts the running environment for what it reads at its
// start (a new exit's time zone) and waits for the end. One job: nothing can
// come between the stop and the start and leave it stopped. A job that came
// first is waited for (409 names one), and an environment stopped meanwhile
// stays so: its next start reads the same.
export async function restartEnvironment(api, interval) {
  for (let tries = 1; ; tries++) {
    await settleJob(api, interval);
    if (!(await api("/status")).vm_running) return null;
    try {
      const job = await api("/environment/restart", {});
      return ended(await waitForJob(api, job.id, interval));
    } catch (error) {
      if (error.status !== 409 || tries === 3) throw error;
    }
  }
}

// ENVIRONMENT_TOOLS_CONFIRM is the confirmation 更新环境工具 asks first
// (environment-versions.jsx). Untranslated: the dialog translates it.
export const ENVIRONMENT_TOOLS_CONFIRM = {
  title: "更新环境工具？",
  body: "即将重启浏览器和编辑器，编辑器里的终端将结束运行，请确认你的工作已保存。工作台终端继续运行。",
  confirm: "更新工具",
};

// updateEnvironmentTools runs 更新环境工具 from a failure (a session that
// could not start Claude Code): asked first, then waited for to its end.
export async function updateEnvironmentTools(api, confirm) {
  if (!(await confirm(ENVIRONMENT_TOOLS_CONFIRM))) return TOOL_CANCELED;
  const job = await api("/environment/tools", {});
  return ended(await waitForJob(api, job.id));
}

// openSettingsSection asks the settings page to show one section (加密 DNS).
export function openSettingsSection(section) {
  setTimeout(() => window.dispatchEvent(new CustomEvent("cage-settings-section", { detail: section })), 0);
}

// desktopFlow runs Claude Desktop actions in turn, each to its end: install
// or update then open, close then open. The flow ends with the window open.
export async function desktopFlow(api, ...actions) {
  let job;
  for (const action of actions) {
    const accepted = await api(`/claude-desktop/${action}`, {});
    job = ended(await waitForJob(api, accepted.id));
  }
  return job;
}

// appFlow is desktopFlow for a plugin desktop application served at path
// (plugin-desktop-app-state.mjs desktopAppPath). Opening and closing are no
// jobs (local): they end when the application's status no longer shows them.
export async function appFlow(api, path, ...actions) {
  let job;
  for (const action of actions) {
    const accepted = await api(`${path}/${action}`, {});
    job = accepted?.local ? await waitForAppOp(api, path, accepted.id) : ended(await waitForJob(api, accepted.id));
  }
  return job;
}

// waitForAppOp waits for an application's opening or closing (id) to end,
// and throws its failure.
export async function waitForAppOp(api, path, id, interval = 800) {
  for (;;) {
    const state = await api(`${path}/status`);
    if (!state?.busy || state.op !== id) {
      if (state?.error && state.op === id) throw Object.assign(new Error(state.error), { failure: state.failure, jobEnded: true });
      return state;
    }
    await new Promise((resolve) => setTimeout(resolve, interval));
  }
}

// restoreFerry builds the Ferry chain again (restoreFerryChain), then carries
// the flow through: the network is checked again with the environment
// running, else start() starts it.
export async function restoreFerry(api, start) {
  const runJob = async (action, input) => runFerryJob(api, await api(`/proxy/${action}`, input));
  // One Ferry run at a time, with the card's (review 12-12 #10).
  await exclusiveFerryRun(() => restoreFerryChain(api, runJob));
  if ((await api("/status")).vm_running) return recheckNetwork(api);
  if (start) return start();
}
