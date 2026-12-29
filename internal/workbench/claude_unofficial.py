"""Name the programs that use Claude's service here without being Claude's own.

What a program that passes a Claude subscription on cannot do without:

  - a grant: someone signs in on Claude's page for it, and Claude Code here is
    not signed in by that ("grant");
  - the subscription's tokens in a file or a setting of its own
    ("subscription_token"). An API key looks different ("api_key"): a program
    someone writes against the API, or a gateway for one, has that;
  - Claude's servers ("connected"), or Claude Code run for it
    ("runs_claude_code");
  - a port of its own ("listening") that answers as Claude's or OpenAI's API
    does ("serves_api").

Several of these together prove it, one alone is a suspicion. The name of a
known one (sub2api, CLIProxyAPI and their forks) is a label and proves
nothing: any program can be renamed, or lie in a folder called so.

Only a program that is at Claude's already, runs Claude Code, has such a name
or keeps such a token is asked whether it serves; never someone's other
servers. Of those with a port only the settings are searched for a token.

Runs as root, to see whose a connection is. Prints names, reasons and ports;
never a command line, a path, an address, a setting or a token.
"""
import glob
import hashlib
import http.client
import ipaddress
import json
import os
import posixpath
import re
import signal
import sqlite3
import sys
import time
from urllib.parse import urlsplit

# As they are called; a fork keeps the name or adds to it. Compared with the
# names of a program, its script and the folders they are in.
KNOWN = [(name, re.compile(r"(?:^|[^a-z0-9])(?:" + pattern + ")")) for name, pattern in (
    ("sub2api", r"sub-?2-?api"),
    ("CLIProxyAPI", r"(?:easy-?)?cli-?proxy-?api"),
    ("claude-relay-service", r"claude-relay-service"),
    ("claude-code-relay", r"claude-(?:code-)?relay(?!-service)"),
    ("claude-code-proxy", r"claude-(?:code-)?(?:api-)?proxy"),
    ("claude-code-hub", r"claude-code-hub"),
    ("claude-code-openai-wrapper", r"claude-code-openai-wrapper"),
    ("claude2api", r"claude-?2-?api"),
    ("clewdr", r"clewdr"),
    ("fuclaude", r"fuclaude"),
    ("AIClient-2-API", r"ai-?client-?2-?api"),
)]
INTERPRETERS = re.compile(r"(?:python|node|nodejs|bun|deno|java|ruby|php|uvicorn|gunicorn|uv|tsx|npx)[0-9.]*\Z")
SHELLS = {"sh", "bash", "dash", "zsh", "fish"}
# Claude's own programs, the browsers, and what Cage lite brings.
CLAUDE = re.compile(r"/@anthropic-ai/|/\.claude-code-|/\.local/share/claude/versions/|/anthropic\.claude-code-|/claude-code(?:-linux-[a-z0-9-]+)?/|/\.claude/downloads/|/claude_agent_sdk/_bundled/")
OWN = re.compile(r"\A/usr/lib/claude-desktop/|\A/opt/claude-desktop/|/chrom(?:e|ium)[^/]*\Z|/firefox[^/]*\Z|\A/usr/local/(?:lib(?!/(?:node_modules|python[0-9.]*)/)|libexec|sbin)/|/code-server/|/code-editor/|/websockify\Z")
ONCE = {"curl", "wget", "ssh", "sshd", "sshd-session", "openssl", "ping", "nc"}
# They run Claude Code for the person in front of them, and may have a port.
EDITORS = re.compile(r"/code-server/|/code-editor/|/share/code/|/jbr/bin/|/jetbrains|/(?:cursor|windsurf|antigravity|kiro|trae|zed)[^/]*/", re.I)
# Where Claude's API and sign-in answer.
SERVERS = [ipaddress.ip_network(net) for net in ("160.79.104.0/23", "2607:6bc0::/48")]
OFFICIAL_HOST = re.compile(r"(?:\A|\.)(?:anthropic\.com|claude\.ai|claude\.com)\Z")
MAX_FILE = 1 << 20
TOKEN = re.compile(rb"sk-ant-(?:o[ar]t|(api))[0-9]{2}-[A-Za-z0-9_-]{20}")
# Settings of Claude Code's own that every program started from a shell gets.
INHERITED = (b"CLAUDE_CODE_OAUTH_TOKEN=", b"ANTHROPIC_AUTH_TOKEN=")
# Asked nothing: they do not speak HTTP, and some log what they do not know.
SILENT = re.compile(r"(?:sshd?|postgres|redis-server|valkey-server|mysqld|mariadbd|mongod|memcached|docker-proxy|dockerd|containerd|systemd.*|avahi-daemon|dnsmasq|cupsd)\Z")
KEY_WANTED = re.compile(r"api[ _-]?key|authentication_error|invalid_api_key", re.I)
AUTHORIZE = re.compile(r"\Ahttps://(?:claude\.ai|claude\.com|(?:platform|console)\.(?:claude|anthropic)\.com)/(?:cai/)?oauth/authorize/?\?")
GRANTED = re.compile(r"\A(?:https://(?:platform|console)\.(?:claude|anthropic)\.com/oauth/code/(?:callback|success)|http://(?:localhost|127\.0\.0\.1):[0-9]+/[^?]*callback[^?]*\?(?:[^#]*&)?code=)")
GRANT_WAIT = 15 * 60
CHROME_EPOCH = 11644473600


