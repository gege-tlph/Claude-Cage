"""Every account, cookie and grant here is made up."""
import base64
import contextlib
import errno
import glob
import hashlib
import io
import json
import os
from pathlib import Path
import shutil
import sqlite3
import sys
import tempfile
import time
import types
import unittest
from unittest import mock

import account_wipe
import login_transfer as MOD

ACCOUNT, OTHER = "a" * 24, "b" * 24
KEY = b"RmFrZUtleUZha2VLZXk9PQ=="  # what a keyring holds, itself base64
NOW = int(time.time())
MONTH = NOW + 30 * 86400
EPOCH = 11644473600
NAMES = list(MOD.COOKIE_COLUMNS)
# In everything a test puts into a package, so that one search finds a leak.
TOKEN = "fake-secret"

# Stands in for the plugin's program: the same requests, the same places.
PLUGIN = b"""import base64,json,sys
from pathlib import Path
request=json.load(sys.stdin)
home=Path.home()
def place(account):
    return home/'.local/share/workbench/claude-accounts'/account/'config/.credentials.json'
if request.get('operation')=='secrets':
    reply={'secrets':json.loads((home/'keyring.json').read_text())}
elif request.get('operation')=='snapshot':
    assert set(request)=={'operation','code'}
    default=request['code']=='default'
    path=home/'.claude/.credentials.json' if default else place(request['code'])
    files={}
    if path.exists():
        files['.claude/.credentials.json']={'claudeAiOauth':json.loads(path.read_bytes()).get('claudeAiOauth')}
        path=(home if default else path.parent)/'.claude.json'
        if path.exists():
            data=json.loads(path.read_bytes())
            files['.claude/.claude.json']={key:data[key] for key in ('oauthAccount','hasCompletedOnboarding') if key in data}
    reply={'vmDesktopExtras':{'files':{name:base64.b64encode(json.dumps(value).encode()).decode() for name,value in files.items()}}} if files else {}
else:
    assert set(request)=={'account','cookies','code_auth','code_account'} and request['cookies']==[]
    path=place(request['code_account'])
    path.parent.mkdir(parents=True,exist_ok=True)
    note=path.parent.parent/'.authorization-imported.json'
    content=json.dumps(request['code_auth']['credentials'],ensure_ascii=False,sort_keys=True)
    state='restored' if note.exists() or not path.exists() or path.read_text()==content else 'failed'
    if state=='restored' and not note.exists():
        path.write_text(content)
        note.write_text('{}')
    reply={'cookie_count':0,'code':state,'desktop':'missing'}
print(json.dumps(reply))
"""


def b64(content):
    return base64.b64encode(content).decode()


def encrypt(text, password=KEY, tag=b"v11", host=None):
    digest = hashlib.sha256(host.encode()).digest() if host else b""
    return tag + MOD.aes(password, digest + text.encode(), True)


def cookie(host, name="session", value=TOKEN, **changed):
    """One row of Chromium's store, encrypted unless value is given as such."""
    row = dict(zip(NAMES, ((NOW - 50 + EPOCH) * 10**6 + 1, host, "", name, "", b"", "/", (MONTH + EPOCH) * 10**6 + 2, 1, 1,
                           (NOW - 40 + EPOCH) * 10**6 + 3, 1, 1, 1, 0, 2, 443, (NOW - 45 + EPOCH) * 10**6 + 4, 1, 0)))
    row["encrypted_value"] = encrypt(value, host=host if isinstance(host, str) else None)
    row.update(changed)
    return row


def database(statements=(), rows=(), table="cookies", version=0):
    """A database as the bytes a package has it in."""
    with contextlib.closing(sqlite3.connect(":memory:")) as db:
        for statement in statements:
            db.execute(statement)
        for row in rows:
            db.execute(f"INSERT INTO {table}({','.join(row)}) VALUES({','.join('?' * len(row))})", list(row.values()))
        db.execute(f"PRAGMA user_version={version}")
        db.commit()
        return db.serialize()


def chromium(*rows, version=24, drop=()):
    columns = ",".join(name for name in NAMES if name not in drop)
    return database(["CREATE TABLE meta(key,value)", f"INSERT INTO meta VALUES('version','{version}')", f"CREATE TABLE cookies({columns})"],
                    [{key: value for key, value in row.items() if key not in drop} for row in rows])


FIREFOX = ("originAttributes", "name", "value", "host", "path", "expiry", "lastAccessed", "creationTime", "isSecure", "isHttpOnly",
           "sameSite", "schemeMap", "isPartitionedAttributeSet", "updateTime")


def fox(host, name="session", value=TOKEN, unit=1000, **changed):
    row = dict(zip(FIREFOX, ("", name, value, host, "/", MONTH * unit, (NOW - 40) * 10**6 + 3, (NOW - 50) * 10**6 + 1, 1, 1, 0, 2, 0,
                             (NOW - 45) * 10**6 + 4)))
    row.update(changed)
    return row


def firefox(*rows, version=17, extra=()):
    names = [*(rows[0] if rows else FIREFOX), *extra]
    return database([f"CREATE TABLE moz_cookies({','.join(names)})"], rows, "moz_cookies", version)


def written(row, **changed):
    """The row as it is stored: in clear text."""
    row = dict(row, value=TOKEN, encrypted_value=b"")
    row.update(changed)
    return tuple(row[name] for name in NAMES)


STORAGE = {"CURRENT": b"MANIFEST-000001\n", "MANIFEST-000001": b"index", "000003.log": TOKEN.encode(), "000005.ldb": b"table"}


def storage(prefix="Default/Local Storage/leveldb/"):
    return {prefix + name: content for name, content in STORAGE.items()}


def secret(application="chromium", password=KEY):
    return {"label": application, "attributes": {"application": application}, "secretBase64": b64(password), "contentType": "text/plain"}


def state(files, engine="chrome", secrets=(secret("chrome"),)):
    return {"engine": engine, "files": {name: b64(content) for name, content in files.items()}, "secrets": list(secrets)}


def grant(value, password=KEY, tag=b"v11"):
    return b64(encrypt(json.dumps(value), password, tag))


GRANTS = {"acct:1|2": {"token": TOKEN, "refreshToken": TOKEN}}


def desktop(config=None, rows=(), cookies=(), names=(), secrets=(secret("Claude"),)):
    files = {name: b64(b"") for name in names}
    if config is not None:
        files["config.json"] = b64(json.dumps(config).encode())
    if rows:
        files["Cookies"] = b64(chromium(*rows))
    return {"cookies": list(cookies), "secrets": list(secrets), "files": files}


class Transfer(unittest.TestCase):
    def setUp(self):
        self.temp = tempfile.TemporaryDirectory()
        self.addCleanup(self.temp.cleanup)
        self.home = Path(self.temp.name) / "home"
        self.home.mkdir()
        self.base = self.home / ".local/share/desktop-profiles" / ACCOUNT
        self.profile = self.base / "home/.config/chromium"
        self.data = self.base / "data"
        self.open_windows = set()
        self.locks = types.SimpleNamespace(LOCK_EX=2, LOCK_NB=4, flock=lambda *_: None)
        patches = [
            mock.patch.dict(os.environ, {"HOME": str(self.home), "USERPROFILE": str(self.home)}),
            mock.patch.object(MOD, "window_open", self.open_windows.__contains__),
            mock.patch.dict(sys.modules, {"fcntl": self.locks}),
        ]
        if os.name == "nt":
            library = glob.glob(os.path.join(sys.base_prefix, "DLLs", "libcrypto-3*.dll"))
            patches += [mock.patch.object(MOD, "LIBCRYPTO", library), mock.patch.object(MOD, "sync_folder", lambda _: None),
                        mock.patch.object(MOD.os, "O_NOFOLLOW", 0, create=True), mock.patch.object(MOD.os, "O_CLOEXEC", 0, create=True)]
        for patch in patches:
            patch.start()
            self.addCleanup(patch.stop)
        self.addCleanup(os.umask, os.umask(0o077))  # As main() has it.
        try:
            MOD.libcrypto()
        except MOD.Refused:
            self.skipTest("no libcrypto here")

    def send(self, request, program=PLUGIN):
        """One request the way cage run sends it. Its record never has a secret."""
        content = program + (request if isinstance(request, bytes) else json.dumps(request).encode())
        reply, result = MOD.transfer(len(program), io.BytesIO(content), self.home)
        self.assertNotIn(TOKEN, json.dumps(result))
        self.assertFalse((self.base / MOD.STAGING).exists())
        return reply, result

    def put(self, **request):
        return self.send({"account": ACCOUNT, "cookies": [], **request})

    def rows(self, path=None):
        with contextlib.closing(sqlite3.connect((path or self.profile / "Default/Cookies").as_uri() + "?mode=ro", uri=True)) as db:
            return db.execute("SELECT * FROM cookies ORDER BY host_key,name").fetchall()

    def values(self, path=None):
        return {(row[1], row[3]): row[4] for row in self.rows(path)}

    def excluded(self, result):
        return {entry["kind"]: entry["count"] for entry in result["excluded"]}

    def refused(self, outcome, code, item="browser"):
        """The failure is named, and nothing took the place of anything."""
        reply, result = outcome
        self.assertEqual((result["result"], result["code"]), ("failed", code), result)
        if item:
            self.assertEqual((result[item], result["failures"][item]), ("failed", code))
        self.assertFalse(self.profile.exists())
        self.assertFalse(self.data.exists())
        return reply, result

    def tree(self):
        """What an account has, without the times that depend on the run."""
        found = {}
        for path in sorted(self.home.rglob("*")):
            if path.is_file() and path.name != "launch.lock":
                name = path.relative_to(self.home).as_posix()
                found[name] = self.rows(path) if path.name == "Cookies" else path.read_bytes()
        return found


