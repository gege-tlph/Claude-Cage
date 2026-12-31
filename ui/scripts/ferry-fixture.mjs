// A stand-in for the backend's proxy and Ferry endpoints, for the Ferry
// smokes: sources, the route, jobs, delays and the Ferry sign-in follow the
// backend's rules as far as the Ferry pages see them. Nothing reaches a
// running Cage, a Ferry server, a node or a subscription.
//
//   - import adds a source with the nodes of the link (links below);
//   - refresh of a source with a node of the applied route, without
//     confirm_refresh, is refused with proxy-route-removed, as the backend
//     refuses an update whose subscription has none of those nodes;
//   - delete of a source the route uses is refused;
//   - on Ferry, at its exit, a route to any other exit is refused
//     (ferryKeepsExit), and nothing is measured while the core is stopped;
//   - a Ferry exit answers /proxy/delay only when the route is relay → exit
//     and pairWorks says the pair carries it.
export const LINK_A = "https://airport-a.example/sub/a";
export const LINK_B = "https://airport-b.example/sub/b";
export const FERRY_SERVER = "https://ferry.example:8443";
const FIRST_RUN = new Set(["GET /proxy", "GET /ferry", "GET /proxy/local-configs", "POST /proxy/import-local", "POST /proxy/import", "POST /proxy/edit", "POST /proxy/refresh",
  "POST /proxy/select", "POST /proxy/restart", "POST /proxy/delay", "POST /ferry/login", "POST /ferry/devices/revoke"]);