def address(text):
    """An address:port of /proc/net/tcp: the words of the address reversed."""
    host, port = text.split(":")
    raw = bytes.fromhex(host)
    ip = ipaddress.ip_address(b"".join(raw[i:i + 4][::-1] for i in range(0, len(raw), 4)))
    return getattr(ip, "ipv4_mapped", None) or ip, int(port, 16)


def sockets(table):
    """What /proc/net/tcp says, by inode: a port taken connections at, or a
    connection to Claude."""
    found = {}
    for line in table.splitlines()[1:]:
        field = line.split()
        if len(field) < 10 or field[3] not in ("01", "0A"):
            continue
        try:
            if field[3] == "0A":
                ip, port = address(field[1])
                found[field[9]] = ("listen", port, not ip.is_loopback)
            else:
                ip, port = address(field[2])
                if port == 443 and any(ip.version == net.version and ip in net for net in SERVERS):
                    found[field[9]] = ("claude",)
        except ValueError:
            continue
    return found


def program(process):
    """The path that says what a process is: its script when it is run by an
    interpreter, else the program."""
    exe = process["exe"].removesuffix(" (deleted)")
    if INTERPRETERS.fullmatch(posixpath.basename(exe)):
        for argument in process["args"][1:6]:
            if argument in ("-c", "-e", "-p", "--eval"):
                break
            if argument == "-m" or argument.startswith("-") or argument in ("run", "exec"):
                continue
            return posixpath.normpath(posixpath.join(process["cwd"] or "/", argument))
    return exe


def known(path):
    text = path.lower()
    return next((name for name, pattern in KNOWN if pattern.search(text)), "")


def suspects(processes, links):
    """The processes that are neither Claude's, a browser nor Cage lite's."""
    return {pid for pid, process in processes.items() if not any(CLAUDE.search(path) or OWN.search(path) for path in (program(process), process["exe"]))}


def relations(processes, links, holds=()):
    """What each suspect has to do with Claude: {pid: (evidence, the process
    that takes connections for it or 0)}. holds: as for judge()."""
    holds = dict(holds)
    listens = {pid for pid in processes if any(link[0] == "listen" for link in links.get(pid, ()))}
    paths = {pid: program(process) for pid, process in processes.items()}
    found = {}
    outside = suspects(processes, links)
    for pid in outside:
        # The workers of one server: the port is their parent's.
        parent = processes[pid]["ppid"]
        server = pid if pid in listens else parent if parent in listens and paths[parent] == paths[pid] else 0
        evidence = set()
        if ("claude",) in links.get(pid, ()) and posixpath.basename(paths[pid]) not in ONCE:
            evidence.add("connected")
        if known(paths[pid]):
            evidence.add("name")
        if evidence and (server or "connected" in evidence) or server and holds.get(pid) == "subscription_token":
            found[pid] = (evidence, server)
    for pid, process in processes.items():
        # A server that runs Claude Code itself for whoever asks it: not in a
        # terminal, and not an editor.
        if process.get("terminal") or not any(CLAUDE.search(path) for path in (paths[pid], process["exe"])):
            continue
        parent, steps = process["ppid"], 0
        while parent in processes and posixpath.basename(processes[parent]["exe"]) in SHELLS and steps < 3:
            parent, steps = processes[parent]["ppid"], steps + 1
        if parent in outside and parent in listens and posixpath.basename(paths[parent]) not in ONCE and not EDITORS.search(processes[parent]["exe"]):
            found.setdefault(parent, (set(), parent))[0].add("runs_claude_code")
    return found