class Encryption(Transfer):
    # From OpenSSL, not from this program: the keys are Chromium's constants.
    PLAIN = hashlib.sha256(b".example.com").digest() + b"fake-value-1"
    KNOWN = {
        (b"v10", b"peanuts"): "1bb654833fa6f8a731528db92d657dc37c87544a81ba7875d0681273543b4e4ffb315bd50a34faad718d52eb273d4e72",
        (b"v11", KEY): "55b5b4a9a77e4e18e5d591ad7d0827bcd7b9bb84dbe3b4c0665e84d3bad9976034a553e85a0c0364038b68d848436269",
        (b"v11", b""): "5b86ba096e3e6774e3c68961918ae038147dc3a77a254f1491e75099e6fa6721c6f4417441148328c748da5d5d4b062e",
    }

    def test_values_of_all_three_keys_are_read(self):
        for (tag, password), content in self.KNOWN.items():
            content = bytes.fromhex(content)
            self.assertEqual(MOD.aes(password, self.PLAIN, True), content)
            self.assertIn(self.PLAIN, list(MOD.plaintexts(tag + content, [KEY])))
        self.assertEqual(MOD.aes_key(b"peanuts").hex(), "fd621fe5a2b402539dfa147ca9272778")
        for content in (b"", b"v11", b"v11short", b"v12" + bytes(16), b"clear text"):
            self.assertEqual(list(MOD.plaintexts(content, [KEY])), [])

    def test_a_store_with_values_of_every_key(self):
        rows = [
            cookie("one.example"), cookie("two.example", encrypted_value=encrypt(TOKEN, b"peanuts", b"v10", "two.example")),
            cookie("three.example", encrypted_value=encrypt(TOKEN, b"", b"v11", "three.example")),
            cookie("four.example", value=TOKEN, encrypted_value=b""),
        ]
        rows[3]["value"] = TOKEN
        reply, result = self.put(browser_state=state({"Default/Cookies": chromium(*rows)}, secrets=[secret("other", b"another"), secret("chrome")]))
        self.assertEqual((result["browser"], result["cookies"], result["excluded"]), ("restored", 4, []))
        self.assertEqual(reply["cookie_count"], 0)
        self.assertEqual(set(self.values().values()), {TOKEN})


