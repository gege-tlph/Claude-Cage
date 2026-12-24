import { reportDiagnostic } from "./diagnostics.mjs";
import { httpErrorMessage, connectionErrorMessage, operationName, nativeFailureMessage, errorText, localizeFailure } from "./error-message.mjs";
import { assertConnection, connectionHeaders, getClientContext, isProjectSharesPath } from "./client-context.mjs";
import { installAgentNativeConsumer } from "./agent-native.js";
import { translate } from "./message-catalog.mjs";
import { lockBeforeQuit, lockLimitMs } from "./quit-lock.mjs";
import { unreachable } from "./workbench-connection.mjs";

let sessionRenewal;
class WorkbenchUnreachable extends Error { unreachable = true; }
// The desktop gateway's own words for a backend that is gone or stuck
// (internal/workbench remote_gateway.go gatewayFailure). Any other 502 is the
// backend's, about something it could not reach itself.
const GATEWAY_ANSWERS = ["与本机后台的连接已中断", "远程连接已中断", "The backend did not answer in time."];
async function responseError(response, path, method = "GET") {
  const body = await response.text();
  const error = new Error(
    httpErrorMessage(path, response.status, body, response.headers.get("Content-Type") || "", method, translate),
  );
  error.status = response.status;
  error.gateway = [502, 504].includes(response.status) && GATEWAY_ANSWERS.some((words) => body.startsWith(words));
  // A delay test names why it failed: unloaded, timeout or upstream.
  if (path === "/proxy/delay") error.delayFailure = response.headers.get("X-Cage-Proxy-Delay") || "";
  // Plugin page calls answer with a JSON-RPC error code and message.
  try {
    const value = JSON.parse(body);
    if (Number.isInteger(value?.code)) { error.code = value.code; error.detail = typeof value.message === "string" ? value.message : ""; }
    // A Ferry sign-in when every computer the account may use is signed in
    // (internal/workbench/ferry_revoke.go): the computers, to sign one out.
    if (value?.error === "device_limit" && Array.isArray(value.devices)) {
      error.deviceLimit = { limit: Number(value.limit) || 0, devices: value.devices };
      error.message = translate("已登录的电脑数已达上限");
    }
  } catch { /* Most errors are plain text. */ }
  error.recovery = response.headers.get("X-Cage-Recovery") || "";
  // A failure in three parts (internal/workbench job_failure.go).
  const failure = response.headers.get("X-Cage-Failure");
  if (failure) {
    try {
      const binary = atob(failure.replace(/-/g, "+").replace(/_/g, "/"));
      error.failure = JSON.parse(new TextDecoder().decode(Uint8Array.from(binary, (c) => c.charCodeAt(0))));
    } catch { /* The joined text in the body still reads. */ }
  }
  return error;
}
async function renewSession() {
  if (!sessionRenewal) {
    sessionRenewal = (async () => {
      const { url } = await native("refreshSession");
      const entry = new URL(url);
      if (entry.origin !== location.origin) {
        await native("reconnect");
        throw new Error(translate("工作台地址已更新，连接恢复后请重试刚才的操作。"));
      }
      const response = await fetch("/api/session", {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({ token: entry.hash.slice(1) }),
      });
      if (!response.ok) throw await responseError(response, "/session");
    })().finally(() => {
      sessionRenewal = null;
    });
  }
  return sessionRenewal;
}
// The lock covers the workbench and keeps it on the page (account.jsx). Its
// requests wait meanwhile instead of being refused, and go out at unlock: a
// list or a status does not turn into an error under the lock, nor stay one
// until its next poll after it. Requests the backend answers
// while locked (account, session, appearance, diagnostics) do not wait.
let workbenchKept = false, lockHold = null, releaseLockHold = null;
export function holdWorkbenchRequests({ kept, locked }) {
  workbenchKept = kept;
  if (locked && !lockHold) lockHold = new Promise((resolve) => { releaseLockHold = resolve; });
  else if (!locked && lockHold) { releaseLockHold(); lockHold = releaseLockHold = null; }
}
// This computer's settings, refused while its own workbench is locked
// (remote_gateway.go clientWrite). Another 423 of a client request is about
// the environment of this computer that is not on screen.
const refusedByLock = (path) => !path.startsWith("/client/") || /^\/client\/(hosts|ssh-config|plugins\/grants)(\/|$)/.test(path);
const waitsWhileLocked = (path) => !/^\/(account(\/|$)|client\/|session$|launch$|handoff$|remote\/manifest$|appearance|diagnostics)/.test(path);
const untilUnlocked = (signal) => new Promise((resolve, reject) => {
  if (signal?.aborted) { reject(signal.reason); return; }
  const abort = () => reject(signal.reason);
  signal?.addEventListener("abort", abort, { once: true });
  lockHold.then(() => { signal?.removeEventListener("abort", abort); resolve(); });
});
// The workbench's connection while the workbench is up (main.jsx). A read that
// did not get through waits for the end of the break and is sent again, once:
// what the pages read by themselves says nothing about a break that is over in
// a moment. When the connection counts as lost it fails, with lost: the
// workbench says so itself. What the user sends is never repeated, and fails
// at once.
let link = null;
const followers = new Set();
const follow = (connection) => {
  link = connection;
  for (const changed of followers) changed();
};
export function followConnection(connection) {
  follow(connection);
  return () => { if (link === connection) follow(null); };
}
// Whether a workbench is up to say that its connection is lost.
export const connectionFollowed = () => Boolean(link);
export function onConnectionFollowed(changed) {
  followers.add(changed);
  return () => followers.delete(changed);
}
// signal ends the request. read: a POST that only reads. direct: not to wait
// for the connection, for the reads that follow it.
export async function api(path, body, method, headers = {}, { signal, read = false, direct = false } = {}) {
  try { return await request(path, body, method, headers, signal); }
  catch (error) {
    const reads = read || (method || (body === undefined ? "GET" : "POST")) === "GET";
    if (!unreachable(error) || !reads || direct || !link || !waitsWhileLocked(path) || signal?.aborted) throw error;
    if (!(await link.back(signal))) throw Object.assign(error, { lost: true });
    return request(path, body, method, headers, signal);
  }
}
// A request about the environment's Claude sessions, as the parts that also
// stand on the phone's page make it: { body }, and the options of api().
export const cliRequest = (path, options = {}) => api("/cli" + path, options.body, undefined, {}, options);
async function request(path, body, method, headers, signal) {
  const connection = getClientContext().connection_id;
  const options = {
    method: method || (body === undefined ? "GET" : "POST"),
    headers: { ...connectionHeaders(path), ...(body === undefined ? {} : { "Content-Type": "application/json" }), ...headers },
    body: body === undefined ? undefined : JSON.stringify(body),
    signal,
  };
  const send = async () => {
    try { return await fetch("/api" + path, options); }
    catch (error) {
      if (signal?.aborted) throw signal.reason;
      reportDiagnostic("frontend", error);
      const message = connectionErrorMessage(path, options.method, translate);
      if (error instanceof TypeError) throw new WorkbenchUnreachable(message, { cause: error });
      throw new Error(message, { cause: error });
    }
  };
  const held = waitsWhileLocked(path);
  if (lockHold && held) await untilUnlocked(signal);
  let response = await send();
  // Authentication fails before a handler runs, so retrying this rejected
  // request once does not repeat an accepted mutation.
  if (response.status === 401 && path !== "/session" && nativeAvailable()) {
    await renewSession();
    response = await send();
  }
  if (response.status === 423 && refusedByLock(path)) {
    window.dispatchEvent(new Event("cage-account-locked"));
    // Refused as the lock came in, before a handler ran: sent again, once,
    // after unlocking. The gate lets go at its next account read if the
    // account was not locked (another 423 then stays an error).
    if (workbenchKept && held) {
      holdWorkbenchRequests({ kept: true, locked: true });
      await untilUnlocked(signal);
      response = await send();
    }
  } else if (!response.ok && lockHold && held && options.method === "GET") {
    // The lock ends the requests it had let in: a read cut short by it is
    // read again after unlocking.
    await untilUnlocked(signal);
    response = await send();
  }
  if (!response.ok) throw await responseError(response, path, options.method);
  let value;
  try { value = await response.json(); }
  catch (error) {
    if (signal?.aborted) throw signal.reason;
    reportDiagnostic("frontend", error);
    throw new Error(localizeFailure(translate, errorText.invalidResponse, operationName(path, options.method)), { cause: error });
  }
  if (path !== "/session" && !path.startsWith("/agent/native") && (!path.startsWith("/client/") || isProjectSharesPath(path))) assertConnection(connection);
  return value;
}
export async function uploadFile(path, file, { signal, onProgress } = {}) {
  const headers = connectionHeaders(path);
  const connection = getClientContext().connection_id;
  const send = () => new Promise((resolve, reject) => {
    if (signal?.aborted) { reject(new DOMException(translate("上传已取消"), "AbortError")); return; }
    const request = new XMLHttpRequest();
    const abort = () => request.abort();
    const cleanup = () => signal?.removeEventListener("abort", abort);
    request.open("POST", "/api" + path);
    request.setRequestHeader("Content-Type", "application/octet-stream");
    for (const [name, value] of Object.entries(headers)) request.setRequestHeader(name, value);
    request.upload.onprogress = event => onProgress?.(event.loaded, event.total || file.size);
    request.onerror = () => { cleanup(); reject(new Error(translate("上传文件失败：与 Cage lite 后台的连接中断。请恢复连接后核对目标是否已收到文件，再重新选择文件。"))); };
    request.onabort = () => { cleanup(); reject(new DOMException(translate("上传已取消"), "AbortError")); };
    request.onload = () => {
      cleanup();
      if (request.status === 423) window.dispatchEvent(new Event("cage-account-locked"));
      if (request.status !== 200) {
        const error = new Error(httpErrorMessage(path, request.status, request.responseText, request.getResponseHeader("Content-Type") || "", "POST", translate));
        error.status = request.status; reject(error); return;
      }
      try { assertConnection(connection); }
      catch (error) { reject(error); return; }
      try { resolve(JSON.parse(request.responseText)); }
      catch { reject(new Error(translate("上传文件后未收到有效确认。请先核对目标是否已收到文件，避免重复上传；仍失败时导出诊断包。"))); }
    };
    signal?.addEventListener("abort", abort, { once: true });
    request.send(file);
  });
  try { return await send(); }
  catch (error) {
    if (error.status !== 401 || !nativeAvailable() || signal?.aborted) throw error;
    await renewSession();
    return send();
  }
}
const nativeBridge = () =>
  window.cageNativeBridge || window.webkit?.messageHandlers?.cage;
