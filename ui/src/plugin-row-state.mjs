// Whether a plugin can be used, for its row in the sidebar: one that cannot is
// grey, whether it is turned off, has a problem or still has to be set up. Why
// is on its page. state is { tone } from host-plugins.jsx.
export function pluginUsable({ tone }, needsSettings = false) {
  return tone !== "off" && tone !== "problem" && !needsSettings;
}