class Browser(Transfer):
    def test_a_chrome_package_column_by_column(self):
        site = "https://top.example"
        rows = [
            cookie(".claude.ai", "sessionKey"),
            cookie("embedded.example", "part", top_frame_site_key=site, has_cross_site_ancestor=1, samesite=0),
            cookie("plain.example", "lax", is_secure=0, is_httponly=0, samesite=1, priority=2, source_scheme=1, source_port=8080, source_type=2),
            cookie("strict.example", "strict", samesite=2, source_scheme=0, source_port=-1, source_type=0, last_update_utc=0, last_access_utc=0),
            cookie("unset.example", "unset", samesite=-1, priority=0, source_scheme=1),
        ]
        gone = [cookie("temporary.example", is_persistent=0, has_expires=0, expires_utc=0), cookie("late.example", expires_utc=(NOW - 1 + EPOCH) * 10**6)]
        files = {"Default/Cookies": chromium(*rows, *gone), "Local State": b"{}", "Default/Local Storage/leveldb/LOG": b"x", **storage()}
        files.update({f"Default/IndexedDB/{name}/1": b"x" for name in (
            "https_a.example_0.indexeddb.leveldb", "https_a.example_0.indexeddb.blob", "https_b.example_0.indexeddb.leveldb")})
        files["Default/WebStorage/7/IndexedDB/indexeddb.leveldb/CURRENT"] = b"x"
        reply, result = self.put(browser_state=state(files))
        self.assertEqual(reply, {"cookie_count": 0, "code": "missing", "desktop": "missing"})
        self.assertEqual((result["result"], result["op"], result["account"], result["browser"], result["cookies"], result["storage"]),
                         ("ok", "restore", ACCOUNT, "restored", 5, True))
        self.assertEqual(self.excluded(result), {"session_cookies": 1, "indexeddb": 3})
        # A secure cookie of no known scheme is https's, as Chromium has it.
        self.assertEqual(self.rows(), [written(rows[0]), written(rows[1]), written(rows[2]), written(rows[3], source_scheme=2), written(rows[4])])
        self.assertEqual({path.name: path.read_bytes() for path in (self.profile / "Default/Local Storage/leveldb").iterdir()}, STORAGE)
        self.assertEqual({path.name for path in self.profile.iterdir()}, {"Default", MOD.MARKER})
        self.assertEqual({path.name for path in (self.profile / "Default").iterdir()}, {"Cookies", "Local Storage"})
        if os.name != "nt":
            self.assertEqual({path.stat().st_mode & 0o077 for path in self.base.rglob("*")}, {0})

    def test_the_store_is_the_one_chromium_makes(self):
        self.put(browser_state=state({"Default/Cookies": chromium(cookie("one.example"))}))
        with contextlib.closing(sqlite3.connect((self.profile / "Default/Cookies").as_uri() + "?mode=ro", uri=True)) as db:
            self.assertEqual(dict(db.execute("SELECT * FROM meta")), {"version": "24", "last_compatible_version": "24"})
            columns = [tuple(row[1:4]) for row in db.execute("PRAGMA table_info(cookies)")]
            index = db.execute("SELECT sql FROM sqlite_master WHERE name='cookies_unique_index'").fetchone()[0]
        self.assertEqual(columns, [
            ("creation_utc", "INTEGER", 1), ("host_key", "TEXT", 1), ("top_frame_site_key", "TEXT", 1), ("name", "TEXT", 1), ("value", "TEXT", 1),
            ("encrypted_value", "BLOB", 1), ("path", "TEXT", 1), ("expires_utc", "INTEGER", 1), ("is_secure", "INTEGER", 1),
            ("is_httponly", "INTEGER", 1), ("last_access_utc", "INTEGER", 1), ("has_expires", "INTEGER", 1), ("is_persistent", "INTEGER", 1),
            ("priority", "INTEGER", 1), ("samesite", "INTEGER", 1), ("source_scheme", "INTEGER", 1), ("source_port", "INTEGER", 1),
            ("last_update_utc", "INTEGER", 1), ("source_type", "INTEGER", 1), ("has_cross_site_ancestor", "INTEGER", 1)])
        self.assertEqual(index, "CREATE UNIQUE INDEX cookies_unique_index ON cookies(host_key, top_frame_site_key, has_cross_site_ancestor,"
                                " name, path, source_scheme, source_port)")

    def test_older_chromium_stores(self):
        plain = cookie("one.example", encrypted_value=encrypt(TOKEN))
        inside = cookie("www.top.example", "inner", encrypted_value=encrypt(TOKEN), top_frame_site_key="https://top.example")
        across = cookie("embedded.example", "part", encrypted_value=encrypt(TOKEN), top_frame_site_key="https://top.example")
        _, result = self.put(browser_state=state({"Default/Network/Cookies": chromium(plain, inside, across, version=20, drop=MOD.LATER_COLUMNS)}))
        self.assertEqual(result["cookies"], 3)
        self.assertEqual(self.rows(), [written(across, source_type=0, has_cross_site_ancestor=1), written(plain, source_type=0), written(inside, source_type=0)])

    def test_firefox_packages_in_seconds_and_in_milliseconds(self):
        for account, version, unit in ((ACCOUNT, 17, 1000), (OTHER, 13, 1)):
            with self.subTest(version):
                rows = [
                    fox(".claude.ai", "sessionKey", unit=unit),
                    fox("lax.example", "a", unit=unit, sameSite=1, schemeMap=3),
                    fox("plain.example", "a", unit=unit, isSecure=0, isHttpOnly=0, schemeMap=1, sameSite=0),
                    fox("late.example", unit=unit, expiry=(NOW - 1) * unit),
                ]
                extra = ()
                if version == 13:
                    for row in rows:
                        del row["updateTime"]
                        row["rawSameSite"] = 0
                files = {"cookies.sqlite": firefox(*rows, version=version, extra=extra), "storage.sqlite": b"x", "webappsstore.sqlite": b"x"}
                files.update({f"storage/default/{name}": b"x" for name in (
                    "https+++a.example/ls/data.sqlite", "https+++a.example/idb/1.sqlite", "https+++b.example/ls/data.sqlite", "https+++c.example/.metadata-v2")})
                self.profile = self.home / ".local/share/desktop-profiles" / account / "home/.config/chromium"
                _, result = self.send({"account": account, "cookies": [], "browser_state": state(files, "firefox", ())})
                self.assertEqual((result["browser"], result["cookies"], result["storage"]), ("restored", 3, False))
                self.assertEqual(self.excluded(result), {"firefox_storage": 2})
                stored = [dict(zip(NAMES, row)) for row in self.rows()]
                for row in stored:
                    self.assertEqual(row["expires_utc"], (MONTH + EPOCH) * 10**6)
                    self.assertEqual(row["creation_utc"], (NOW - 50 + EPOCH) * 10**6 + 1)
                    self.assertEqual(row["last_access_utc"], (NOW - 40 + EPOCH) * 10**6 + 3)
                    self.assertEqual(row["last_update_utc"], (NOW - 45 + EPOCH) * 10**6 + 4 if version == 17 else 0)
                    self.assertEqual((row["value"], row["encrypted_value"], row["path"], row["has_expires"], row["is_persistent"], row["priority"],
                                      row["source_port"], row["source_type"], row["top_frame_site_key"], row["has_cross_site_ancestor"]),
                                     (TOKEN, b"", "/", 1, 1, 1, -1, 0, "", 0))
                chosen = ("host_key", "name", "is_secure", "is_httponly", "source_scheme")
                self.assertEqual([tuple(row[key] for key in chosen) for row in stored],
                                 [(".claude.ai", "sessionKey", 1, 1, 2), ("lax.example", "a", 1, 1, 2), ("plain.example", "a", 0, 0, 1)])
                # Version 13 stored a missing SameSite as Lax, with None beside
                # it; None without Secure would be blocked everywhere.
                self.assertEqual([row["samesite"] for row in stored], [0, 1 if version == 17 else -1, -1])

    def test_partitions_and_containers(self):
        rows = [
            fox("embedded.example", "a", originAttributes="^partitionKey=%28https%2Ctop.example%29", isPartitionedAttributeSet=1),
            fox("www.top.example", "b", originAttributes="^partitionKey=(https,top.example)", isPartitionedAttributeSet=1),
            fox("www.top.example", "c", originAttributes="^partitionKey=(https,top.example,8443,f)", isPartitionedAttributeSet=1),
            fox("isolated.example", originAttributes="^partitionKey=%28https%2Ctop.example%29"),
            fox("container.example", originAttributes="^userContextId=2"),
            fox("container.example", "d", originAttributes="^userContextId=2&partitionKey=%28https%2Ctop.example%29", isPartitionedAttributeSet=1),
            fox("first.example", originAttributes="^firstPartyDomain=top.example"),
            fox("odd.example", originAttributes="^partitionKey=%28%29", isPartitionedAttributeSet=1),
        ]
        _, result = self.put(browser_state=state({"cookies.sqlite": firefox(*rows)}, "firefox", ()))
        self.assertEqual(result["cookies"], 3)
        self.assertEqual(self.excluded(result), {"container_cookies": 2, "isolated_cookies": 2, "unreadable_cookies": 1})
        self.assertEqual([(row[3], row[2], row[19]) for row in self.rows()],
                         [("a", "https://top.example", 1), ("b", "https://top.example", 0), ("c", "https://top.example", 1)])

    def test_a_package_with_a_list_of_cookies(self):
        listed = [
            fox(".claude.ai", "sessionKey"), fox("unset.example", sameSite=256),
            fox("embedded.example", "part", originAttributes="^partitionKey=(https,top.example,f)", isPartitionedAttributeSet=1),
            fox("late.example", expiry=(NOW - 1) * 1000),
        ]
        reply, result = self.put(cookies=listed)
        self.assertEqual((reply["cookie_count"], result["cookies"], result["storage"], result["excluded"]), (3, 3, False, []))
        self.assertEqual([(row[1], row[2], row[14], row[7]) for row in self.rows()], [
            (".claude.ai", "", 0, (MONTH + EPOCH) * 10**6), ("embedded.example", "https://top.example", 0, (MONTH + EPOCH) * 10**6),
            ("unset.example", "", -1, (MONTH + EPOCH) * 10**6)])

    def test_whether_the_browser_signs_in_to_claude(self):
        """The page cannot tell for a package that did not come along whole."""
        site = {"top_frame_site_key": "https://top.example", "has_cross_site_ancestor": 1}
        for name, there, request in (
            ("whole", True, {"browser_state": state({"Default/Cookies": chromium(cookie(".claude.ai", "sessionKey"))})}),
            ("Firefox", True, {"browser_state": state({"cookies.sqlite": firefox(fox("claude.ai", "sessionKeyV2"))}, "firefox", ())}),
            ("a list", True, {"cookies": [fox(".claude.ai", "sessionKey")]}),
            ("not a sign-in", False, {"cookies": [fox(".claude.ai", "anonymousId"), fox("notclaude.ai", "sessionKey")]}),
            ("below another site", False, {"browser_state": state({"Default/Cookies": chromium(cookie(".claude.ai", "sessionKey", **site))})}),
            ("in a container", False, {"cookies": [fox("a.example"), fox(".claude.ai", "sessionKey", originAttributes="^userContextId=2")]}),
            ("ends with the browser", False, {"browser_state": state({"Default/Cookies": chromium(
                cookie("a.example"), cookie(".claude.ai", "sessionKey", is_persistent=0))})}),
        ):
            with self.subTest(name):
                _, result = self.put(**request)
                self.assertEqual((result["browser"], result["claude_web"]), ("restored", there))
                _, again = self.put(**request)
                self.assertEqual((again["browser"], again["claude_web"]), ("kept", False))
                shutil.rmtree(self.profile)

    def test_what_cannot_be_decrypted_is_left_and_counted(self):
        moved = cookie("moved.example", encrypted_value=encrypt(TOKEN, host="elsewhere.example"))
        both = cookie("both.example")
        both["value"] = TOKEN
        files = {"Default/Cookies": chromium(
            cookie("good.example"), cookie("bad.example", encrypted_value=encrypt(TOKEN, b"lost", host="bad.example")), moved, both,
            cookie("new.example", encrypted_value=b"v12" + bytes(32)),
            cookie("late.example", encrypted_value=b"v11", expires_utc=(NOW - 1 + EPOCH) * 10**6))}
        _, result = self.put(browser_state=state(files))
        self.assertEqual((result["browser"], result["cookies"], self.excluded(result)), ("restored", 1, {"unreadable_cookies": 4}))
        self.assertEqual(set(self.values()), {("good.example", "session")})

    def test_a_claude_sign_in_that_cannot_be_decrypted_fails(self):
        for host in ("claude.ai", ".claude.ai", "api.claude.ai"):
            files = {"Default/Cookies": chromium(cookie("good.example"), cookie(host, "sessionKey", encrypted_value=encrypt(TOKEN, b"lost", host=host)))}
            self.assertIsNone(self.refused(self.put(browser_state=state(files)), "undecryptable")[0])
        near = cookie("notclaude.ai", encrypted_value=encrypt(TOKEN, b"lost", host="notclaude.ai"))
        self.assertEqual(self.put(browser_state=state({"Default/Cookies": chromium(cookie("good.example"), near)}))[1]["result"], "ok")

    def test_a_package_without_its_key_fails(self):
        files = {"Default/Cookies": chromium(cookie("one.example"), cookie("two.example")), **storage()}
        for secrets in ((), (secret(password=b"lost"),)):
            self.refused(self.put(browser_state=state(files, secrets=secrets)), "undecryptable")

    def test_only_rows_chromium_keeps_are_written(self):
        site = {"top_frame_site_key": "https://top.example", "has_cross_site_ancestor": 1}
        bad = [
            cookie("bad host"), cookie("1.2.3"), cookie(".1.2.3.4"), cookie("a.example", path="x"), cookie("a.example", "a=b"),
            cookie("a.example", "__Host-a", path="/x"), cookie(".a.example", "__Host-a"), cookie("a.example", "__Secure-a", is_secure=0),
            cookie("a.example", "insecure-part", is_secure=0, **site), cookie("a.example", "ext", top_frame_site_key="chrome-extension://abc"),
            cookie("a.example", "control", encrypted_value=encrypt("a\nb", host="a.example")),
            cookie("a.example", "semi", encrypted_value=encrypt("a;b", host="a.example")),
            cookie("a.example", "", encrypted_value=encrypt("", host="a.example")), cookie("a.example", "long", value="x" * 5000),
            cookie("a.example", is_secure=7), cookie("a.example", expires_utc="soon"), cookie(None), cookie(b"\xff\xfe"), cookie("a.example", 5),
            cookie("a.example", "blob", encrypted_value="text"), cookie("a.example", "", encrypted_value=encrypt("hidden=x", host="a.example")),
        ]
        good = [cookie("127.0.0.1"), cookie("a_b.example"), cookie("a.example", "__Host-a"), cookie(".a.example", "__Secure-a")]
        _, result = self.put(browser_state=state({"Default/Cookies": chromium(*bad, *good)}))
        self.assertEqual((result["cookies"], result["result"]), (4, "ok"))
        self.assertEqual(len(self.rows()), 4)
        self.assertEqual(self.excluded(result)["unreadable_cookies"], len({(row["host_key"], row["name"], row["path"]) for row in bad}))

    def test_numbers_out_of_range_are_brought_into_it(self):
        far = cookie("far.example", expires_utc=2**62, creation_utc=2**62, last_access_utc=2**62, last_update_utc=-5, priority=99, samesite=3,
                     source_scheme=9, source_port=70000, source_type=44)
        self.put(browser_state=state({"Default/Cookies": chromium(far)}))
        row = dict(zip(NAMES, self.rows()[0]))
        latest = (time.time() + EPOCH) * 10**6
        self.assertLessEqual(row["expires_utc"], latest + MOD.LONGEST)
        self.assertGreater(row["expires_utc"], latest + MOD.LONGEST - 600 * 10**6)
        self.assertLessEqual(max(row["creation_utc"], row["last_access_utc"]), latest)
        self.assertEqual([row[key] for key in ("last_update_utc", "priority", "samesite", "source_scheme", "source_port", "source_type")],
                         [0, 1, -1, 2, -1, 0])

    def test_of_two_rows_for_one_cookie_the_newer_stays(self):
        old = cookie("one.example", value="fake-older", last_update_utc=(NOW - 90 + EPOCH) * 10**6, source_port=80)
        for files in ({"Default/Cookies": chromium(old, cookie("one.example"))},
                      {"Default/Cookies": chromium(old), "Default/Network/Cookies": chromium(cookie("one.example"))}):
            _, result = self.put(browser_state=state(files))
            self.assertEqual((result["cookies"], list(self.values().values())), (1, [TOKEN]))
            shutil.rmtree(self.profile)

    def test_storage_without_its_index_is_left(self):
        files = storage()
        del files["Default/Local Storage/leveldb/MANIFEST-000001"]
        _, result = self.put(browser_state=state({"Default/Cookies": chromium(cookie("one.example")), **files}))
        self.assertEqual((result["cookies"], result["storage"], self.excluded(result)), (1, False, {"local_storage": 1}))
        self.assertFalse((self.profile / "Default/Local Storage").exists())

    def test_nothing_to_bring_is_not_a_restored_browser(self):
        for files in ({}, {"Default/Cookies": chromium()}, {"Default/Cookies": chromium(cookie("a.example", is_persistent=0))}):
            reply, result = self.put(browser_state=state(files))
            self.assertEqual((reply["cookie_count"], result["browser"], result["result"]), (0, "missing", "ok"))
            self.assertFalse(self.profile.exists())


