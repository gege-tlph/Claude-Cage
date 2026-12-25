// An ended terminal and the new one in its place. 继续会话, 新建终端 and a
// session opened again make another terminal; the terminal list can name it
// before the request answers, and can lose the ended one before either.

const terminals = (tabs) => tabs.filter((tab) => tab.kind === "terminal");

// terminalSuccessors: the terminals of previous that the list no longer has,
// each with the listed one that serves its Claude Code session now: a Map of
// tab ids.
export function terminalSuccessors(previous, listed) {
  const known = new Set(listed.map((tab) => tab.id)), successors = new Map();
  for (const tab of terminals(previous)) {
    if (!tab.cli_session_id || known.has(tab.id)) continue;
    const same = terminals(listed).filter((item) => item.cli_session_id === tab.cli_session_id);
    const next = same.find((item) => !item.closed) || same[0];
    if (next) successors.set(tab.id, next.id);
  }
  return successors;
}

// remainingTerminals: those of previous that stay (kept) though the list lost
// them, ended whatever the list said last. One with a successor goes.
export function remainingTerminals(previous, listed, kept, successors = new Map()) {
  const known = new Set(listed.map((tab) => tab.id));
  return terminals(previous).filter((tab) => kept.has(tab.id) && !known.has(tab.id) && !successors.has(tab.id))
    .map((tab) => tab.closed ? tab : { ...tab, closed: true, stopping: false, host_input: false, claude_running: false, login_pending: false });
}

// withTerminal adds a terminal to the tabs: where it was, or where the last
// one of its session was, else at the end.
export function withTerminal(tabs, tab) {
  const same = (item) => item.id === tab.id || Boolean(tab.cli_session_id) && item.cli_session_id === tab.cli_session_id;
  const at = tabs.findIndex(same), rest = tabs.filter((item) => !same(item));
  rest.splice(at < 0 ? rest.length : at, 0, tab);
  return rest;
}

// succeedLayout: the page on screen (workspace-state.mjs focusTab) with each
// terminal's successor in its half.
export function succeedLayout(layout, successors) {
  const follow = (id) => {
    for (let left = successors.size; left > 0 && successors.has(id); left--) id = successors.get(id);
    return id;
  };
  const active = follow(layout.active), other = follow(layout.other);
  if (active === layout.active && other === layout.other) return layout;
  return other && other !== active ? { ...layout, active, other } : { active };
}