export function ferryBackend(page, state) {
  const m = {
    links: {
      [LINK_A]: [{ id: "a1", name: "🇭🇰 香港 A1", type: "trojan" }, { id: "a2", name: "🇯🇵 日本 A2", type: "trojan" }],
      [LINK_B]: [{ id: "b1", name: "🇯🇵 日本 B1", type: "trojan" }, { id: "b2", name: "🇸🇬 新加坡 B2", type: "trojan" }],
    },
    sources: [],
    // An import is saved, and then the check through the route in use fails.
    checkFails: false,
    // The check after a route and after a sign-in fails with these words.
    checkError: "",
    // This computer's proxy software: configurations with their node list.
    locals: [],
    route: [],
    // A 前置 applied alone only for Ferry to be reached through it.
    connecting: "",
    // A Ferry exit put on that has not answered yet.
    untried: "",
    running: false,
    ferryNodes: [{ id: "fj", name: "🇯🇵 JP", type: "vless" }],
    ferry: {
      server: "", user: "", exits: [], source: "", relay_source: "", last_server: FERRY_SERVER, last_user: "张三",
      signed_in: false, session_ended: false, account_off: "", device: "0123456789abcdef", device_name: "TEST-PC",
      max_devices: 0, revoked: false, revoked_own: false, cleanup: false, exit_moved: null, fallback: "", subscription_off: false, exit_ok: null,
    },
    deadRelays: new Set(),
    // Nodes a select of fails for (gone from their source meanwhile).
    failSelect: new Set(),
    pairWorks: () => true,
    // login(body) answers the sign-in: undefined signs in.
    login: () => undefined,
    // logout() answers 退出 Ferry: undefined signs out.
    logout: () => undefined,
    // How long a route job runs, in ms.
    routeHold: 0,
    // And the import of the exits after a sign-in.
    loginHold: 0,
    calls: [],
    jobs: 0,
  };
  const atFerry = () => m.ferryNodes.some((node) => node.id === m.route.at(-1));
  const held = () => m.ferry.cleanup && atFerry();
  const managed = () => Boolean(m.ferry.signed_in || m.ferry.session_ended || held());
  // What /status says of it (ferry_use.go).
  const tell = () => {
    state.status = { ...state.status, ferry_managed: managed(), network_hold: held() ? (m.ferry.revoked_own ? "ferry_signed_out" : "ferry_revoked") : undefined };
  };
  // The route in use before one of Ferry's exits was tried, until that exit
  // answers: a try that failed may go back to it.
  let left = [];
  const keepsExit = (route) => managed() && atFerry() && !m.ferryNodes.some((node) => node.id === route.at(-1)) && route.join() !== left.join();
  const apply = (route) => {
    const was = atFerry();
    if (!was) left = m.route;
    m.route = route;
    m.connecting = "";
    m.untried = atFerry() && (!was || m.untried) ? route.at(-1) : "";
  };
  const newID = () => {
    let n = m.sources.length + 1;
    while (m.sources.some((source) => source.id === `src-${n}`)) n++;
    return `src-${n}`;
  };
  const uses = (source) => source.nodes.some((node) => m.route.includes(node.id));
  const job = (route, { error = "", recovery = "", hold = 0, imported = "" } = {}) => {
    const id = `ferry-job-${++m.jobs}`;
    const finish = () => { state.status = { ...state.status, job: { id, kind: "proxy", running: false, error, recovery, message: "", ...(imported && { proxy_import: { source_id: imported } }) } }; };
    if (hold > 0) {
      state.status = { ...state.status, job: { id, kind: "proxy", running: true, message: "正在应用内置代理节点…" } };
      setTimeout(finish, hold);
    } else finish();
    return route.fulfill({ json: { id } });
  };
  const refuse = (route, status, body, recovery = "") => route.fulfill({
    status, contentType: "text/plain; charset=utf-8", headers: recovery ? { "X-Cage-Recovery": recovery } : {}, body,
  });
  const proxyView = () => ({
    sources: m.sources.map((source) => ({ ...source, relay: Boolean(source.relay || source.name === "前置订阅" && source.remote), nodes: source.nodes.map((node) => ({ ...node })) })),
    selected: m.route.at(-1) || "", connecting: m.connecting, route: [...m.route], route_hops: m.route.map((id) => ({ node_id: id })),
    running: m.running, active: true, core_available: true, port: 17896, state: "prepared", state_label: "待启动环境",
  });
  const ferrySource = () => ({ id: "ferry", name: "Ferry", remote: true, host: "ferry.example", interval_hours: 12, nodes: m.ferryNodes.map((node) => ({ ...node })) });

  const handler = async (route) => {
    const request = route.request();
    const path = new URL(request.url()).pathname.replace(/^\/api/, "");
    const body = request.method() === "POST" ? request.postDataJSON() || {} : null;
    // Before the account exists only the first run's own requests go
    // through (the backend's firstRunRoute).
    if (!state.account.exists && !FIRST_RUN.has(`${request.method()} ${path}`)) return route.fulfill({ status: 423, body: "Cage lite 已锁定，请先登录" });
    if (body) m.calls.push({ path, body });
    if (path === "/proxy" && !body) return route.fulfill({ json: proxyView() });
    if (path === "/ferry" && !body) return route.fulfill({ json: { ...m.ferry, managed: managed(), held: held(), exit_untried: Boolean(m.untried) && m.untried === m.route.at(-1) } });
    if (path === "/proxy/local-configs") return route.fulfill({ json: { configs: m.locals.map(({ list, ...config }) => ({ file: `file-${config.id}`, relay_source: `relay-${config.id}`, ...config, nodes: list.length })) } });
    if (path === "/proxy/import-local") {
      const config = m.locals.find((item) => item.id === body.id);
      if (!config) return job(route, { error: "这份配置已经更新或不在原位置，请点击“重新检测”后再导入" });
      const source = { id: body.relay ? `relay-${config.id}` : `local-${config.client}`, name: `${config.client} · ${config.name}`, remote: config.refreshable, relay: Boolean(body.relay), host: config.refreshable ? "airport-l.example" : "", interval_hours: 0, nodes: config.list.map((node) => ({ ...node })) };
      m.sources = [...m.sources.filter((item) => item.id !== source.id), source];
      return job(route, { imported: source.id, error: m.checkFails ? "代理节点已保存，但外网未能恢复，请重新登录后点击“重新连网”。" : "" });
    }
    if (path === "/proxy/import" && body.content) {
      m.sources.push({ id: newID(), name: body.name, remote: false, relay: Boolean(body.relay), host: "", interval_hours: 0, nodes: body.content.split("\n").map((link, at) => ({ id: `n${at + 1}`, name: decodeURIComponent(link.split("#")[1] || link), type: "ss" })) });
      return job(route);
    }
    if (path === "/proxy/import" && body.like) {
      const like = m.sources.find((item) => item.id === body.like);
      if (!like?.remote) return refuse(route, 400, "订阅来源不存在");
      const id = newID();
      m.sources.push({ ...like, id, name: body.name, nodes: like.nodes.map((node) => ({ ...node, id: `${node.id}+` })) });
      return job(route, { imported: id });
    }
    if (path === "/proxy/import") {
      const nodes = m.links[body.url];
      if (!nodes) return job(route, { error: "导入订阅失败，原因是订阅服务器返回 HTTP 404。解决建议：到服务商处重新复制订阅地址。" });
      m.sources.push({ id: newID(), name: body.name, remote: true, host: new URL(body.url).hostname, interval_hours: body.interval_hours || 24, nodes: nodes.map((node) => ({ ...node })) });
      return job(route);
    }
    if (path === "/proxy/edit") return job(route);
    if (path === "/proxy/refresh") {
      const source = m.sources.find((item) => item.id === body.id);
      if (source && source.id !== "ferry" && uses(source) && !body.confirm_refresh) {
        return job(route, { error: `订阅更新移除或跳过了当前出口或中转节点 "${source.nodes[0].name}"：更新后的订阅里没有所选节点；原配置已保留，请先应用其他节点再更新`, recovery: "proxy-route-removed" });
      }
      return job(route);
    }
    if (path === "/proxy/delete") {
      const source = m.sources.find((item) => item.id === body.id);
      if (!source) return job(route, { error: "订阅来源不存在" });
      if (uses(source)) return job(route, { error: "该来源包含当前代理链中的节点，请先选择并应用其他来源的节点" });
      m.sources = m.sources.filter((item) => item !== source);
      if (source.nodes.some((node) => node.id === m.connecting)) { m.connecting = ""; m.running = false; }
      return job(route);
    }
    if (path === "/proxy/restart") {
      if (!m.route.length && !m.connecting) return refuse(route, 400, "还没有应用节点");
      m.running = true;
      return job(route);
    }
    if (path === "/proxy/select") {
      if (keepsExit([body.node_id])) return refuse(route, 409, "更换代理失败，原因是正在使用 Ferry，出口由公司指定。");
      if (m.failSelect.has(body.node_id)) return job(route, { error: "节点不存在" });
      if (body.connect_only) {
        if (m.route.length) return refuse(route, 409, "已有应用中的节点，不能只连接前置");
        m.connecting = body.node_id;
        m.running = true;
        return job(route);
      }
      apply([body.node_id]);
      m.running = true;
      return job(route);
    }
    if (path === "/proxy/route") {
      // As the backend: a hop is managedproxy.RouteHop, and readJSON refuses
      // unknown fields (GET's group_name, candidate_count, active_node_id).
      const extra = (body.hops || []).flatMap((hop) => Object.keys(hop)).find((key) => key !== "node_id" && key !== "relay");
      if (extra) return refuse(route, 400, `不支持字段 ${extra}`);
      const next = body.node_ids ? [...body.node_ids] : body.hops.map((hop) => hop.node_id);
      if (keepsExit(next)) return refuse(route, 409, "更换代理失败，原因是正在使用 Ferry，出口由公司指定。");
      apply(next);
      m.running = true;
      return job(route, { hold: m.routeHold, error: m.checkError });
    }
    if (path === "/proxy/delay") {
      const measured = (id) => {
        if (!m.running) return { error: "测速失败：代理核心未运行" };
        if (m.ferryNodes.some((node) => node.id === id)) {
          const [relay, exit] = m.route;
          if (m.route.length !== 2 || exit !== id || !m.pairWorks(relay, exit)) return { error: "测速失败：连接节点或前置失败" };
          left = [];
          m.untried = "";
          return { delay: 180 };
        }
        if (m.deadRelays.has(id)) return { error: "测速超时" };
        return { delay: 60 + m.sources.flatMap((source) => source.nodes).findIndex((node) => node.id === id) };
      };
      if (body.node_ids) return route.fulfill({ json: { results: body.node_ids.map((id) => ({ node_id: id, ...measured(id) })) } });
      const { delay, error } = measured(body.node_id);
      return error ? refuse(route, 400, error) : route.fulfill({ json: { delay } });
    }
    if (path === "/ferry/login") {
      Object.assign(m.ferry, { last_server: body.server, last_user: body.username });
      const answer = m.login(body);
      if (answer) return refuse(route, answer.status, answer.body, answer.recovery);
      const at = m.sources.findIndex((source) => source.id === "ferry");
      if (at >= 0) m.sources[at] = { ...ferrySource(), updated_at: new Date().toISOString() };
      else m.sources.push(ferrySource());
      Object.assign(m.ferry, { server: body.server, user: body.username, exits: m.ferryExits || [{ name: "🇯🇵 JP", region: "JP" }], source: "ferry", signed_in: true, session_ended: false,
        revoked: false, revoked_own: false, cleanup: false,
        relay_source: m.sources.some((source) => source.id && source.id === body.relay_source) ? body.relay_source : m.ferry.relay_source });
      tell();
      const reply = { user: body.username, source: "Ferry", exits: m.ferry.exits };
      const id = `ferry-job-${++m.jobs}`;
      const finish = () => { state.status = { ...state.status, job: { id, kind: "proxy", running: false, error: m.checkError } }; };
      if (m.loginHold) {
        state.status = { ...state.status, job: { id, kind: "proxy", running: true, message: "正在导入出口…" } };
        setTimeout(finish, m.loginHold);
      } else finish();
      return route.fulfill({ json: { ...reply, job: { id } } });
    }
    if (path === "/ferry/logout") {
      const answer = m.logout();
      if (answer) return refuse(route, answer.status, answer.body);
      Object.assign(m.ferry, { signed_in: false, session_ended: false, revoked: true, revoked_own: true, cleanup: atFerry(), exits: [] });
      tell();
      return route.fulfill({ json: { ...m.ferry, managed: managed(), held: held() } });
    }
    if (path === "/ferry/leave") {
      m.sources = m.sources.filter((source) => source.id !== "ferry");
      if (atFerry() || m.connecting) { m.route = []; m.connecting = ""; m.running = false; }
      Object.assign(m.ferry, { server: "", user: "", source: "", relay_source: "", exits: [], signed_in: false, session_ended: false, revoked: false, revoked_own: false, cleanup: false, exit_moved: null, last_server: "", last_user: "" });
      tell();
      return job(route);
    }
    if (path === "/ferry/exit") {
      if (body.country !== m.ferry.exit_moved?.to) return refuse(route, 409, "公司的出口又换了");
      m.ferry.exit_moved = null;
      return job(route);
    }
    return route.fallback();
  };
  // GET /status, which the backend answers before the account exists too.
  const status = (route) => (state.account.exists ? route.fallback() : route.fulfill({ json: { ...state.status } }));
  return { m, tell, install: async () => {
    tell();
    await page.route(/\/api\/(proxy|ferry)(\/|$|\?)/, handler);
    await page.route(/\/api\/status(\?|$)/, status);
  } };
}

// routeCalls are the route changes the page asked for, in order.
export const routeCalls = (m) => m.calls.filter((call) => ["/proxy/select", "/proxy/route"].includes(call.path))
  .map((call) => (call.body.node_ids || [call.body.node_id]).join(">"));