class Places(Transfer):
    """What is already there, and an import that is cut short."""

    def package(self):
        return {"browser_state": state({"Default/Cookies": chromium(cookie(".claude.ai", "sessionKey"), cookie("two.example")), **storage()}),
                "code_auth": {"credentials": {"claudeAiOauth": {"accessToken": TOKEN}}, "global": {}}, "code_account": OTHER,
                "desktop_auth": desktop({"oauth:tokenCacheV2": grant(GRANTS)}, [cookie(".claude.ai", "sessionKey")])}

    def test_the_same_package_again_keeps_what_is_there(self):
        self.put(**self.package())
        before = self.tree()
        reply, result = self.put(**self.package())
        self.assertEqual(reply, {"cookie_count": 0, "code": "restored", "desktop": "restored", "browser_kept": True})
        self.assertEqual((result["browser"], result["cookies"], result["result"]), ("kept", 0, "ok"))
        self.assertEqual(self.tree(), before)

    def test_a_browser_that_is_not_asked_for_is_looked_for(self):
        """The plugin does not send the browser again once it was put there, or
        should have been, and tells the page that it was kept."""
        rest = {"desktop_auth": self.package()["desktop_auth"]}
        self.assertEqual(self.put(**rest)[1]["browser"], "")
        (self.profile / "Default").mkdir(parents=True)
        (self.profile / "Default/Cookies").write_bytes(b"the user's own")
        self.assertEqual(self.put(**rest)[1]["browser"], "")
        shutil.rmtree(self.profile)
        self.put(**self.package())
        reply, result = self.put(**rest)
        self.assertEqual((reply["desktop"], result["browser"], result["cookies"], result["result"]), ("restored", "kept", 0, "ok"))
        shutil.rmtree(self.profile)
        self.assertEqual(self.put(**rest)[1]["browser"], "")

    def test_data_that_is_there_is_never_replaced(self):
        for path in (self.profile / "Default/Preferences", self.data / "config.json"):
            path.parent.mkdir(parents=True)
            path.write_text("the user's")
        before = self.tree()
        reply, result = self.put(**self.package())
        self.assertIsNone(reply)
        self.assertEqual(result["failures"], {"browser": "browser_used", "desktop": "desktop_used"})
        self.assertEqual(result["claude_code"], "restored")
        after = self.tree()
        self.assertEqual({name: after[name] for name in before}, before)

    def test_another_package_does_not_replace_the_first(self):
        self.put(**self.package())
        before = self.tree()
        _, result = self.put(browser_state=state({"Default/Cookies": chromium(cookie("other.example"))}), desktop_auth=desktop({"oauth:tokenCache": grant(GRANTS)}))
        self.assertEqual(result["failures"], {"browser": "browser_used", "desktop": "desktop_used"})
        self.assertEqual(self.tree(), before)

    def test_a_desktop_signed_out_since_is_not_called_restored(self):
        self.put(desktop_auth=self.package()["desktop_auth"])
        (self.data / "config.json").write_text("{}")
        (self.data / "Cookies").unlink()
        reply, result = self.put(desktop_auth=self.package()["desktop_auth"])
        self.assertEqual((reply["desktop"], result["code"]), ("failed", "desktop_used"))

    def test_claude_code_is_called_restored_only_with_its_credentials(self):
        auth = self.package()["code_auth"]
        self.assertEqual(self.put(code_auth=auth)[0]["code"], "restored")
        path = self.home / ".local/share/workbench/claude-accounts" / ACCOUNT / "config/.credentials.json"
        for content in ("{}", '{"claudeAiOauth": {"accessToken": ""}}', None):
            path.unlink() if content is None else path.write_text(content)
            reply, result = self.put(code_auth=auth)
            self.assertEqual((reply["code"], result["claude_code"], result["result"]), ("failed", "failed", "failed"))
        self.assertEqual(self.put(code_auth=auth, code_account=OTHER)[0]["code"], "restored")

    def test_a_sign_in_to_claude_code_that_is_there_is_named(self):
        auth = self.package()["code_auth"]
        path = self.home / ".local/share/workbench/claude-accounts" / ACCOUNT / "config/.credentials.json"
        path.parent.mkdir(parents=True)
        for there, code in (({"claudeAiOauth": {"accessToken": "mine"}}, "code_used"), ({"claudeAiOauth": {"refreshToken": "mine"}, "mcpOAuth": {}}, "code_used"),
                            ({"claudeAiOauth": {"accessToken": TOKEN}, "mcpOAuth": {}}, "code_used"),
                            # No sign-in to Claude, or nothing that says so.
                            ({"claudeAiOauth": {"accessToken": "", "refreshToken": ""}}, "internal"), ({"claudeAiOauth": None, "mcpOAuth": {"a": 1}}, "internal"),
                            ({"mcpOAuth": {"a": 1}}, "internal"), ([], "internal"), (None, "internal")):
            content = "{" if there is None else json.dumps(there)
            path.write_text(content)
            for _ in range(2):
                with self.subTest(there=there):
                    reply, result = self.put(code_auth=auth)
                    self.assertEqual((reply["code"], result["claude_code"], result["failures"]), ("failed", "failed", {"claude_code": code}))
                    self.assertEqual(path.read_text(), content)
        # The package's own is there, so it was not that which was in the way.
        path.write_bytes(MOD.encoded(auth["credentials"]))
        with mock.patch.object(MOD, "plugin_reply", return_value={"code": "failed"}):
            self.assertEqual(self.put(code_auth=auth)[1]["failures"], {"claude_code": "internal"})
            path.unlink()
            self.assertEqual(self.put(code_auth=auth)[1]["failures"], {"claude_code": "internal"})

    def plugin(self, _program, request):
        """What PLUGIN does with a grant, without a process for each step."""
        path = self.home / ".local/share/workbench/claude-accounts" / request["code_account"] / "config/.credentials.json"
        path.parent.mkdir(parents=True, exist_ok=True)
        path.write_text(json.dumps(request["code_auth"]["credentials"]))
        (path.parent.parent / ".authorization-imported.json").write_text("{}")
        return {"code": "restored"}

    def interrupted(self, step, error):
        """Runs the import with its step-th change to the disk failing. The
        power is gone with a Cut: nothing is cleaned up either."""
        count, cut = [0], []

        def failing(real):
            def call(*args, **kwargs):
                count[0] += 1
                if count[0] == step:
                    cut.append(error)
                    raise error
                return real(*args, **kwargs)
            return call

        real_rmtree = shutil.rmtree

        def rmtree(path):
            if not cut or not isinstance(error, Cut):
                real_rmtree(path)

        with mock.patch.object(MOD.os, "fsync", failing(os.fsync)), mock.patch.object(Path, "rename", failing(Path.rename)), \
                mock.patch.object(Path, "mkdir", failing(Path.mkdir)), mock.patch.object(Path, "rmdir", failing(Path.rmdir)), \
                mock.patch.object(MOD.sqlite3, "connect", failing(sqlite3.connect)), mock.patch.object(MOD, "write_file", failing(MOD.write_file)), \
                mock.patch.object(MOD, "plugin_reply", failing(self.plugin)), mock.patch.object(MOD.shutil, "rmtree", rmtree):
            content = PLUGIN + json.dumps({"account": ACCOUNT, "cookies": [], **self.package_now}).encode()
            try:
                outcome = MOD.transfer(len(PLUGIN), io.BytesIO(content), self.home)
            except Cut:
                outcome = None
        return bool(cut), outcome

    def test_every_step_can_fail_and_be_done_again(self):
        self.package_now = self.package()
        self.put(**self.package_now)
        whole = self.tree()
        for error, code in ((Cut(), None), (OSError(errno.ENOSPC, "full"), "disk_full")):
            for step in range(1, 200):
                shutil.rmtree(self.home / ".local")
                (self.home / ".local").mkdir()
                # Its browser was opened once and then closed: an empty folder.
                self.data.mkdir(parents=True)
                failed, outcome = self.interrupted(step, error)
                if not failed:
                    break
                with self.subTest(type(error).__name__, step=step):
                    for folder, item in ((self.profile, "browser"), (self.data, "desktop")):
                        there = folder.exists() and any(folder.iterdir())
                        if there:
                            # In place means all of it.
                            prefix = folder.relative_to(self.home).as_posix()
                            self.assertEqual({name: content for name, content in self.tree().items() if name.startswith(prefix)},
                                             {name: content for name, content in whole.items() if name.startswith(prefix)})
                        elif outcome:
                            self.assertNotIn(outcome[1][item], ("restored", "kept"))
                    if outcome:
                        self.assertEqual((outcome[1]["result"], outcome[1]["code"]), ("failed", code))
                        self.assertFalse((self.base / MOD.STAGING).exists())
                    elif step > 8:
                        self.assertTrue((self.base / MOD.STAGING).exists() or self.tree() != {})
                    with mock.patch.object(MOD, "plugin_reply", self.plugin):
                        reply, result = self.put(**self.package_now)
                    self.assertEqual((result["result"], reply["code"], reply["desktop"]), ("ok", "restored", "restored"))
                    self.assertIn(result["browser"], ("restored", "kept"))
                    self.assertEqual(self.tree(), whole)
            else:
                self.fail("never got through")
            self.assertGreater(step, 25)

    def test_an_open_window_stops_everything(self):
        self.open_windows.add(ACCOUNT)
        reply, result = self.put(**self.package())
        self.assertIsNone(reply)
        self.assertEqual((result["code"], result["browser"], result["desktop"], result["claude_code"]), ("window_open", "", "", ""))
        self.assertEqual(self.tree(), {})
        self.open_windows.clear()

        def busy(*_):
            raise BlockingIOError

        self.locks.flock = busy
        with mock.patch.object(MOD, "LOCK_SECONDS", 0):
            self.assertEqual(self.put(**self.package())[1]["code"], "window_open")
        self.assertEqual(self.tree(), {})

    def test_the_window_is_asked_for_by_its_unit(self):
        real = [cell for cell in WINDOW_OPEN]
        for shown, expected in (("active\n", True), ("activating\n", True), ("deactivating\n", True), ("inactive\n", False), ("failed\n", False), ("\n", False)):
            with mock.patch.object(MOD.subprocess, "run", return_value=types.SimpleNamespace(stdout=shown)) as run:
                self.assertEqual(real[0](ACCOUNT), expected)
                self.assertEqual(run.call_args.args[0][-1], f"desktop-{ACCOUNT}.service")
                real[0]("default")
                self.assertEqual(run.call_args.args[0][-1], "desktop-session.service")
                self.assertTrue(run.call_args.kwargs["check"])