def judge(processes, links, homes, apis=(), holds=(), files=()):
    """processes: {pid: {ppid, exe, args, cwd, base_url, terminal}}; links:
    {pid: what sockets() says of the process}; homes: what was found in the
    homes; apis: the processes that serve such an API; holds: {pid: what kind
    of a credential it keeps}; files: {pid: the SHA-256 of its program}, the
    same wherever that build of it runs."""
    result, holds, files = {}, dict(holds), dict(files)
    for pid, (evidence, server) in sorted(relations(processes, links, holds).items()):
        path = program(processes[pid])
        if server:
            evidence.add("listening")
        if server in apis:
            evidence.add("serves_api")
        evidence |= {holds[one] for one in (pid, server) if holds.get(one)}
        if not evidence & {"connected", "runs_claude_code", "serves_api"}:
            continue  # A name, or a token in its folder, is not use.
        ports = sorted((link[1:] for link in links.get(server, ()) if link[0] == "listen"), key=lambda link: not link[1])
        entry = {"role": "proxy" if server else "client", "tool": known(path) or posixpath.basename(processes[pid]["exe"].removesuffix(" (deleted)")),
                 "sure": proven(evidence), "evidence": evidence, "port": ports[0][0] if ports else 0, "open": bool(ports and ports[0][1])}
        if files.get(pid):
            entry["record"] = files[pid]
        # One of a name, the one most is known of: two programs do not prove
        # each other.
        key = (entry["role"], entry["tool"])
        if key not in result or (entry["sure"], len(evidence)) > (result[key]["sure"], len(result[key]["evidence"])):
            result[key] = entry
    for name in homes.get("credentials", []):
        role = "client" if name == "opencode" else "proxy"
        # Left there by a program that may be long gone, unless it runs.
        entry = result.setdefault((role, name), {"role": role, "tool": name, "sure": False, "evidence": set(), "port": 0, "open": False})
        entry["evidence"].add("credentials")
        entry["sure"] = proven(entry["evidence"])
    claude = [process.get("base_url", "") for process in processes.values()]
    for where in {endpoint(url) for url in claude + homes.get("base_urls", [])} - {""}:
        result[("endpoint", where)] = {"role": "endpoint", "tool": where, "sure": True, "evidence": {"base_url"}, "port": 0, "open": False}
    return [{**entry, "evidence": sorted(entry["evidence"])} for _, entry in sorted(result.items())]


def proven(evidence):
    """It uses a subscription outside Claude Code, or passes Claude on. With
    an API key and no token it may be a gateway for that key."""
    works = evidence & {"connected", "runs_claude_code"}
    if evidence & {"subscription_token", "credentials"}:
        return bool(works or "serves_api" in evidence)
    return bool(works) and "serves_api" in evidence and "api_key" not in evidence


def endpoint(url):
    """Where Claude Code was pointed instead of Claude: local, remote or ""."""
    if not isinstance(url, str) or not url.strip():
        return ""
    try:
        host = urlsplit(url if "://" in url else "https://" + url).hostname or ""
    except ValueError:
        return "remote"
    if OFFICIAL_HOST.search(host):
        return ""
    try:
        return "local" if ipaddress.ip_address(host).is_loopback else "remote"
    except ValueError:
        return "local" if host == "localhost" else "remote"


def read(path, limit=MAX_FILE):
    with open(path, "rb") as stream:
        return stream.read(limit)


def link(path):
    try:
        return os.readlink(path)
    except OSError:
        return ""


def speaks_api(status, body):
    """Whether GET /v1/models was answered as Claude's or OpenAI's API does:
    with a list of models, or by asking for a key."""
    try:
        answer = json.loads(body)
    except ValueError:
        return False
    if not isinstance(answer, dict):
        return False
    if status == 200:
        models = answer.get("data")
        return isinstance(models, list) and (answer.get("object") == "list" or any(isinstance(model, dict) and isinstance(model.get("id"), str) for model in models))
    return status in (400, 401, 403) and bool(KEY_WANTED.search(json.dumps(answer)))


