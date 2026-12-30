import hashlib
import http.server
import importlib.util
import json
from pathlib import Path
import sqlite3
import tempfile
import threading
import unittest

spec = importlib.util.spec_from_file_location("unofficial", Path(__file__).with_name("claude_unofficial.py"))
unofficial = importlib.util.module_from_spec(spec)
spec.loader.exec_module(unofficial)

LISTEN, PUBLIC, CLAUDE = ("listen", 8317, False), ("listen", 8080, True), ("claude",)
CODE = "/home/u/.local/lib/node_modules/@anthropic-ai/claude-code/bin/claude"


def process(exe, *args, ppid=1, cwd="/home/u", base_url="", terminal=False):
    return {"ppid": ppid, "exe": exe, "args": [exe, *args], "cwd": cwd, "base_url": base_url, "terminal": terminal}


def judge(processes, links=None, apis=(), holds=(), **homes):
    return {(e["role"], e["tool"]): e for e in unofficial.judge(processes, links or {}, homes, apis, holds)}


def visited(path, *visits):
    base = sqlite3.connect(path)
    base.executescript("CREATE TABLE urls (id INTEGER PRIMARY KEY, url TEXT); CREATE TABLE visits (id INTEGER PRIMARY KEY, url INTEGER, visit_time INTEGER);")
    for number, (at, url) in enumerate(visits, 1):
        base.execute("INSERT INTO urls VALUES (?,?)", (number, url))
        base.execute("INSERT INTO visits VALUES (?,?,?)", (number, number, int((at + unofficial.CHROME_EPOCH) * 1000000)))
    base.commit()
    base.close()


TOKEN, KEY = {5: "subscription_token"}, {5: "api_key"}