class Cut(BaseException):
    pass


WINDOW_OPEN = (MOD.window_open,)


class Forged(Transfer):
    """A package someone else made."""

    def test_names_that_lead_elsewhere(self):
        for engine, names in {
            "chrome": ("../x", "/etc/passwd", "Default/../../x", "Default/Local Storage/leveldb/../../../x", "Default//Cookies", "Default/./Cookies",
                       "Default\\Cookies", "Default/Local Storage/a\\b", "Default/Local Storage/a\nb", "Default/Preferences", "Default/Extensions/a/x.js",
                       "Profile 1/Cookies", "Default/Local Storage/leveldb/LOCK", "Cookies", ""),
            "firefox": ("../cookies.sqlite", "user.js", "cookies.sqlite-wal", "storage/default/moz-extension+++1/ls/data.sqlite", "storage/default/https+++a/x",
                        "storage/default/https+++a/ls/../../../../x"),
        }.items():
            for name in names:
                with self.subTest(name):
                    self.refused(self.put(browser_state=state({name: b"x"}, engine)), "unreadable")
        for name in ("../config.json", "claude_desktop_config.json", "wipe-owed-oauth-tokenCache.abc", "Default/Cookies", "Cookies/../../x"):
            with self.subTest(name):
                reply, _ = self.refused(self.put(desktop_auth=desktop(names=[name])), "unreadable", "desktop")
                self.assertEqual(reply["desktop"], "failed")
        self.assertEqual(self.tree(), {})

    def test_links_are_not_written_through(self):
        package = {"browser_state": state({"Default/Cookies": chromium(cookie("one.example"))}), "desktop_auth": desktop({"oauth:tokenCache": grant(GRANTS)})}
        is_symlink = Path.is_symlink
        for link in (self.home / ".local", self.base, self.base / "home", self.base / "home/.config", self.profile, self.data, self.base / MOD.STAGING):
            with self.subTest(link.name), mock.patch.object(Path, "is_symlink", lambda path, link=link: path == link or is_symlink(path)):
                content = PLUGIN + json.dumps({"account": ACCOUNT, **package}).encode()
                _, result = MOD.transfer(len(PLUGIN), io.BytesIO(content), self.home)
                self.assertEqual((result["result"], result["code"]), ("failed", "internal"))
                self.assertFalse(link != self.data and self.profile.exists())
                self.assertFalse(link == self.data and self.data.exists())
            shutil.rmtree(self.home / ".local", ignore_errors=True)

    def test_real_links_are_not_written_through(self):
        outside = Path(self.temp.name) / "outside"
        outside.mkdir()
        self.base.mkdir(parents=True)
        try:
            (self.base / "home").symlink_to(outside, target_is_directory=True)
        except (OSError, NotImplementedError):
            self.skipTest("no symbolic links here")
        self.assertEqual(self.put(browser_state=state({"Default/Cookies": chromium(cookie("one.example"))}))[1]["code"], "internal")
        self.assertEqual(list(outside.iterdir()), [])

    def test_tables_that_are_none(self):
        columns = ",".join(NAMES)
        meta = ["CREATE TABLE meta(key,value)", "INSERT INTO meta VALUES('version','24')"]
        endless = "WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i+1 FROM n) SELECT i AS " + ",i AS ".join(NAMES) + " FROM n"
        values = {
            "not a database": b"SQLite format 3\0" + b"x" * 5000, "empty": b"", "text": b"hello",
            "cut short": chromium(*(cookie(f"{number}.example") for number in range(60)))[:9000],
            "a view": database([*meta, f"CREATE TABLE real({columns})", "CREATE VIEW cookies AS SELECT * FROM real"]),
            "an endless view": database([*meta, "CREATE VIEW cookies AS " + endless]),
            "no table": database(meta), "no version": database([f"CREATE TABLE cookies({columns})"]),
            "a version as a view": database(["CREATE VIEW meta AS SELECT 'version' AS key,'24' AS value", f"CREATE TABLE cookies({columns})"]),
            "a column worked out": database([*meta, "CREATE TABLE cookies(" + ",".join(name for name in NAMES if name != "value") +
                                             ",value GENERATED ALWAYS AS (hex(zeroblob(400000))||name) VIRTUAL)"]),
            "missing columns": chromium(drop=("path",)), "a newer version": chromium(version=25), "an old version": chromium(version=17),
            "a value past the limit": chromium(cookie("a.example", encrypted_value=b"v11" + bytes(2 << 20))),
        }
        for name, content in values.items():
            with self.subTest(name):
                self.refused(self.put(browser_state=state({"Default/Cookies": content})), "unreadable")
        for name, content in {"a newer version": firefox(version=18), "no version": firefox(version=0),
                              "a view": database(["CREATE TABLE real(x)", "CREATE VIEW moz_cookies AS SELECT * FROM real"], version=17)}.items():
            with self.subTest("firefox: " + name):
                self.refused(self.put(browser_state=state({"cookies.sqlite": content}, "firefox")), "unreadable")

    def test_a_query_that_takes_too_long_is_ended(self):
        files = {"Default/Cookies": chromium(*(cookie(f"{number}.example") for number in range(300)))}
        with mock.patch.object(MOD, "READ_SECONDS", -1):
            self.refused(self.put(browser_state=state(files)), "unreadable")
        self.assertEqual(self.put(browser_state=state(files))[1]["cookies"], 300)

    def test_a_store_marked_for_a_log_is_read(self):
        content = chromium(cookie("one.example"))
        self.assertEqual(self.put(browser_state=state({"Default/Cookies": content[:18] + b"\2\2" + content[20:]}))[1]["cookies"], 1)

    def test_too_much_of_it(self):
        with mock.patch.object(MOD, "MAX_ROWS", 3):
            self.refused(self.put(browser_state=state({"Default/Cookies": chromium(*(cookie(f"{number}.example") for number in range(4)))})), "too_large")
            self.refused(self.put(cookies=[fox(f"{number}.example") for number in range(4)]), "unreadable")
        with mock.patch.object(MOD, "MAX_FILES", 3):
            self.refused(self.put(browser_state=state(storage())), "unreadable")
        with mock.patch.object(MOD, "MAX_REQUEST", 1000):
            self.refused(self.send(b"[" * 2000), "too_large", None)

    def test_requests_that_are_none(self):
        valid = {"account": ACCOUNT, "browser_state": state({"Default/Cookies": chromium(cookie("one.example"))})}
        for request in (
            b"", b"{", b"[]", b'"x"', b"[" * 900000, dict(valid, command="x"), dict(valid, operation="restore"), dict(valid, operation="erase"),
            dict(valid, operation=["restore"]), dict(valid, account="../" + "a" * 21), dict(valid, account="default"), dict(valid, account=None),
            dict(valid, account="A" * 24), dict(valid, code_account="x"), {"browser_state": valid["browser_state"]},
            {"operation": "inventory", "browser": "default"}, {"operation": "snapshot", "browser": ACCOUNT, "path": "/"},
            {"operation": "secrets"}, {"operation": "secrets", "account": "x"},
        ):
            with self.subTest(str(request)[:60]):
                self.refused(self.send(request), "unknown_request", None)
        for package in (dict(valid["browser_state"], engine="chromium"), dict(valid["browser_state"], engine=None), dict(valid["browser_state"], run="x"), "x", ["x"]):
            self.refused(self.put(browser_state=package), "unknown_request")
        self.refused(self.put(cookies=[dict(fox("a.example"), command="x")]), "unknown_request")
        self.refused(self.put(desktop_auth=dict(desktop(), run="x")), "unknown_request", "desktop")
        self.refused(self.put(desktop_auth=desktop(cookies=[{"name": "a", "run": "x"}])), "unknown_request", "desktop")
        for files in ([], {"Default/Cookies": 5}, {"Default/Cookies": "%%%"}, None):
            self.refused(self.put(browser_state={"engine": "chrome", "files": files, "secrets": []}), "unreadable")
        for item in ({"secretBase64": 5}, {"secretBase64": "%"}, {}):
            self.refused(self.put(browser_state=dict(valid["browser_state"], secrets=[item])), "unreadable")

    def test_a_failure_says_nothing_of_the_data(self):
        """Not even where the message of an error would quote it."""
        content = json.dumps({"account": ACCOUNT, "browser_state": state({"Default/Cookies": chromium(cookie("one.example"))})}).encode()
        for error in (ValueError(TOKEN), OSError(errno.EIO, TOKEN), KeyError(TOKEN), MemoryError(TOKEN), sqlite3.OperationalError(TOKEN)):
            with mock.patch.object(MOD, "place", side_effect=error), mock.patch.object(MOD.sys, "argv", ["-c", str(len(PLUGIN))]), \
                    mock.patch.object(MOD.sys, "stdin", types.SimpleNamespace(buffer=io.BytesIO(PLUGIN + content))), \
                    mock.patch.object(MOD.Path, "home", return_value=self.home), mock.patch.object(MOD.os, "umask"), \
                    contextlib.redirect_stdout(io.StringIO()) as output, contextlib.redirect_stderr(io.StringIO()) as errors:
                self.assertEqual(MOD.main(), 1)
            self.assertNotIn(TOKEN, output.getvalue() + errors.getvalue())
            record = json.loads(output.getvalue())
            self.assertIsNone(record["reply"])
            self.assertEqual(record["result"]["code"], "internal")
            self.assertGreater(record["result"]["line"], 0)