def ask(port, address="127.0.0.1"):
    connection = http.client.HTTPConnection(address, port, timeout=2)
    try:
        connection.request("GET", "/v1/models", headers={"Accept": "application/json"})
        response = connection.getresponse()
        return speaks_api(response.status, response.read(256 << 10))
    except (OSError, http.client.HTTPException, ValueError):
        return False
    finally:
        connection.close()


def credential(paths, environment=b"", budget=32 << 20, largest=64 << 20):
    """What a program keeps in its files and settings: "subscription_token",
    "api_key" or "". The token itself goes nowhere."""
    found = ""

    def kinds(data):
        return {"api_key" if match.group(1) else "subscription_token" for match in TOKEN.finditer(data)}

    for item in environment.split(b"\0"):
        if not item.startswith(INHERITED) and (seen := kinds(item)):
            if "subscription_token" in seen:
                return "subscription_token"
            found = "api_key"
    for path in paths:
        try:
            if budget <= 0 or not os.path.isfile(path) or os.path.getsize(path) > largest:
                continue
            with open(path, "rb") as stream:
                tail = b""
                while budget > 0 and (block := stream.read(1 << 20)):
                    budget -= len(block)
                    seen = kinds(tail + block)
                    if "subscription_token" in seen:
                        return "subscription_token"
                    if seen:
                        found = "api_key"
                    tail = block[-64:]
        except OSError:
            continue
    return found


def files_of(root, process):
    """A program's settings and data: what it has open, and the small files
    beside it. root: its /proc directory, through which a container's files
    are seen too. A home, or a folder of the system's, is not its folder."""
    paths = []
    try:
        for handle in os.listdir(root + "/fd"):
            target = link(root + "/fd/" + handle)
            if target.startswith("/") and not target.startswith(("/dev/", "/proc/", "/usr/")) and "/.claude/" not in target:
                paths.append(root + "/fd/" + handle)
    except OSError:
        pass
    for folder in {process["cwd"], posixpath.dirname(program(process))}:
        if not folder.startswith("/") or re.fullmatch(r"/|/root|/home(?:/[^/]+)?|/tmp|/(?:usr/(?:local/)?)?s?bin|/etc|/var|/opt|/usr", folder):
            continue
        inside = glob.escape(root + "/root" + folder)
        for pattern in ("/*", "/.env*", "/*/*"):
            for path in glob.glob(inside + pattern)[:200]:
                if re.search(r"\A\.env|\.(?:json|ya?ml|toml|env|db|sqlite3?|conf|txt|ini)\Z", os.path.basename(path)):
                    paths.append(path)
    return paths[:400]


def grants(history, since, now, signed_in):
    """When someone signed in on Claude's page for a program, from a browser's
    own history, and no Claude Code here was signed in by it (signed_in: when
    each one's credentials last changed). Told once the time for that is over."""
    base = sqlite3.connect("file:" + history.replace("%", "%25").replace("?", "%3f").replace("#", "%23") + "?mode=ro&immutable=1", uri=True, timeout=1)
    try:
        rows = base.execute("SELECT urls.url, visits.visit_time FROM visits JOIN urls ON urls.id = visits.url WHERE visits.visit_time > ? ORDER BY visits.visit_time",
                            (int((since + CHROME_EPOCH) * 1000000),)).fetchall()
    finally:
        base.close()
    found, asked = [], 0
    for url, stamp in rows:
        at = stamp / 1000000 - CHROME_EPOCH
        if AUTHORIZE.match(url):
            asked = at
        elif asked and at - asked <= GRANT_WAIT and GRANTED.match(url):
            asked = 0
            if now - at > GRANT_WAIT and not any(changed >= at - 60 for changed in signed_in):
                found.append(int(at))
    return found