class UnofficialTests(unittest.TestCase):
    def test_a_known_name_is_a_label_and_no_proof(self):
        for exe, args, name in (
            ("/opt/sub2api/sub2api", (), "sub2api"),
            ("/app/my-sub2api-plus", (), "sub2api"),
            ("/home/u/CLIProxyAPI_6.1.8_linux_amd64/cli-proxy-api", (), "CLIProxyAPI"),
            ("/home/u/bin/cli-proxy-api-plus", (), "CLIProxyAPI"),
            ("/usr/bin/node", ("--max-old-space-size=4096", "/srv/claude-relay-service/src/app.js"), "claude-relay-service"),
            ("/usr/bin/python3.13", ("server.py",), "claude-code-proxy"),
            ("/usr/bin/node", ("/usr/local/lib/node_modules/claude-relay/cli.js",), "claude-code-relay"),
            ("/home/u/clewdr", (), "clewdr"),
        ):
            running = {5: process(exe, *args, cwd="/srv/claude-code-proxy")}
            # A server in a folder called so, or one never used: nothing yet.
            self.assertEqual(judge(running, {5: [PUBLIC]}), {}, exe)
            self.assertEqual(judge(running, {5: [PUBLIC]}, holds=KEY), {}, exe)
            entry = judge(running, {5: [PUBLIC, CLAUDE]})[("proxy", name)]
            self.assertEqual((entry["sure"], entry["port"], entry["open"], entry["evidence"]), (False, 8080, True, ["connected", "listening", "name"]))
            self.assertTrue(judge(running, {5: [PUBLIC, CLAUDE]}, apis={5})[("proxy", name)]["sure"], exe)

    def test_a_name_in_another_programs_arguments_is_not_the_program(self):
        for exe, args in (("/usr/bin/vim", ("/home/u/sub2api.md",)), ("/usr/bin/git", ("clone", "https://github.com/x/sub2api")),
                          ("/usr/bin/grep", ("-r", "cli-proxy-api")), ("/usr/bin/python3", ("-c", "print('sub2api')")), (CODE, ("sub2api",))):
            self.assertEqual(judge({5: process(exe, *args)}, {5: [CLAUDE, PUBLIC] if exe == CODE else [PUBLIC]}), {}, exe)

    def test_a_renamed_proxy_by_what_it_does(self):
        renamed = {5: process("/home/u/bin/helper")}
        both = {5: [CLAUDE, LISTEN]}
        self.assertEqual(judge(renamed, both), {("proxy", "helper"): {"role": "proxy", "tool": "helper", "sure": False, "evidence": ["connected", "listening"], "port": 8317, "open": False}})
        for more, evidence in (({"holds": TOKEN}, ["connected", "listening", "subscription_token"]), ({"apis": {5}}, ["connected", "listening", "serves_api"])):
            entry = judge(renamed, both, **more)[("proxy", "helper")]
            self.assertEqual((entry["sure"], entry["evidence"]), (True, evidence))
        # A gateway for an API key serves the same, and is no more than a suspicion.
        self.assertFalse(judge(renamed, both, apis={5}, holds=KEY)[("proxy", "helper")]["sure"])
        # So is someone's own program; one with a subscription's token is not.
        self.assertFalse(judge({5: process("/usr/bin/python3", "bot.py")}, {5: [CLAUDE]}, holds=KEY)[("client", "python3")]["sure"])
        self.assertTrue(judge({5: process("/usr/bin/python3", "bot.py")}, {5: [CLAUDE]}, holds=TOKEN)[("client", "python3")]["sure"])
        # The port is the parent's, the connection a worker's.
        workers = {5: process("/usr/bin/node", "/x/a.js"), 6: process("/usr/bin/node", "/x/a.js", ppid=5)}
        entry = judge(workers, {5: [PUBLIC], 6: [CLAUDE]}, apis={5})[("proxy", "node")]
        self.assertEqual((entry["sure"], entry["port"]), (True, 8080))

    def test_a_proxy_at_rest_is_known_by_its_token_and_its_answer(self):
        resting = {5: process("/home/u/bin/helper")}
        entry = judge(resting, {5: [LISTEN]}, holds=TOKEN, apis={5})[("proxy", "helper")]
        self.assertEqual((entry["sure"], entry["evidence"]), (True, ["listening", "serves_api", "subscription_token"]))
        # A server in a project whose settings have such a token, and no more.
        self.assertEqual(judge(resting, {5: [LISTEN]}, holds=TOKEN), {})
        # One without a token is not even asked.
        self.assertEqual(unofficial.relations(resting, {5: [LISTEN]}, KEY), {})
        with tempfile.TemporaryDirectory() as proc:
            for pid in ("5", "6", "7"):
                folder = Path(proc, pid, "root", "srv", "tool")
                folder.mkdir(parents=True)
                Path(folder, "auth.json").write_bytes(b"sk-ant-oat01-" + b"A" * 80 if pid != "6" else b"{}")
            servers = {pid: process(exe, cwd="/srv/tool") for pid, exe in ((5, "/srv/tool/x"), (6, "/srv/tool/y"), (7, "/usr/lib/postgresql/17/bin/postgres"), (8, "/srv/tool/z"))}
            self.assertEqual(unofficial.keepers({pid: {**one, "start": "1"} for pid, one in servers.items()}, {5: [LISTEN], 6: [LISTEN], 7: [LISTEN], 8: []}, unofficial.Memory(None), proc), TOKEN)

    def test_two_programs_do_not_prove_each_other(self):
        two = {5: process("/usr/bin/node", "/x/a.js"), 6: process("/usr/bin/node", "/y/b.js")}
        entry = judge(two, {5: [CLAUDE, LISTEN], 6: [CLAUDE, PUBLIC]}, holds=KEY, apis={5})[("proxy", "node")]
        self.assertFalse(entry["sure"])

    def test_claudes_own_programs_the_browser_and_cage_are_not_told(self):
        own = [process(CODE), process("/usr/bin/node", "/home/u/.local/lib/node_modules/@anthropic-ai/claude-code/cli.js"),
               process("/home/u/.local/share/claude/versions/2.4.1"), process("/home/u/.claude/downloads/claude-2.4.1-linux-x64"),
               process("/home/u/v/lib/python3.13/site-packages/claude_agent_sdk/_bundled/claude"),
               process("/usr/lib/claude-desktop/claude-desktop"), process("/usr/lib/chromium/chromium"), process("/opt/google/chrome/chrome"),
               process("/usr/bin/node", "/usr/local/lib/cage-browser-agent.mjs"), process("/usr/bin/python3", "-I", "/usr/local/libexec/gpu-display"),
               process("/usr/lib/code-server/lib/node"), process("/usr/bin/curl")]
        links = {pid: [CLAUDE, PUBLIC] for pid in range(10, 10 + len(own))}
        self.assertEqual(judge(dict(enumerate(own, 10)), links, apis=set(links)), {})
        # The relay of an account's own network: ports, but its way out is a
        # local socket. And a web server of the user's own.
        for idle in (process("/usr/bin/python3", "-I", "-c", "'Route account traffic'"), process("/usr/bin/node", "vite.js")):
            self.assertEqual(unofficial.relations({5: idle}, {5: [LISTEN, PUBLIC]}), {})

    def test_a_server_that_runs_claude_code(self):
        tree = {5: process("/usr/bin/python3", "wrap.py"), 6: process("/usr/bin/bash", ppid=5), 7: process(CODE, "-p", ppid=6)}
        entry = judge(tree, {5: [PUBLIC], 7: [CLAUDE]})[("proxy", "python3")]
        self.assertEqual((entry["evidence"], entry["sure"]), (["listening", "runs_claude_code"], False))
        self.assertTrue(judge(tree, {5: [PUBLIC], 7: [CLAUDE]}, apis={5})[("proxy", "python3")]["sure"])
        self.assertEqual(judge(tree, {7: [CLAUDE]}), {})
        # For the person in front: an editor, a terminal in one, a session over SSH.
        for parent, terminal in (("/usr/lib/code-server/lib/node", False), ("/usr/share/code/code", False), ("/home/u/idea/jbr/bin/java", False),
                                 ("/home/u/any/editor", True), ("/usr/lib/openssh/sshd-session", False)):
            tree = {5: process(parent), 6: process("/usr/bin/zsh", ppid=5), 7: process(CODE, ppid=6, terminal=terminal)}
            self.assertEqual(judge(tree, {5: [PUBLIC], 7: [CLAUDE]}), {}, parent)

    def test_claude_code_sent_elsewhere(self):
        for url, where in (("http://127.0.0.1:3456", "local"), ("localhost:8080", "local"), ("https://relay.example/v1", "remote"),
                           ("https://api.anthropic.com", ""), ("https://api.anthropic.com.evil.example", "remote"), ("", "")):
            self.assertEqual(unofficial.endpoint(url), where, url)
        found = judge({5: process(CODE, base_url="https://relay.example/v1")})
        self.assertEqual(found[("endpoint", "remote")]["evidence"], ["base_url"])
        self.assertNotIn("relay.example", json.dumps(list(found.values())))

    def test_the_socket_table(self):
        table = "\n".join(("  sl  local_address rem_address   st tx_queue rx_queue tr tm->when retrnsmt   uid  timeout inode",
            "   0: 0100007F:207D 00000000:0000 0A 00000000:00000000 00:00000000 00000000  1000        0 11 1 0 100 0 0 10 0",
            "   1: 00000000:1F90 00000000:0000 0A 00000000:00000000 00:00000000 00000000  1000        0 12 1 0 100 0 0 10 0",
            "   2: 0F05A8C0:D2F0 0A684FA0:01BB 01 00000000:00000000 00:00000000 00000000  1000        0 13 1 0 20 4 30 10 -1",
            "   3: 0F05A8C0:D2F1 08080808:01BB 01 00000000:00000000 00:00000000 00000000  1000        0 14 1 0 20 4 30 10 -1",
            "   4: 0F05A8C0:D2F2 0A684FA0:01BB 06 00000000:00000000 00:00000000 00000000  1000        0 15 1 0 20 4 30 10 -1"))
        self.assertEqual(unofficial.sockets(table), {"11": ("listen", 8317, False), "12": ("listen", 8080, True), "13": ("claude",)})
        six = "head\n   0: 00000000000000000000000001000000:207D 00000000000000000000000000000000:0000 0A 0:0 0:0 0 0 0 21\n" \
              "   1: 0000000000000000FFFF00000F05A8C0:D2F0 0000000000000000FFFF00000A684FA0:01BB 01 0:0 0:0 0 0 0 22\n"
        self.assertEqual(unofficial.sockets(six), {"21": ("listen", 8317, False), "22": ("claude",)})

    def test_the_homes(self):
        with tempfile.TemporaryDirectory() as home:
            for name, text in ((".cli-proxy-api/claude-SECRET@a.com.json", "{}"), (".local/share/opencode/auth.json", '{"anthropic":{"type":"oauth","refresh":"SECRET"}}'),
                               (".claude/settings.json", '{"env":{"ANTHROPIC_BASE_URL":"http://localhost:1"}}')):
                path = Path(home, name)
                path.parent.mkdir(parents=True, exist_ok=True)
                path.write_text(text, encoding="utf-8")
            found = unofficial.in_homes([home, home + "/missing"])
        result = unofficial.judge({}, {}, found)
        self.assertEqual([(e["role"], e["tool"], e["evidence"]) for e in result],
                         [("client", "opencode", ["credentials"]), ("endpoint", "local", ["base_url"]), ("proxy", "CLIProxyAPI", ["credentials"])])
        self.assertEqual([e["sure"] for e in result], [False, True, False])  # Files left there are no use.
        running = unofficial.judge({5: process("/home/u/cli-proxy-api")}, {5: [CLAUDE, LISTEN]}, found)
        self.assertEqual([e["sure"] for e in running if e["tool"] == "CLIProxyAPI"], [True])
        self.assertNotIn("SECRET", json.dumps(result))


    def test_the_build_of_a_program(self):
        told = unofficial.judge({5: process("/tmp/x")}, {5: [CLAUDE]}, {}, files={5: "ab" * 32})
        self.assertEqual(told[0]["record"], "ab" * 32)
        with tempfile.TemporaryDirectory() as root:
            Path(root, "exe").write_bytes(b"program")
            self.assertEqual(unofficial.fingerprint(unofficial.source_of(root, process("/tmp/x"))), hashlib.sha256(b"program").hexdigest())
            self.assertEqual(unofficial.fingerprint(unofficial.source_of(root, process("/usr/bin/node", "/missing.js"))), "")

    def test_what_answers_as_the_api(self):
        speaks = lambda status, answer: unofficial.speaks_api(status, answer if isinstance(answer, str) else json.dumps(answer))
        for status, answer in ((200, {"object": "list", "data": [{"id": "claude-opus-5-6"}]}), (200, {"data": [{"type": "model", "id": "claude-opus-5-6"}], "has_more": False}),
                               (401, {"type": "error", "error": {"type": "authentication_error", "message": "x-api-key header is required"}}),
                               (401, {"error": {"message": "Missing API key"}}), (401, {"code": "API_KEY_REQUIRED", "message": "API key is required"})):
            self.assertTrue(speaks(status, answer), answer)
        for status, answer in ((200, "<html>"), (404, {"error": "Not Found"}), (401, {"error": "Unauthorized"}), (200, {"data": []}), (200, {"data": [1]}), (200, []), (500, {"error": "api key"})):
            self.assertFalse(speaks(status, answer), (status, answer))

    def test_a_program_that_answered_is_not_asked_again(self):
        asked = []

        class Handler(http.server.BaseHTTPRequestHandler):
            def do_GET(self):
                asked.append((self.path, self.headers.get("Authorization")))
                body = b'{"object":"list","data":[{"id":"claude-sonnet-5-6"}]}'
                self.send_response(200)
                self.send_header("Content-Length", str(len(body)))
                self.end_headers()
                self.wfile.write(body)

            def log_message(self, *args):
                pass

        server = http.server.HTTPServer(("127.0.0.1", 0), Handler)
        threading.Thread(target=server.serve_forever, daemon=True).start()
        self.addCleanup(server.server_close)
        self.addCleanup(server.shutdown)
        port = server.server_address[1]
        processes = {5: {**process("/tmp/x"), "start": "77", "space": ""}, 6: {**process("/usr/lib/postgresql/17/bin/postgres"), "start": "78", "space": ""}, 7: {**process("/tmp/y"), "start": "79", "space": ""}}
        links = {pid: [("listen", port, False)] for pid in processes}
        memory = unofficial.Memory(None)
        self.assertEqual((unofficial.serving(processes, links, {5, 6}, memory, "/missing"), asked), ({5}, [("/v1/models", None)]))
        memory = unofficial.Memory(json.loads(json.dumps(memory.new)))
        self.assertEqual((unofficial.serving(processes, links, {5, 6}, memory, "/missing"), len(asked)), ({5}, 1))

    def test_a_server_that_is_only_starting_is_asked_again(self):
        answers, own = [False, False, False, True], unofficial.ask
        unofficial.ask = lambda port: answers.pop(0)
        self.addCleanup(setattr, unofficial, "ask", own)
        processes, links = {5: {**process("/tmp/x"), "start": "1", "space": ""}}, {5: [LISTEN]}
        old, found = None, []
        for _ in range(5):
            memory = unofficial.Memory(old)
            found.append(unofficial.serving(processes, links, {5}, memory, "/missing"))
            old = memory.new
        self.assertEqual((found, answers), ([set()] * 5, [True]))
        answers[:] = [False, True]
        self.assertEqual([unofficial.serving(processes, links, {5}, memory, "/missing") for memory in (unofficial.Memory(None), unofficial.Memory(dict.fromkeys(old, 1)))], [set(), {5}])

    def test_what_did_not_change_is_not_read_again(self):
        with tempfile.TemporaryDirectory() as folder:
            path, runs = Path(folder, "a.json"), []
            path.write_text("1", encoding="utf-8")
            old = None
            for text in (None, None, "22", None):
                if text:
                    path.write_text(text, encoding="utf-8")
                memory = unofficial.Memory(old)
                value = memory.of("k", [str(path)], lambda: runs.append(1) or path.read_text(encoding="utf-8"))
                old = json.loads(json.dumps(memory.new))
        self.assertEqual((len(runs), value), (2, "22"))

    def test_a_subscriptions_token_is_told_from_an_api_key(self):
        token, key = b"sk-ant-ort01-" + b"B" * 90, b"sk-ant-api03-" + b"A" * 90
        with tempfile.TemporaryDirectory() as folder:
            def file(name, data):
                path = Path(folder, name)
                path.write_bytes(data)
                return str(path)
            own, grant = file("a.env", b"ANTHROPIC_API_KEY=" + key), file("b.db", b"\0" * ((1 << 20) - 10) + token)
            self.assertEqual(unofficial.credential([folder, folder + "/missing"]), "")
            self.assertEqual(unofficial.credential([own, folder]), "api_key")
            self.assertEqual(unofficial.credential([own, grant]), "subscription_token")
            self.assertEqual(unofficial.credential([grant], budget=1000), "")
        # What a shell hands to all it starts says nothing of the program.
        self.assertEqual(unofficial.credential([], b"A=1\0CLAUDE_CODE_OAUTH_TOKEN=" + token + b"\0ANTHROPIC_AUTH_TOKEN=" + token), "")
        self.assertEqual(unofficial.credential([], b"CLAUDE_REFRESH=" + token), "subscription_token")

    def test_the_folder_of_a_program_not_a_home(self):
        with tempfile.TemporaryDirectory() as root:
            for name in ("fd/", "root/home/u/notes.json", "root/home/u/p/config.yaml", "root/home/u/p/.env.local", "root/home/u/p/auths/a.json", "root/home/u/p/a/b/deep.json", "root/home/u/p/main.py"):
                path = Path(root, name)
                (path if name.endswith("/") else path.parent).mkdir(parents=True, exist_ok=True)
                if not name.endswith("/"):
                    path.write_text("x", encoding="utf-8")
            files = lambda **where: sorted(Path(path).name for path in unofficial.files_of(root, process("/usr/bin/python3", "main.py", **where)))
            self.assertEqual(files(cwd="/home/u/p"), [".env.local", "a.json", "config.yaml"])
            self.assertEqual(files(cwd="/home/u"), [])

    def test_the_processes_of_linux(self):
        table = "head\n   0: 0100007F:207D 00000000:0000 0A 0:0 0:0 0 1000 0 11 1\n   1: 0F05A8C0:D2F0 0A684FA0:01BB 01 0:0 0:0 0 1000 0 13 1\n"
        links = {"70/exe": "/tmp/x (deleted)", "70/cwd": "/srv/a", "70/ns/net": "net:[1]", "70/fd/3": "socket:[11]", "70/fd/4": "socket:[13]", "70/fd/5": "/srv/a/x.db",
                 "71/exe": CODE, "71/cwd": "/srv/a", "71/ns/net": "net:[1]"}
        with tempfile.TemporaryDirectory() as proc:
            for pid, terminal in (("70", "0"), ("71", "34816")):
                for folder in ("fd", "net"):
                    Path(proc, pid, folder).mkdir(parents=True)
                Path(proc, pid, "stat").write_text(pid + " (a) b) S 1 2 3 " + terminal + " " + " ".join(str(n) for n in range(8, 60)), encoding="ascii")
                Path(proc, pid, "cmdline").write_bytes(b"x\0--port\0" + b"8317\0")
                Path(proc, pid, "environ").write_bytes(b"A=1\0ANTHROPIC_BASE_URL=http://localhost:1\0")
                Path(proc, pid, "net", "tcp").write_text(table, encoding="ascii")
            for handle in "345":
                Path(proc, "70", "fd", handle).write_text("", encoding="ascii")
            Path(proc, "self").mkdir()
            Path(proc, "72").mkdir()  # A kernel thread.
            own, unofficial.link = unofficial.link, lambda path: links.get(path[len(proc) + 1:], "")
            try:
                processes, found = unofficial.look(proc)
            finally:
                unofficial.link = own
        self.assertEqual(sorted(processes), [70, 71])
        # In the order the folder of open files lists them, which differs.
        self.assertEqual({pid: set(links) for pid, links in found.items()}, {70: {("listen", 8317, False), ("claude",)}, 71: set()})
        first, second = processes[70], processes[71]
        self.assertEqual((first["ppid"], first["start"], first["terminal"], first["base_url"], first["args"][:2]), (1, "22", False, "", ["x", "--port"]))
        self.assertEqual((second["terminal"], second["base_url"]), (True, "http://localhost:1"))
        self.assertEqual(set(judge(processes, found)), {("proxy", "x"), ("endpoint", "local")})

    def test_a_grant_no_claude_code_here_was_signed_in_by(self):
        now = 1_800_000_000
        ask, code = "https://claude.ai/oauth/authorize?client_id=SECRET&code_challenge=x", "https://platform.claude.com/oauth/code/callback?code=SECRET&state=y"
        with tempfile.TemporaryDirectory() as folder:
            path = str(Path(folder, "History #1"))
            visited(path, (now - 9000, ask), (now - 8990, code), (now - 3000, ask), (now - 2990, "https://claude.ai/login"), (now - 2980, code),
                    (now - 2000, code), (now - 1800, ask), (now - 1790, "http://localhost:54545/callback?code=SECRET&state=z"), (now - 1000, ask), (now - 60, ask), (now - 50, code))
            look = lambda since=now - 5000, signed_in=(): unofficial.grants(path, since, now, list(signed_in))
            self.assertEqual(look(), [now - 2980, now - 1790])
            self.assertEqual(look(since=now - 2500), [now - 1790])
            # Claude Code was signed in by the later one; its renewals count too.
            self.assertEqual(look(signed_in=[now - 1780]), [])
            self.assertEqual(look(signed_in=[now - 2970]), [now - 1790])


if __name__ == "__main__":
    unittest.main()