class Desktop(Transfer):
    def config(self):
        return json.loads((self.data / "config.json").read_bytes())

    def opened(self, key):
        content = base64.b64decode(self.config()[key])
        self.assertEqual(content[:3], b"v10")
        return json.loads(MOD.aes(b"peanuts", content[3:], False))

    def test_grants_under_the_built_in_key_say_the_same(self):
        latch, owed = {"sessionKeyHash": "x", "failures": {"a": 1}}, [{"token": TOKEN}]
        config = {"oauth:tokenCache": grant({"old": {"token": TOKEN}}, b"peanuts", b"v10"), "oauth:tokenCacheV2": grant(GRANTS),
                  "oauth:staleSessionLatch": grant(latch), "oauth:everydayRevokeOwed": grant(owed), "oauth:everydayRevokeOwedUnreadable": "[]"}
        reply, result = self.put(desktop_auth=desktop(config, [cookie(".claude.ai", "sessionKey"), cookie("other.example")]))
        self.assertEqual((reply["desktop"], result["desktop"], result["result"]), ("restored", "restored", "ok"))
        self.assertEqual(self.opened("oauth:tokenCacheV2"), GRANTS)
        self.assertEqual(self.opened("oauth:tokenCache"), {"old": {"token": TOKEN}})
        self.assertEqual(self.opened("oauth:staleSessionLatch"), latch)
        self.assertEqual(self.opened("oauth:everydayRevokeOwed"), owed)
        self.assertEqual(set(self.config()), {"oauth:tokenCache", "oauth:tokenCacheV2", "oauth:staleSessionLatch", "oauth:everydayRevokeOwed"})
        self.assertEqual(self.values(self.data / "Cookies"), {(".claude.ai", "sessionKey"): TOKEN, ("other.example", "session"): TOKEN})
        self.assertEqual({path.name for path in self.data.iterdir()}, {"config.json", "Cookies", MOD.MARKER})
        # Chromium's own fixture: the text OpenSSL makes of this grant.
        self.assertEqual(MOD.rekey(b64(b"v11" + bytes.fromhex("f507372205c3a7aa50df8528b2e221f76936dab7290cfa779df5a1e64d36544e")), [KEY])[0],
                         b64(b"v10" + bytes.fromhex("0ed52bc5c88dc5d6012814901a30432a36d773f1bf4f619f7818deb6cf4fb97d")))

    def test_only_what_signs_in_is_carried(self):
        auth = desktop({"oauth:tokenCacheV2": grant(GRANTS)}, names=["Local Storage/leveldb/CURRENT", "IndexedDB/x", "Session Storage/x", "Local State"])
        auth["files"]["config.json"] = b64(json.dumps({"oauth:tokenCacheV2": grant(GRANTS), "envVars": TOKEN, "scale": 2}).encode())
        self.put(desktop_auth=auth)
        self.assertEqual({path.name for path in self.data.iterdir()}, {"config.json", "Cookies", MOD.MARKER})
        self.assertEqual(set(self.config()), {"oauth:tokenCacheV2"})

    def test_a_grant_that_cannot_be_decrypted_fails(self):
        lost = grant(GRANTS, b"lost")
        for config, rows in (({"oauth:tokenCacheV2": lost}, ()), ({"oauth:tokenCache": lost, "oauth:tokenCacheV2": grant(GRANTS)}, ()),
                             ({"oauth:tokenCacheV2": lost}, [cookie(".claude.ai", "sessionKey")]), ({"oauth:tokenCache": 5}, ()),
                             ({"oauth:tokenCache": b64(encrypt("not json"))}, ()),
                             ({"oauth:tokenCache": grant(GRANTS)}, [cookie("claude.ai", "x", encrypted_value=encrypt("x", b"lost", host="claude.ai"))])):
            reply, _ = self.refused(self.put(desktop_auth=desktop(config, rows)), "undecryptable", "desktop")
            self.assertEqual(reply["desktop"], "failed")
        # The browser and Claude Code do not depend on it.
        reply, result = self.put(desktop_auth=desktop({"oauth:tokenCache": lost}), cookies=[fox("one.example")])
        self.assertEqual((reply["cookie_count"], reply["desktop"], result["browser"], result["failures"]), (1, "failed", "restored", {"desktop": "undecryptable"}))

    def test_a_record_that_cannot_be_decrypted_is_left(self):
        self.put(desktop_auth=desktop({"oauth:tokenCacheV2": grant(GRANTS), "oauth:staleSessionLatch": grant({}, b"lost")}))
        self.assertEqual(set(self.config()), {"oauth:tokenCacheV2"})

    def test_a_key_alone_is_no_sign_in(self):
        for auth in (desktop(), desktop({}), desktop({"oauth:tokenCacheV2": grant({})}), desktop({"oauth:tokenCache": grant({"a": None})}),
                     desktop({"oauth:staleSessionLatch": grant({"a": 1})}), desktop(rows=[cookie("claude.ai", "anthropic-device-id")])):
            reply, result = self.put(desktop_auth=auth)
            self.assertEqual((reply["desktop"], result["desktop"], result["result"]), ("missing", "missing", "ok"))
            self.assertFalse(self.data.exists())

    def test_a_grant_a_sign_out_left_behind_does_not_come_back(self):
        old = grant(GRANTS)
        note = "wipe-owed-oauth-tokenCacheV2." + hashlib.sha256(old.encode()).hexdigest()
        reply, _ = self.put(desktop_auth=desktop({"oauth:tokenCacheV2": old}, names=[note]))
        self.assertEqual(reply["desktop"], "missing")
        self.assertFalse(self.data.exists())
        # A note of an earlier text says nothing of this one, and one key's
        # note nothing of the other's.
        for name in ("wipe-owed-oauth-tokenCacheV2." + "0" * 64, note.replace("V2", "")):
            self.assertEqual(self.put(desktop_auth=desktop({"oauth:tokenCacheV2": old}, names=[name]))[0]["desktop"], "restored")
            self.assertEqual({path.name for path in self.data.iterdir()}, {"config.json", "Cookies", MOD.MARKER})
            shutil.rmtree(self.data)

    def test_the_list_beside_its_files_fills_in(self):
        listed = [
            {"name": "sessionKey", "value": TOKEN, "url": "https://claude.ai/", "path": "/", "secure": True, "httpOnly": True, "domain": ".claude.ai",
             "expires": MONTH + 0.5, "sameSite": "Lax"},
            {"name": "host-only", "value": TOKEN, "url": "https://claude.ai/x", "path": "/x", "secure": True, "httpOnly": False, "expires": MONTH,
             "partitionKey": {"topLevelSite": "https://top.example", "hasCrossSiteAncestor": True}},
            {"name": "other", "value": "fake-newer", "url": "https://other.example/", "path": "/", "secure": True, "httpOnly": True, "expires": MONTH},
            {"name": "temporary", "value": TOKEN, "url": "https://claude.ai/", "path": "/", "secure": True, "httpOnly": False},
        ]
        rows = [cookie("other.example", "other"), cookie(".claude.ai", "sessionKey", encrypted_value=encrypt(TOKEN, b"lost", host=".claude.ai"))]
        reply, result = self.put(desktop_auth=desktop(rows=rows, cookies=listed))
        self.assertEqual((reply["desktop"], result["excluded"]), ("restored", []))
        self.assertEqual(self.values(self.data / "Cookies"),
                         {(".claude.ai", "sessionKey"): TOKEN, ("claude.ai", "host-only"): TOKEN, ("other.example", "other"): TOKEN})
        stored = {row[3]: row for row in self.rows(self.data / "Cookies")}
        self.assertEqual((stored["sessionKey"][7], stored["sessionKey"][14]), ((MONTH + EPOCH) * 10**6 + 500000, 1))
        self.assertEqual((stored["host-only"][2], stored["host-only"][19], stored["host-only"][6], stored["host-only"][14]), ("https://top.example", 1, "/x", -1))

    def test_times_in_the_list_that_are_none(self):
        base = {"name": "a", "value": "x", "url": "https://a.example/", "path": "/", "secure": True, "httpOnly": True}
        listed = [dict(base, expires=value) for value in ("9" * 40, None, float("nan"), float("inf"), [1])] + [dict(base, url=5, expires=MONTH)]
        listed.append(dict(base, name="sessionKey", url="https://claude.ai/", expires=1e300))
        reply, _ = self.put(desktop_auth=desktop(cookies=listed))
        self.assertEqual(reply["desktop"], "restored")
        self.assertEqual(list(self.values(self.data / "Cookies")), [("claude.ai", "sessionKey")])


