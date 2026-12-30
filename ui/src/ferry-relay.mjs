// The 前置 of a Ferry chain, one field whoever it is from: a configuration of
// the proxy software on this computer, a subscription link, or node links.

// localRelays: what this computer's proxy software has that can be imported
// (GET /proxy/local-configs), the one in use first, then those that can be
// updated from their link. A client that lists its running configuration
// beside the profile it was made from is offered with the profile alone.
export function localRelays(configs) {
  const usable = (configs || []).filter((config) => config?.id && !config.error && !config.migration_guide && config.nodes > 0);
  const profile = (config) => usable.some((other) => other !== config && other.client === config.client && other.current && other.refreshable);
  return usable
    .filter((config) => !(config.current && !config.refreshable && profile(config)))
    .map((config, index) => ({ config, index }))
    .sort((a, b) => Number(b.config.current) - Number(a.config.current)
      || Number(b.config.refreshable) - Number(a.config.refreshable) || a.index - b.index)
    .map(({ config }) => config);
}

// sameLocal finds a configuration again after its software rewrote it: the ID
// is bound to the content, file to where it is kept. Two may share a name.
export const sameLocal = (configs, picked) => configs.find((config) => config.id === picked.id)
  || configs.find((config) => config.file && config.file === picked.file) || null;

// relayLabels names each of them for the field, no two alike.
export function relayLabels(locals, tr) {
  const seen = new Map();
  return locals.map((config) => {
    const label = [config.client, tr(config.name), tr("{0} 个节点", config.nodes)].join(" · ");
    const count = (seen.get(label) || 0) + 1;
    seen.set(label, count);
    return { config, label: count > 1 ? `${label} (${count})` : label };
  });
}

// nodeLinks: the node links (ss://, vmess://, …) in what was typed or pasted,
// a line each as the import takes them; "" when it is something else. A
// one-line field turns the lines into spaces.
export function nodeLinks(text) {
  const value = String(text ?? "").trim();
  if (!/^(?!https?:)[a-z][a-z0-9+.-]*:\/\/\S/i.test(value)) return "";
  return value.split(/\s+(?=[a-z][a-z0-9+.-]*:\/\/)/i).join("\n");
}
