// Whether the add/edit source form holds changes of its own. Opening an
// untouched "add source" or "edit source" form must not block setup.
// From upstream PR #915 (isSourceFormDirty); the defaults match
// proxy-settings.jsx's emptyForm and emptyManual.

const defaultInterval = 24;

export function isSourceFormDirty(form, mode, manual, sources = [], nodeEdit = null) {
  if (!form) return false;
  if (form.id) {
    const existing = sources.find((src) => src.id === form.id);
    if (!existing) return true;
    if ((form.name ?? "") !== (existing.name ?? "")) return true;
    if (Number(form.interval_hours ?? 0) !== Number(existing.interval_hours ?? 0)) return true;
    if (String(form.url ?? "").trim() !== "") return true;
    if (String(form.content ?? "").trim() !== "") return true;
    // A node setting typed into the node editor is not saved yet either.
    if (nodeEditChanges({ ...existing, remote: form.remote ?? existing.remote }, nodeEdit).changed) return true;
    return false;
  }
  if (String(form.name ?? "").trim() !== "") return true;
  if (mode === "url") {
    return (
      String(form.url ?? "").trim() !== "" ||
      Number(form.interval_hours ?? defaultInterval) !== defaultInterval
    );
  }
  if (mode === "file") return String(form.content ?? "").trim() !== "";
  if (mode === "manual" && manual) {
    const defaultPort = manual.type === "ssh" ? "22" : "1080";
    return Boolean(
      String(manual.name ?? "").trim() ||
      manual.type !== "socks5" ||
      String(manual.server ?? "").trim() ||
      String(manual.port ?? "") !== defaultPort ||
      String(manual.username ?? "").trim() ||
      String(manual.password ?? "") ||
      manual.sshAuth !== "password" ||
      String(manual.privateKey ?? "").trim() ||
      String(manual.passphrase ?? "") ||
      String(manual.hostKey ?? "").trim(),
    );
  }
  return false;
}

// The node editor of 编辑来源: a local source's nodes with one address (a
// WireGuard node with several peers has none), and on any source the VLESS
// REALITY nodes, whose X25519-MLKEM768 choice (reality_mlkem: source, on or
// off) is kept across refreshes. A subscription's addresses come from it.
export function editableSourceNodes(source) {
  if (!source) return [];
  return (source.nodes ?? []).filter((node) => source.remote ? Boolean(node.reality_mlkem) : !node.multiple_endpoints);
}

export function nodeEditOf(node) {
  return node
    ? { id: node.id, server: String(node.server ?? ""), port: String(node.port ?? ""), exchange: node.reality_mlkem || "" }
    : { id: "", server: "", port: "", exchange: "" };
}

// What saving the node editor sends: only what changed. changed: anything
// differs from the node; valid: a changed address is complete.
export function nodeEditChanges(source, nodeEdit) {
  const node = nodeEdit?.id ? editableSourceNodes(source).find((item) => item.id === nodeEdit.id) : null;
  if (!node) return { changed: false, valid: false, input: null };
  const server = String(nodeEdit.server ?? "").trim();
  const port = Number(nodeEdit.port);
  const address = !source.remote && (server !== String(node.server ?? "") || String(nodeEdit.port ?? "") !== String(node.port ?? ""));
  const exchange = Boolean(node.reality_mlkem) && Boolean(nodeEdit.exchange) && nodeEdit.exchange !== node.reality_mlkem;
  const valid = !address || (server !== "" && Number.isInteger(port) && port >= 1 && port <= 65535);
  const input = { id: source.id, node_id: node.id };
  if (address) Object.assign(input, { server, server_port: port });
  if (exchange) input.reality_mlkem = nodeEdit.exchange;
  return { changed: address || exchange, valid, input };
}
