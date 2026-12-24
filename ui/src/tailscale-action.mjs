// The backend gives up on the plugin after 15 s (internal/workbench/tailnet.go)
// and says that the action was not finished, but the plugin may still finish
// it. done names what a state shows then: what the action's own answer would
// have shown (tools/tailnet/main.go run).
const online = ({ backend }) => backend === "Running" || backend === "NeedsMachineAuth";
const forwarded = ({ forwards }, { host, port }) => (forwards || []).some((entry) => entry.host === host && entry.port === port);
const linked = (now, body, before) => online(now) || Boolean(now.auth_url) && now.auth_url !== before?.auth_url;
const off = (now) => !now.enabled;
const done = {
  connect: linked,
  login: linked,
  disconnect: off,
  logout: off,
  // The address is saved here first: the plugin has it once it stopped the
  // connection to the old server.
  "control-server": (now, body, before) => off(now) && (now.control_url || "") !== (before?.control_url || ""),
  "add-key": (now, body, before) => (now.keys?.length || 0) > (before?.keys?.length || 0),
  "remove-key": (now, { key }) => !now.keys?.includes(key),
  "open-service": forwarded,
  "acknowledge-rename": (now) => !now.renamed_from,
  install: (now) => now.installed,
};

// doneAfterAll answers, for an action that failed (before: the last state
// read until then), whether a state shows that it was done after all. One
// that already showed it says nothing about the action.
export function doneAfterAll(action, body, before) {
  const shows = done[action];
  if (!shows || before && shows(before, body, before)) return () => false;
  return (now) => Boolean(shows(now, body, before));
}