def look(proc="/proc"):
    processes, links, tables = {}, {}, {}
    for entry in os.listdir(proc):
        if not entry.isdigit():
            continue
        root = proc + "/" + entry
        try:
            exe = link(root + "/exe")
            if not exe:
                continue  # A kernel thread, or gone.
            status = read(root + "/stat").rsplit(b")", 1)[1].split()
            args = [arg.decode("utf-8", "replace") for arg in read(root + "/cmdline", 65536).split(b"\0")]
            url = b""
            if CLAUDE.search(exe) or any(CLAUDE.search(arg) for arg in args[:4]):
                url = next((item[19:] for item in read(root + "/environ").split(b"\0") if item.startswith(b"ANTHROPIC_BASE_URL=")), b"")
            pid = int(entry)
            space = link(root + "/ns/net")
            if space not in tables:
                tables[space] = {}
                for name in ("tcp", "tcp6"):
                    try:
                        tables[space].update(sockets(read(root + "/net/" + name, 16 << 20).decode("ascii", "replace")))
                    except OSError:
                        pass
            mine = []
            if tables[space]:
                for handle in os.listdir(root + "/fd"):
                    target = link(root + "/fd/" + handle)
                    if target.startswith("socket:[") and target[8:-1] in tables[space]:
                        mine.append(tables[space][target[8:-1]])
        except (OSError, IndexError, ValueError):
            continue  # Ended meanwhile.
        processes[pid] = {"ppid": int(status[1]), "start": status[19].decode(), "terminal": status[4] != b"0", "space": space, "exe": exe, "args": args, "cwd": link(root + "/cwd"), "base_url": url.decode("utf-8", "replace")}
        links[pid] = mine
    return processes, links


class Memory:
    """What the last look found out of a program, kept while what it was read
    from is unchanged: old as it was handed in, new for the next look."""

    def __init__(self, old):
        self.old, self.new = old if isinstance(old, dict) else {}, {}

    def key(self, pid, process, what):
        return hashlib.sha256(f"{pid}:{process['start']}:{what}".encode()).hexdigest()[:16]

    def of(self, key, paths, compute):
        states = []
        for path in paths:
            try:
                state = os.stat(path)
                states.append((path, state.st_dev, state.st_ino, state.st_size, state.st_mtime_ns))
            except OSError:
                states.append((path,))
        mark = hashlib.sha256(repr(states).encode("utf-8", "replace")).hexdigest()[:16]
        kept = self.old.get(key)
        self.new[key] = kept if isinstance(kept, list) and len(kept) == 2 and kept[0] == mark else [mark, compute()]
        return self.new[key][1]


def source_of(root, process):
    """Where a program, or the script an interpreter runs, can be read."""
    path = program(process)
    return root + "/exe" if path == process["exe"].removesuffix(" (deleted)") else root + "/root" + path


def fingerprint(source):
    """The SHA-256 of a file; none of one over 512 MB."""
    digest, left = hashlib.sha256(), 512 << 20
    try:
        with open(source, "rb") as stream:
            while left > 0 and (block := stream.read(1 << 20)):
                digest.update(block)
                left -= len(block)
    except OSError:
        return ""
    return digest.hexdigest() if left > 0 else ""


def in_homes(homes):
    """Claude credentials other programs keep, and settings that send Claude
    Code elsewhere. Only the kind of a credential is looked at."""
    found = {"credentials": [], "base_urls": []}
    for home in homes:
        if glob.glob(glob.escape(home) + "/.cli-proxy-api/claude-*.json"):
            found["credentials"].append("CLIProxyAPI")
        try:
            grant = json.loads(read(home + "/.local/share/opencode/auth.json")).get("anthropic")
            if isinstance(grant, dict) and grant.get("type") == "oauth":
                found["credentials"].append("opencode")
        except (OSError, ValueError, AttributeError):
            pass
        settings = [home + "/.claude/settings.json"]
        for data in ("workbench", "cage"):
            settings += glob.glob(glob.escape(home) + "/.local/share/" + data + "/claude-accounts/*/config/settings.json")
        for path in settings:
            try:
                env = json.loads(read(path)).get("env")
                if isinstance(env, dict) and env.get("ANTHROPIC_BASE_URL"):
                    found["base_urls"].append(env["ANTHROPIC_BASE_URL"])
            except (OSError, ValueError, AttributeError):
                pass
    return found


