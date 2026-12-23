// Every "always allow" the user gave, as the plugin settings and the
// plugin pages list them. Kind is host-mode, plugin, remote-plugin (a remote
// host using a plugin of this computer) or project (from before host mode).
// State is empty for a grant in force: "stale" when the plugin came to
// declare a permission the user did not agree to, "missing" when it is not
// installed, "legacy" for a project's grant. Those allow nothing now.

// hostModeActive says whether host mode is in effect: the host tools are on
// and so is host mode itself.
export function hostModeActive(view) {
  return Boolean(view?.enabled && view.plugins?.some(plugin => plugin.built_in && plugin.name === "commands" && plugin.enabled !== false));
}

// hostModeAlways says whether host mode is allowed for good: its commands
// and file tools run without asking.
export function hostModeAlways(view) {
  return grantList(view).some(grant => grant.kind === "host-mode" && !grant.state);
}

// grantList reads the grants from the plugin list. A host from before the
// plugin settings listed them has none of its own: its plugins say which are allowed.
export function grantList(view) {
  if (Array.isArray(view?.grants)) return view.grants;
  const list = [];
  for (const plugin of view?.plugins || []) {
    const hostMode = plugin.built_in && plugin.name === "commands";
    if (plugin.always) list.push({ kind: hostMode ? "host-mode" : "plugin", name: plugin.name, permissions: plugin.permissions || [] });
    for (const project of plugin.always_projects || []) list.push({ kind: "project", name: project, permissions: [], state: "legacy" });
  }
  return list;
}

// alwaysAsks says whether every operation is asked about first: nothing is
// listed as allowed for good. client is this computer's own list while a remote
// host is selected (remote); one that could not be read says nothing.
export function alwaysAsks(view, { remote = false, client = null } = {}) {
  if (!view || grantList(view).length) return false;
  return !remote || Boolean(client && !client.error && !client.grants.length);
}

// grantRevoke is what the host is asked to take one back, by its key where
// the host gives one.
export function grantRevoke(grant) {
  if (grant.key) return { revoke_grant: grant.key };
  if (grant.kind === "project") return { plugin: "commands", always: false, project: grant.name };
  return { plugin: grant.name, always: false };
}

// pluginGrants are the grants of one plugin; inForce says whether its tools
// are allowed for good on this computer.
export function pluginGrants(grants, plugin) {
  const hostMode = plugin?.built_in && plugin.name === "commands";
  const own = grants.filter(grant => hostMode
    ? grant.kind === "host-mode" || grant.kind === "project"
    : grant.name === plugin?.name && (grant.kind === "plugin" || grant.kind === "remote-plugin"));
  const inForce = own.some(grant => (grant.kind === "host-mode" || grant.kind === "plugin") && !grant.state);
  return { own, inForce };
}

// grantScope is what a grant covers, as the backend grants it: the parts to
// translate, and whether the permissions it was given for follow them. where
// says where host mode runs: this computer, or the remote host the window
// works on.
export function grantScope(grant, where = "这台电脑") {
  if (grant.state === "missing") return { parts: ["已失效", "未安装"], permissions: false };
  if (grant.state === "stale") return { parts: ["已失效", "权限有变"], permissions: false };
  if (grant.state || grant.kind === "project") return { parts: ["已失效"], permissions: false };
  if (grant.kind === "host-mode") return { parts: [where], permissions: true };
  if (grant.kind === "remote-plugin") return { parts: ["远程主机调用", "全部工具"], permissions: true };
  return { parts: ["全部工具"], permissions: true };
}
