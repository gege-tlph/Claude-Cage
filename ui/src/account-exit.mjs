// Account exits (账号出口) and their 前置.
// - A Ferry exit always goes through the environment's 前置; no switch.
// - Any other node goes out directly unless 「需要前置」 is on; then the
//   account picks the 前置 from every node but the exit itself and Ferry's.
//   It stays when the exit changes, and is chosen again when it cannot.
// - A route the running core lacks is saved and applied only after the user
//   agreed: the core restarts, which drops every connection.

export function ferryNode(sources, id) {
  return Boolean(id) && sources.some((source) => source.ferry && source.nodes.some((node) => node.id === id));
}

// exitChoices are the exits an account may be put on: every node, or where Ferry
// decides the environment's exit only Ferry's own. The one it has stays in the
// list until it is changed.
export function exitChoices(sources, managed, current = "") {
  if (!managed) return sources;
  return sources.map((source) => (source.ferry ? source : { ...source, nodes: source.nodes.filter((node) => current && node.id === current) }))
    .filter((source) => source.nodes.length);
}

export function nodeName(sources, id) {
  for (const source of sources) {
    const found = source.nodes.find((node) => node.id === id);
    if (found) return found.name;
  }
  return "";
}

// viaUsable: via can be the 前置 of exit (it may be blocked or removed since).
export function viaUsable(sources, exit, via) {
  return viaChoices(sources, exit).some((source) => source.nodes.some((node) => node.id === via));
}

// viaForExit is the draft's 前置 once its exit changes: null is off, "" is on
// with nothing chosen. Off with the environment's or a Ferry exit.
export function viaForExit(sources, exit, via) {
  if (!exit || ferryNode(sources, exit) || via === null) return null;
  return viaUsable(sources, exit, via) ? via : "";
}

// The backend changed nothing and asks for the user's consent first
// (accountRouteRecovery in account_network.go): to the restart of the core,
// to the closing of the account's Desktop, and its browser when it has one
// ("-desktop": no browser), or both;
// "-default": the restored default Desktop signed in as the account closes
// too (review S4); "-browser-default" and "-default-only": the account's own
// Desktop is the default Desktop, which closes with its browser or alone.
// routeConsent is what the reply sends once the user agreed.
export function routeConsent(recovery) {
  switch (recovery) {
    case "account-route-confirm": return { confirm_apply: true };
    case "account-route-confirm-close":
    case "account-route-confirm-close-default":
    case "account-route-confirm-close-desktop":
    case "account-route-confirm-close-desktop-default":
    case "account-route-confirm-close-browser-default":
    case "account-route-confirm-close-default-only": return { confirm_close: true };
    case "account-route-confirm-restart-close":
    case "account-route-confirm-restart-close-default":
    case "account-route-confirm-restart-close-desktop":
    case "account-route-confirm-restart-close-desktop-default":
    case "account-route-confirm-restart-close-browser-default":
    case "account-route-confirm-restart-close-default-only": return { confirm_apply: true, confirm_close: true };
    default: return null;
  }
}

const asksToConfirm = (error) => Boolean(routeConsent(error?.recovery));

// changeAccountRoute sends a change of an account's route, asks first when
// the core must restart for it or the account's windows close, and waits
// until the route is in. confirm gets the recovery, for what to name. false:
// the answer was no, and nothing changed.
export async function changeAccountRoute({ send, confirm, waitJob }, input = {}) {
  let reply;
  let agreed = {};
  for (;;) {
    try {
      reply = await send({ ...input, ...agreed });
      break;
    } catch (error) {
      const consent = routeConsent(error?.recovery);
      // Asked again for what the user already agreed to: not a question.
      if (!consent || Object.keys(consent).every((key) => agreed[key])) throw error;
      if (!(await confirm(error.recovery))) return false;
      agreed = { ...agreed, ...consent };
    }
  }
  const job = reply?.apply_job ? await waitJob(reply.apply_job) : null;
  if (job?.error) throw Object.assign(new Error(job.error), { failure: job.failure });
  return true;
}

// startLoginOnRoute starts the sign-in of an account to be added. When its
// route must go in first, that is done before the sign-in, which holds the
// lock the restart of the core needs. null: the answer was no.
export async function startLoginOnRoute({ start, send, confirm, waitJob }) {
  let recovery;
  try {
    return await start();
  } catch (error) {
    if (!asksToConfirm(error)) throw error;
    recovery = error.recovery;
  }
  // Already asked here, not again for the same route.
  if (!(await confirm(recovery))) return null;
  // Agreed already: it sends login_exit, whose only question is
  // account-route-confirm (the core restart for the sign-in route); no window
  // of an account closes on this path, so never route a close question here.
  await changeAccountRoute({ send, confirm: async () => true, waitJob });
  return start();
}

// The backend asks before it undoes a draft whose browser or Desktop runs
// (draftCloseRecovery in claude_accounts_http.go); confirm_close lets them
// close first.
export const DRAFT_CLOSE_RECOVERY = "account-cancel-confirm-close";

// undoAccountDraft is 撤销添加 with one question (live test 12-13: the refusal
// came only after the user had agreed). closes is what the page knows runs:
// "browser", "desktop" or ""; the question names it, and the reply agrees to
// close it. Open when the page thought it closed, the backend asks, and the
// question names unknown. false: the answer was no, and nothing changed.
export async function undoAccountDraft({ send, ask }, closes = "", unknown = "browser") {
  if (!(await ask(closes))) return false;
  try {
    await send(closes ? { confirm_close: true } : {});
  } catch (error) {
    if (closes || error?.recovery !== DRAFT_CLOSE_RECOVERY) throw error;
    if (!(await ask(unknown))) return false;
    await send({ confirm_close: true });
  }
  return true;
}

// The nodes an account may use as the 前置 of exit, by source.
export function viaChoices(sources, exit) {
  return sources
    .filter((source) => !source.ferry)
    .map((source) => ({ ...source, nodes: source.nodes.filter((node) => node.id !== exit && !node.blocked_reason) }))
    .filter((source) => source.nodes.length > 0);
}