def serving(processes, links, servers, memory, proc="/proc"):
    """Which of the servers answer as such an API. Each is asked for what
    models it has until it answers so, three times at most: it may only be
    starting."""
    here, apis, asked = link(proc + "/self/ns/net"), set(), 0
    for pid in sorted(servers):
        process = processes[pid]
        if SILENT.fullmatch(posixpath.basename(process["exe"])):
            continue
        for port in sorted({entry[1] for entry in links.get(pid, ()) if entry[0] == "listen"})[:4]:
            key = memory.key(pid, process, port)
            answer = memory.old.get(key, 0)  # True, or how often it was asked in vain.
            if answer is not True and answer < 3 and asked < 10:
                asked += 1
                yes = ask_in(proc + f"/{pid}/ns/net", port) if process["space"] != here else ask(port)
                answer = True if yes else answer + 1
            memory.new[key] = answer
            if answer is True:
                apis.add(pid)
    return apis


def ask_in(space, port):
    """ask() in a container's own network."""
    if not hasattr(os, "setns"):
        return False
    try:
        own = os.open("/proc/self/ns/net", os.O_RDONLY)
        try:
            other = os.open(space, os.O_RDONLY)
            try:
                os.setns(other, 0x40000000)
            finally:
                os.close(other)
            try:
                return ask(port)
            finally:
                os.setns(own, 0x40000000)
        finally:
            os.close(own)
    except OSError:
        return False


def histories(home):
    """The history of each Chromium here: the environment's browser, an
    account's own, and one the user installed."""
    for folder in ("/profile", "/.config/chromium", "/.config/google-chrome", "/.local/share/desktop-profiles/*/.config/chromium", "/.local/share/desktop-profiles/*/*/.config/chromium"):
        yield from glob.glob(glob.escape(home) + folder + "/*/History")


def keepers(processes, links, memory, proc="/proc"):
    """The programs with a port that keep a subscription's token: one that
    rests is not at Claude's, and only this tells it from any other server."""
    found = {}
    listening = [pid for pid in sorted(suspects(processes, links)) if any(entry[0] == "listen" for entry in links.get(pid, ()))]
    for pid in listening[:40]:
        name = posixpath.basename(processes[pid]["exe"])
        if name not in ONCE and not SILENT.fullmatch(name) and not EDITORS.search(processes[pid]["exe"]):
            paths = files_of(f"{proc}/{pid}", processes[pid])
            if memory.of(memory.key(pid, processes[pid], "keeper"), paths, lambda: credential(paths, budget=4 << 20, largest=4 << 20)) == "subscription_token":
                found[pid] = "subscription_token"
    return found


def main():
    if hasattr(signal, "alarm"):
        signal.alarm(40)  # A server that never ends its answer.
    request = json.load(sys.stdin)
    since, memory = request["since"], Memory(request.get("memory"))
    now = time.time()
    processes, links = look()
    holds = keepers(processes, links, memory)
    near = relations(processes, links, holds)
    apis = serving(processes, links, {server for _, server in near.values() if server}, memory)
    files = {}
    for pid in sorted({one for pid, (_, server) in near.items() for one in (pid, server) if one})[:10]:
        root, process = f"/proc/{pid}", processes[pid]
        if pid not in holds:
            try:
                environment = read(root + "/environ")
            except OSError:
                environment = b""
            paths = files_of(root, process)
            holds[pid] = memory.of(memory.key(pid, process, "credential"), paths, lambda: credential(paths, environment))
        source = source_of(root, process)
        files[pid] = memory.of(memory.key(pid, process, "program"), [source], lambda: fingerprint(source))
    homes = ["/root", *sorted(glob.glob("/home/*"))]
    found = judge(processes, links, in_homes(homes), apis, holds, files)[:20]
    signed_in = []
    for home in homes:
        for pattern in ("/.claude/.credentials.json", "/.local/share/*/claude-accounts/*/config/.credentials.json"):
            for path in glob.glob(glob.escape(home) + pattern):
                try:
                    signed_in.append(os.stat(path).st_mtime)
                except OSError:
                    pass
    granted = set()
    for home in homes:
        for history in histories(home):
            try:
                if since > 0 and os.stat(history).st_mtime > since:
                    granted.update(grants(history, since, now, signed_in))
            except (OSError, sqlite3.Error, ValueError):
                continue
    print(json.dumps({"version": 1, "now": now, "memory": memory.new, "found": found, "grants": sorted(granted)[-20:]}, separators=(",", ":")))


if __name__ == "__main__":
    try:
        main()
    except Exception:
        # Never a path, a command line or an exception.
        print('{"error":"programs_unavailable"}')
        sys.exit(1)