export const nativeAvailable = () => Boolean(nativeBridge());
const lostLocalView = (context) =>
  context.desktop_gateway && context.mode === "local" &&
  context.connection?.state === "failed" && context.connection.error_code === "connection_lost";

async function requestLock(context, signal) {
  try {
    await api("/account/suspend", {}, undefined, {}, { signal });
  } catch (error) {
    if (error.status === 423) return;
    // The first request after CLI shutdown can fail before the next context poll.
    if (context.desktop_gateway && [409, 502].includes(error.status)) {
      const latest = await api("/client/context", undefined, undefined, {}, { signal });
      if (latest.connection_id === context.connection_id && lostLocalView(latest)) return;
    }
    throw error;
  }
}
async function suspendBeforeQuit(context, signal) {
  if (context.mode !== "local" || context.client_only || lostLocalView(context)) return;
  for (;;) {
    // Requests go to the environment shown: trying again must not lock
    // another one.
    assertConnection(context.connection_id);
    const started = Date.now();
    try { return await requestLock(context, signal); }
    catch (error) {
      if (!(error instanceof WorkbenchUnreachable)) {
        if (!signal.aborted) reportDiagnostic("frontend", error);
        throw error;
      }
      // A backend that is gone fails at once, and leaves nothing to lock. A
      // connection lost after a long wait may be a stuck one: it is asked
      // again, as that must not skip the lock.
      if (Date.now() - started < lockLimitMs) return;
    }
  }
}
// The quit in progress. Nothing shows that one waits for the lock, so it is
// easily asked for again: that joins it.
let quit = null;
function leave(context) {
  if (quit?.connection !== context.connection_id) {
    const attempt = { connection: context.connection_id };
    attempt.left = lockBeforeQuit((signal) => suspendBeforeQuit(context, signal))
      .finally(() => { if (quit === attempt) quit = null; });
    quit = attempt;
  }
  return quit.left;
}
// For quitNow, false means that the answer was to stay.
export async function native(action, extra = {}) {
  const context = getClientContext();
  const connection = context.connection_id;
  if (action === "quitNow") {
    if (!await leave(context)) return false;
    assertConnection(connection);
  }
  try {
    const result = await nativeBridge().postMessage({ action, ...extra, connection_id: connection });
    assertConnection(connection);
    return result;
  }
  catch (error) {
    reportDiagnostic("frontend", error);
    const original = error?.message || String(error);
    const message = nativeFailureMessage(action, original, translate);
    if (message === original) throw error;
    throw new Error(message, { cause: error });
  }
}
export const readClipboard = () =>
  nativeAvailable() ? native("clipboardRead") : navigator.clipboard.readText();
export const writeClipboard = (text) =>
  nativeAvailable()
    ? native("clipboardWrite", { text })
    : navigator.clipboard.writeText(text);
export function normalizeURL(text) {
  const value = text.trim();
  if (!value || value === "about:blank") return "about:blank";
  if (/^https?:\/\//i.test(value)) return new URL(value).href;
  if (/^[a-z][a-z\d+.-]*:/i.test(value) && !/^localhost:\d+/i.test(value))
    throw new Error(translate("地址仅支持 http 或 https"));
  if (
    !/\s/.test(value) &&
    (value.includes(".") || /^localhost(?::\d+)?(?:\/|$)/i.test(value))
  )
    return new URL(
      (/^localhost|^127\./.test(value) ? "http://" : "https://") + value,
    ).href;
  return "https://www.google.com/search?q=" + encodeURIComponent(value);
}

installAgentNativeConsumer({ api, native, nativeAvailable, getContext: getClientContext });