class Export(Transfer):
    def seed(self, folder, files):
        for name, content in files.items():
            path = folder / name
            path.parent.mkdir(parents=True, exist_ok=True)
            path.write_bytes(content)

    def ask(self, operation="snapshot", **request):
        return self.send({"operation": operation, "browser": ACCOUNT, "desktop": ACCOUNT, "code": ACCOUNT, **request})

    def test_an_account_and_back(self):
        kept = [cookie(".claude.ai", "sessionKey"), cookie("two.example")]
        self.seed(self.profile, {"Default/Cookies": chromium(*kept, cookie("temporary.example", is_persistent=0), cookie("late.example", expires_utc=5)),
                                 "Default/Preferences": b"{}", "Default/History": b"x", "Default/Local Storage/leveldb/LOCK": b"", "Default/Local Storage/leveldb/LOG": b"x",
                                 "Default/IndexedDB/https_a.example_0.indexeddb.leveldb/CURRENT": b"x", **storage()})
        config = {"oauth:tokenCacheV2": grant(GRANTS), "scale": 2, "envVars": TOKEN}
        self.seed(self.data, {"config.json": json.dumps(config).encode(), "Cookies": chromium(cookie(".claude.ai", "sessionKey")), "Local Storage/leveldb/CURRENT": b"x"})
        self.seed(self.home, {f".local/share/workbench/claude-accounts/{ACCOUNT}/config/.credentials.json": json.dumps({"claudeAiOauth": {"refreshToken": TOKEN}}).encode(),
                              "keyring.json": json.dumps([secret()]).encode()})
        self.assertEqual(self.ask("inventory")[0], {"keyrings": [ACCOUNT]})
        secrets = self.send({"operation": "secrets", "account": ACCOUNT})[0]["secrets"]
        # For Chrome, too: a package may go where that is the account browser.
        self.assertEqual(secrets, [secret(), dict(secret(), label="Chrome Safe Storage", attributes={"application": "chrome"})])
        before = self.tree()
        reply, result = self.ask()
        self.assertEqual(self.tree(), before)
        self.assertEqual([result[key] for key in ("result", "op", "browser", "desktop", "claude_code", "cookies", "storage")],
                         ["ok", "snapshot", "included", "included", "included", 2, True])
        self.assertEqual(self.excluded(result), {"session_cookies": 1, "indexeddb": 1})
        self.assertEqual(set(reply["browserState"]["files"]), {"Default/Cookies", *storage()})
        self.assertEqual(reply["browserState"]["engine"], "chrome")
        extras = reply["vmDesktopExtras"]["files"]
        self.assertEqual(set(extras), {".config/Claude/config.json", ".config/Claude/Cookies", ".claude/.credentials.json"})
        self.assertEqual(json.loads(base64.b64decode(extras[".config/Claude/config.json"])), {"oauth:tokenCacheV2": config["oauth:tokenCacheV2"]})
        # Still under the old key: a value in clear text would say it here.
        self.assertNotIn(TOKEN.encode(), base64.b64decode(reply["browserState"]["files"]["Default/Cookies"]))

        # On the other computer.
        self.profile = self.home / ".local/share/desktop-profiles" / OTHER / "home/.config/chromium"
        back, result = self.send({"account": OTHER, "cookies": [], "browser_state": dict(reply["browserState"], secrets=secrets), "desktop_auth": {
            "cookies": [], "secrets": secrets, "files": {name.removeprefix(".config/Claude/"): text for name, text in extras.items() if "Claude/" in name}}})
        self.assertEqual((back["desktop"], result["browser"], result["cookies"], result["storage"]), ("restored", "restored", 2, True))
        self.assertEqual(self.rows(), [written(row) for row in kept])

    def test_an_account_without_a_sign_in(self):
        self.assertEqual(self.ask()[0], {})
        self.assertEqual(self.ask("inventory")[0], {"keyrings": []})
        # Opened once each: cookies that say nothing of a sign-in.
        self.seed(self.profile, {"Default/Cookies": chromium(cookie("one.example", is_persistent=0)), **storage()})
        for config in ({}, {"oauth:tokenCacheV2": grant({})}, {"scale": 2}):
            self.seed(self.data, {"config.json": json.dumps(config).encode(), "Cookies": chromium(cookie(".claude.ai", "anthropic-device-id"))})
            reply, result = self.ask()
            self.assertEqual(reply, {})
            self.assertEqual((result["result"], result["browser"], result["desktop"], result["claude_code"]), ("ok", "missing", "missing", "missing"))

    def test_the_default_desktop(self):
        self.seed(self.home / ".config/Claude", {"config.json": json.dumps({"oauth:tokenCache": grant(GRANTS)}).encode()})
        request = {"browser": "", "desktop": "default", "code": "default"}
        self.assertEqual(self.ask("inventory", **request)[0], {"keyrings": ["default"]})
        reply, result = self.ask(**request)
        self.assertEqual((list(reply["vmDesktopExtras"]["files"]), result["account"], result["browser"]), ([".config/Claude/config.json"], "default", ""))
        self.open_windows.add("default")
        self.assertEqual(self.ask(**request)[1]["code"], "window_open")

    def test_a_sign_in_that_the_ordinary_terminal_renewed(self):
        """An account signed in there was copied into its own directory once.
        The copy that lives longer goes out, and another account's never."""
        own, shell = Path(f".local/share/workbench/claude-accounts/{ACCOUNT}/config"), Path(".claude")
        person = {"accountUuid": "person-1", "organizationUuid": "organization-1", "emailAddress": "a@example.org"}

        def exported(oauth=None, account=person, own_oauth=None, own_account=person, **raw):
            shutil.rmtree(self.home)
            files = {own / ".credentials.json": {"claudeAiOauth": {"accessToken": "own", "refreshToken": "own", "expiresAt": 2000, **(own_oauth or {})}},
                     own / ".claude.json": {"oauthAccount": own_account},
                     shell / ".credentials.json": {"claudeAiOauth": {"accessToken": "shell", "refreshToken": "shell", "expiresAt": 3000, **(oauth or {})}, "mcpOAuth": TOKEN},
                     Path(".claude.json"): {"oauthAccount": account, "hasCompletedOnboarding": True, "projects": TOKEN}}
            contents = {name.as_posix(): json.dumps(value).encode() for name, value in files.items()} | raw
            self.seed(self.home, {name: content for name, content in contents.items() if content is not None})
            before = self.tree()
            reply, result = self.ask(browser="", desktop="")
            self.assertEqual((self.tree(), result["result"], result["failures"]), (before, "ok", {}))
            found = {name: base64.b64decode(text).decode() for name, text in reply.get("vmDesktopExtras", {"files": {}})["files"].items()}
            self.assertNotIn(TOKEN, "".join(found.values()))
            if not found:
                self.assertEqual(result["claude_code"], "missing")
                return None
            self.assertEqual((set(found), result["claude_code"]), ({".claude/.credentials.json", ".claude/.claude.json"}, "included"))
            token = json.loads(found[".claude/.credentials.json"])["claudeAiOauth"]["refreshToken"]
            # The two files of one directory stay together.
            self.assertEqual("hasCompletedOnboarding" in found[".claude/.claude.json"], token == "shell")
            return token

        self.assertEqual(exported(), "shell")
        self.assertEqual(exported({"accessToken": ""}), "shell")  # The other token signs in, too.
        for oauth in ({"expiresAt": 1000}, {"expiresAt": 2000}, {"expiresAt": None}, {"expiresAt": "3000"}, {"expiresAt": True}, {"accessToken": "", "refreshToken": ""}):
            with self.subTest(oauth=oauth):
                self.assertEqual(exported(oauth), "own")
        self.assertEqual(exported(own_oauth={"expiresAt": None}), "own")
        self.assertIsNone(exported(own_oauth={"accessToken": "", "refreshToken": ""}, account=dict(person, accountUuid="person-2")))
        for account in (dict(person, accountUuid="person-2"), dict(person, organizationUuid="organization-2"), dict(person, accountUuid=None),
                        dict(person, organizationUuid=""), {"accountUuid": "person-1"}, {"emailAddress": "a@example.org"}, {}, None, [], "person-1"):
            with self.subTest(account=account):
                self.assertEqual(exported(account=account), "own")
                self.assertEqual(exported(own_account=account), "own")
                # Neither says whose it is.
                if not isinstance(account, dict) or len([key for key in account if key.endswith("Uuid") and account[key]]) < 2:
                    self.assertEqual(exported(account=account, own_account=account), "own")
        for name in (".claude/.credentials.json", ".claude.json"):
            for content in (None, b"{", b"[]"):
                with self.subTest(name, content=content):
                    self.assertEqual(exported(**{name: content}), "own")

    def test_whether_the_default_desktop_is_signed_in(self):
        folder, old = self.home / ".config/Claude", grant(GRANTS)
        session = {"Cookies": chromium(cookie(".claude.ai", "sessionKey"))}
        note = "wipe-owed-oauth-tokenCache." + hashlib.sha256(old.encode()).hexdigest()

        def ask(files, *windows):
            shutil.rmtree(folder, ignore_errors=True)
            self.seed(folder, files)
            self.open_windows = set(windows)
            before, output = self.tree(), io.StringIO()
            with mock.patch.object(MOD, "window_open", self.open_windows.__contains__), \
                    mock.patch.object(sys, "argv", ["-c", "default-desktop"]), contextlib.redirect_stdout(output):
                self.assertEqual(MOD.main(), 0)
            self.assertEqual(self.tree(), before)
            self.assertNotIn(TOKEN, output.getvalue())
            return json.loads(output.getvalue())

        def config(value):
            return {"config.json": json.dumps(value).encode()}

        self.assertEqual(ask({}), {"signed_in": False})
        for signed_in in (config({"oauth:tokenCache": old}), config({"oauth:tokenCacheV2": old}), session):
            self.assertEqual(ask(signed_in), {"signed_in": True})
        # Opened only, or signed out since.
        for empty in (config({"scale": 2}), config({"oauth:tokenCache": grant({})}), {**config({"oauth:tokenCache": old}), note: b""},
                      {"Cookies": chromium(cookie(".claude.ai", "anthropic-device-id"))}):
            self.assertEqual(ask(empty), {"signed_in": False})
        # While it is open its grant tells, and its cookies do not.
        self.assertEqual(ask(config({"oauth:tokenCache": old}), "default"), {"signed_in": True})
        for files in (session, config({"scale": 2})):
            self.assertEqual(ask(files, "default"), {"code": "window_open"})
        self.assertEqual(ask({"config.json": b"{"})["code"], "unreadable")

    def test_a_grant_a_sign_out_left_behind_is_not_exported(self):
        old = grant(GRANTS)
        self.seed(self.data, {"config.json": json.dumps({"oauth:tokenCache": old}).encode(),
                              "wipe-owed-oauth-tokenCache." + hashlib.sha256(old.encode()).hexdigest(): b""})
        self.assertEqual(self.ask()[0], {})

    def test_too_large_goes_without_the_storage_first(self):
        self.seed(self.profile, {"Default/Cookies": chromium(cookie("one.example")), **storage(), "Default/Local Storage/leveldb/000009.ldb": bytes(40000)})
        with mock.patch.object(MOD, "MAX_EXPORT", 30000):
            reply, result = self.ask()
            self.assertEqual((set(reply["browserState"]["files"]), result["storage"], self.excluded(result)), ({"Default/Cookies"}, False, {"local_storage": 1}))
        with mock.patch.object(MOD, "MAX_EXPORT", 3000):
            reply, result = self.ask()
            self.assertEqual((reply, result["code"], result["result"]), (None, "too_large", "failed"))

    def test_storage_in_the_newer_format_is_named(self):
        self.seed(self.profile, {"Default/Cookies": chromium(cookie("one.example")), "Default/LocalStorage": b"SQLite format 3\0"})
        _, result = self.ask()
        self.assertEqual((result["browser"], result["storage"], self.excluded(result)), ("included", False, {"local_storage": 1}))

    def test_a_store_of_an_unknown_version_fails(self):
        self.seed(self.profile, {"Default/Cookies": chromium(cookie("one.example"), version=25)})
        self.assertEqual(self.ask()[1]["code"], "unreadable")

    def test_a_config_that_cannot_be_read_fails(self):
        for content in (b"{", b"[]", b'{"oauth:tokenCache": 5}', b"[" * 100000):
            self.seed(self.data, {"config.json": content})
            self.assertEqual(self.ask()[1]["code"], "unreadable")


class Clearing(Transfer):
    """After 清除全部登录 nothing of an import is left."""

    def holding(self):
        """Files that say the token in clear text, under the built-in key, or
        as the encrypted text it came in."""
        found = []
        for path in self.home.rglob("*"):
            if not path.is_file():
                continue
            text = path.read_bytes()
            if any(key.encode() in text for key in (TOKEN, "oauth:", "wipe-owed")) or "wipe-owed" in path.name or path.name in (MOD.MARKER, ".authorization-imported.json"):
                found.append(path.relative_to(self.home).as_posix())
        return found

    def test_nothing_of_an_import_is_left(self):
        config = {"oauth:tokenCacheV2": grant(GRANTS), "oauth:staleSessionLatch": grant({"a": TOKEN})}
        package = {"browser_state": state({"Default/Cookies": chromium(cookie(".claude.ai", "sessionKey")), **storage()}),
                   "desktop_auth": desktop(config, [cookie(".claude.ai", "sessionKey")]),
                   "code_auth": {"credentials": {"claudeAiOauth": {"accessToken": TOKEN}}, "global": {}}}
        self.assertEqual(self.put(**package)[1]["result"], "ok")
        # Since then Desktop saved a setting; one import was cut short; and
        # the default Desktop, one in an archive and one that is damaged.
        path = self.data / "config.json"
        path.write_text(json.dumps(dict(json.loads(path.read_text()), scale=2)))
        (self.data / ("wipe-owed-oauth-tokenCache." + "0" * 64)).touch()
        cut = self.home / ".local/share/desktop-profiles" / OTHER
        for name in ("chromium/Default/Cookies", "data/config.json", "data/other"):
            (cut / MOD.STAGING / name).parent.mkdir(parents=True, exist_ok=True)
            (cut / MOD.STAGING / name).write_text(TOKEN)
        (self.home / f".local/share/workbench/claude-accounts/{OTHER}/config").mkdir(parents=True)
        (self.home / f".local/share/workbench/claude-accounts/{OTHER}/config/.import-abc").write_text(TOKEN)
        owner = {"oauth:tokenCache": TOKEN, "oauth:everydayRevokeOwedUnreadable": "[]", "theme": "dark"}
        for folder, content in ((self.home / ".config/Claude", json.dumps(owner)), (cut / "data", '{"oauth:tokenCache": "' + TOKEN),
                                (self.home / ".local/share/desktop-archives/default-a/.config/Claude", json.dumps(owner))):
            folder.mkdir(parents=True, exist_ok=True)
            (folder / "config.json").write_text(content)
            (folder / "config.json.corrupt-1766000000000").write_text(TOKEN)
            (folder / "claude_desktop_config.json").write_text("{}")
            # An extension's own: not Desktop's, whatever it says.
            (folder / "Claude Extensions/x").mkdir(parents=True)
            (folder / "Claude Extensions/x/config.json").write_text("// comment")
        self.assertGreater(len(self.holding()), 10)
        self.assertEqual(account_wipe.wipe(self.home, Path(self.temp.name) / "browser", live=False)["status"], "ok")
        self.assertEqual(self.holding(), [])
        # The other settings stay.
        self.assertEqual(json.loads(path.read_text()), {"scale": 2})
        self.assertEqual(json.loads((self.home / ".config/Claude/config.json").read_text()), {"theme": "dark"})
        self.assertTrue((cut / "data/claude_desktop_config.json").exists())
        self.assertTrue((cut / "data/Claude Extensions/x/config.json").exists())
        # The same account again is not said to have it still.
        reply, result = self.put(**package)
        self.assertEqual((reply, result["browser"], result["desktop"]), (None, "failed", "failed"))
        self.assertEqual(self.put(code_auth=package["code_auth"])[0]["code"], "restored")

    def test_both_programs_name_the_same_places(self):
        self.assertEqual((account_wipe.DESKTOP_GRANTS, account_wipe.IMPORT_STAGING, account_wipe.IMPORT_MARKER), (MOD.AUTH_KEYS, MOD.STAGING, MOD.MARKER))


if __name__ == "__main__":
    unittest.main()
