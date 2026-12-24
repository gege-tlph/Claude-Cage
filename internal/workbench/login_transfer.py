"""Moves one account's sign-ins between a migration package and this environment.

`cage run` sends this program ahead of the migration plugin's own and of the
request, all on standard input (LoginTransferRun in login_transfer.go). The
plugin's program still reads and writes the Claude Code sign-in and reads the
keyring. Everything of the browser and of Claude Desktop is done here: the
account's browser is Chromium, which the plugin does not know, and a sign-in is
in place and read back before the plugin hears that it is.

Cookies are written in clear text and Desktop's grants under the key Chromium
has built in ("v10"). Both applications read either without the keyring, and
write values of their own key as they renew them. A cookie Chromium cannot
decrypt would take every other cookie of its site with it, so none is written.

Carried: cookies that outlive the browser, the browser's Local Storage, and
Desktop's grants. The rest is counted, not carried.

Prints one JSON line: "reply" is the plugin's, "result" is Cage's record. A
result holds states, codes and counts only, never a name, an address or a value.

Asked by Cage itself for "default-desktop", it only says whether the default
Claude Desktop is signed in (device_migration.go).
"""
import base64
import collections
import contextlib
import ctypes
import errno
import functools
import hashlib
import ipaddress
import json
import os
from pathlib import Path
import re
import shutil
import sqlite3
import subprocess
import sys
import time
from urllib.parse import parse_qsl, urlsplit

PLUGIN = "import sys; exec(compile(sys.stdin.buffer.read(%d), 'restore.py', 'exec'))"
MAX_REQUEST = 100 << 20
# More would not fit in the plugin's package once it is encoded.
MAX_EXPORT = 20 << 20
MAX_FILES = 10000
MAX_ROWS = 20000
READ_SECONDS = 10
LOCK_SECONDS = 5
LIBCRYPTO = ("libcrypto.so.3", "libcrypto.so.1.1")
PROFILES = (".local", "share", "desktop-profiles")
# In the account's folder while a sign-in is put together, and in each folder
# that came from a package. account_wipe.py removes both.
STAGING = ".login-import"
MARKER = ".login-import.json"
# In Claude Desktop's config.json. The first two are its sign-ins.
GRANTS = ("oauth:tokenCache", "oauth:tokenCacheV2")
RECORDS = ("oauth:staleSessionLatch", "oauth:everydayRevokeOwed")
AUTH_KEYS = GRANTS + RECORDS + ("oauth:everydayRevokeOwedUnreadable",)
CREDENTIALS = ".claude/.credentials.json"  # Claude Code's, as a package has them
CLAUDE = re.compile(r"\.?([a-z0-9-]+\.)*claude\.ai")
SESSION = re.compile(r"sessionKey(V\d+)?")

FIXED_PASSWORD = b"peanuts"
CHROMIUM_EPOCH = 11644473600000000  # 1601, in microseconds before 1970
LONGEST = 400 * 86400 * 1000000  # the longest Chromium lets a cookie live
COOKIE_VERSION = 24
COOKIE_COLUMNS = {
    "creation_utc": "INTEGER", "host_key": "TEXT", "top_frame_site_key": "TEXT", "name": "TEXT", "value": "TEXT",
    "encrypted_value": "BLOB", "path": "TEXT", "expires_utc": "INTEGER", "is_secure": "INTEGER", "is_httponly": "INTEGER",
    "last_access_utc": "INTEGER", "has_expires": "INTEGER", "is_persistent": "INTEGER", "priority": "INTEGER",
    "samesite": "INTEGER", "source_scheme": "INTEGER", "source_port": "INTEGER", "last_update_utc": "INTEGER",
    "source_type": "INTEGER", "has_cross_site_ancestor": "INTEGER",
}
# Columns that came with versions 22 and 23 of the store.
LATER_COLUMNS = {"source_type", "has_cross_site_ancestor"}
FIREFOX_COLUMNS = ("name", "value", "host", "path", "expiry", "lastAccessed", "creationTime", "isSecure", "isHttpOnly",
                   "sameSite", "schemeMap", "originAttributes")
FIREFOX_LATER = ("isPartitionedAttributeSet", "updateTime", "rawSameSite")
CONTROL = re.compile(r"[\x00-\x1f\x7f]")
HOST = re.compile(r"\.?[a-z0-9_-]+(\.[a-z0-9_-]+)*")
LEVELDB = re.compile(r"CURRENT|MANIFEST-\d+|\d+\.(ldb|sst|log)")
LOCAL_STORAGE = "Default/Local Storage/"


class Refused(Exception):
    """Something that is not done; the code is all that leaves this program."""

    def __init__(self, code):
        super().__init__(code)
        self.code = code


def encoded(value):
    return json.dumps(value, ensure_ascii=False, sort_keys=True).encode()


def fields(value, known):
    if not isinstance(value, dict) or set(value) - set(known):
        raise Refused("unknown_request")
    return value


def identifier(value, *others):
    if value in others or isinstance(value, str) and re.fullmatch("[0-9a-f]{24}", value):
        return value
    raise Refused("unknown_request")


# Files and folders of this account.

def private_directory(folder, *parts):
    """The folder below, made where missing. No part of it may be a link."""
    for part in parts:
        folder = folder / part
        if folder.is_symlink():
            raise Refused("internal")
        folder.mkdir(mode=0o700, exist_ok=True)
    return folder


def existing(folder, *parts):
    """The path below if it is there, and None otherwise. No part may be a link."""
    for part in parts:
        folder = folder / part
        if folder.is_symlink():
            raise Refused("internal")
    return folder if folder.exists() else None


def sync_folder(folder):
    handle = os.open(folder, os.O_RDONLY | os.O_DIRECTORY)
    try:
        os.fsync(handle)
    finally:
        os.close(handle)


def write_file(path, content):
    with open(path, "xb", opener=lambda name, flags: os.open(name, flags, 0o600)) as file:
        file.write(content)
        file.flush()
        os.fsync(file.fileno())


def window_open(account):
    unit = "desktop-session.service" if account == "default" else f"desktop-{account}.service"
    shown = subprocess.run(["systemctl", "show", "--property=ActiveState", "--value", unit],
                           capture_output=True, text=True, timeout=5, check=True)
    return shown.stdout.strip() not in ("", "inactive", "failed")


@contextlib.contextmanager
def closed(account, base):
    """The account with its windows closed; its launcher (linux-account-desktop.sh)
    waits for the lock meanwhile. The default Desktop has no lock."""
    handle = None
    try:
        if account != "default":
            import fcntl
            handle = os.open(base / "launch.lock", os.O_RDWR | os.O_CREAT | os.O_NOFOLLOW | os.O_CLOEXEC, 0o600)
            deadline = time.monotonic() + LOCK_SECONDS
            while True:
                try:
                    fcntl.flock(handle, fcntl.LOCK_EX | fcntl.LOCK_NB)
                    break
                except BlockingIOError:
                    if time.monotonic() >= deadline:
                        raise Refused("window_open") from None
                    time.sleep(0.2)
        if window_open(account):
            raise Refused("window_open")
        yield
    finally:
        if handle is not None:
            os.close(handle)


# Chromium's encryption on Linux: AES-128-CBC under a key made from a password,
# which is in the keyring ("v11"), built in ("v10") or, once, was empty.

@functools.cache
def libcrypto():
    for name in LIBCRYPTO:
        try:
            library = ctypes.CDLL(name)
            break
        except OSError:
            continue
    else:
        raise Refused("internal")
    pointer, number = ctypes.c_void_p, ctypes.POINTER(ctypes.c_int)
    for name, result, arguments in (
        ("EVP_CIPHER_CTX_new", pointer, []),
        ("EVP_CIPHER_CTX_free", None, [pointer]),
        ("EVP_aes_128_cbc", pointer, []),
        ("EVP_CipherInit_ex", ctypes.c_int, [pointer, pointer, pointer, ctypes.c_char_p, ctypes.c_char_p, ctypes.c_int]),
        ("EVP_CipherUpdate", ctypes.c_int, [pointer, pointer, number, ctypes.c_char_p, ctypes.c_int]),
        ("EVP_CipherFinal_ex", ctypes.c_int, [pointer, pointer, number]),
    ):
        function = getattr(library, name)
        function.restype, function.argtypes = result, arguments
    return library


@functools.cache
def aes_key(password):
    return hashlib.pbkdf2_hmac("sha1", password, b"saltysalt", 1, 16)


def aes(password, content, encrypt):
    """The other form of content, or None where this password is not its."""
    library = libcrypto()
    context = library.EVP_CIPHER_CTX_new()
    try:
        output, done, rest = ctypes.create_string_buffer(len(content) + 16), ctypes.c_int(), ctypes.c_int()
        if not library.EVP_CipherInit_ex(context, library.EVP_aes_128_cbc(), None, aes_key(password), b" " * 16, int(encrypt)) \
                or not library.EVP_CipherUpdate(context, output, ctypes.byref(done), content, len(content)):
            raise Refused("internal")
        if not library.EVP_CipherFinal_ex(context, ctypes.byref(output, done.value), ctypes.byref(rest)):
            return None
        return output.raw[:done.value + rest.value]
    finally:
        library.EVP_CIPHER_CTX_free(context)


def plaintexts(content, passwords):
    """What an encrypted value may say, one guess for each key that fits."""
    tried = {b"v11": (*passwords, FIXED_PASSWORD, b""), b"v10": (FIXED_PASSWORD, b"")}.get(content[:3], ())
    for password in tried:
        text = aes(password, content[3:], False)
        if text is not None:
            yield text


def keyring_passwords(items):
    if not isinstance(items, list) or len(items) > 64:
        raise Refused("unreadable")
    found = []
    for item in items:
        fields(item, ("label", "attributes", "secretBase64", "contentType"))
        try:
            password = base64.b64decode(item["secretBase64"], validate=True)
        except (KeyError, TypeError, ValueError):
            raise Refused("unreadable") from None
        if password not in found:
            found.append(password)
    return found


# What a package brings.

def login_file(name, engine):
    """The names the plugin lets into a package (login_file in its restore.py)."""
    parts = name.split("/")
    if any(part in ("", ".", "..") or "\\" in part for part in parts) or CONTROL.search(name):
        return False
    if engine == "firefox":
        site = parts[2] if len(parts) > 2 else ""
        return not name.endswith(("-wal", "-shm")) and (
            name in ("cookies.sqlite", "webappsstore.sqlite", "storage.sqlite", "sessionstore.jsonlz4")
            or name.startswith("sessionstore-backups/") and name.endswith(".jsonlz4")
            or name.startswith("storage/default/") and site.startswith(("https+++", "http+++"))
            and (len(parts) == 4 and parts[3].startswith(".metadata") or len(parts) > 4 and parts[3] in ("ls", "idb")))
    if name == "Local State":
        return True
    if engine == "desktop":
        if name == "config.json" or re.fullmatch(r"wipe-owed-oauth-tokenCache(V2)?\.[0-9a-f]{64}", name):
            return True
    elif parts.pop(0) != "Default":
        return False
    name = "/".join(parts)
    return parts[-1:] != ["LOCK"] and (name in ("Cookies", "Network/Cookies") or name.startswith(
        ("Local Storage/", "Session Storage/", "IndexedDB/", "WebStorage/", "Sessions/")))


def package_files(files, engine):
    if not isinstance(files, dict) or len(files) > MAX_FILES:
        raise Refused("unreadable")
    found = {}
    for name, content in files.items():
        if not login_file(name, engine):
            raise Refused("unreadable")
        try:
            found[name] = base64.b64decode(content, validate=True)
        except (TypeError, ValueError):
            raise Refused("unreadable") from None
    return found


@contextlib.contextmanager
def package_database(content):
    """A package's database, in memory and only read. Its views, triggers and
    functions run nowhere, and a query that takes too long ends."""
    if not content.startswith(b"SQLite format 3\0"):
        raise Refused("unreadable")
    if content[18:20] == b"\2\2":  # Marked for a write-ahead log, which memory has none of.
        content = content[:18] + b"\1\1" + content[20:]
    try:
        with contextlib.closing(sqlite3.connect(":memory:")) as db:
            db.setlimit(sqlite3.SQLITE_LIMIT_LENGTH, 1 << 20)
            db.deserialize(content)
            db.execute("PRAGMA trusted_schema=OFF")
            db.execute("PRAGMA query_only=ON")
            db.text_factory = lambda raw: raw.decode("utf-8", "surrogateescape")
            deadline = time.monotonic() + READ_SECONDS
            db.set_progress_handler(lambda: time.monotonic() > deadline, 100)
            yield db
    except (sqlite3.Error, OverflowError):
        raise Refused("unreadable") from None


def table_rows(db, table, needed, optional=()):
    """The rows as dictionaries. Only a real table counts."""
    if (table, "table") not in [entry[1:3] for entry in db.execute("PRAGMA main.table_list")]:
        raise Refused("unreadable")
    columns = {entry[1] for entry in db.execute(f"PRAGMA main.table_info({table})")}
    if set(needed) - columns:
        raise Refused("unreadable")
    names = [*needed, *(name for name in optional if name in columns)]
    for count, row in enumerate(db.execute(f"SELECT {','.join(names)} FROM main.{table} NOT INDEXED")):
        if count >= MAX_ROWS:
            raise Refused("too_large")
        yield dict(zip(names, row))


def chromium_version(db):
    found = {row["key"]: str(row["value"]) for row in table_rows(db, "meta", ("key", "value"))}.get("version", "")
    return int(found) if re.fullmatch("[0-9]{1,3}", found) else 0


# Cookies on their way into Chromium's store.

def number(value):
    if type(value) is not int:
        raise ValueError("not a number")
    return value


def flag(value):
    if value not in (0, 1):
        raise ValueError("not a flag")
    return int(value)


def site_of(address):
    """A partition as Chromium writes it: the scheme and the site."""
    site = urlsplit(address)
    if site.scheme not in ("http", "https") or not site.hostname or not HOST.fullmatch(site.hostname):
        raise ValueError("not a site")
    return f"{site.scheme}://{site.hostname}"


def across_sites(host, site):
    """Whether a cookie of host, set below site, was set by another site."""
    name, top = host.lstrip("."), urlsplit(site).hostname
    return name != top and not name.endswith("." + top)


def canonical(row):
    """Whether Chromium loads this row; it deletes one that is malformed."""
    host, site, name, value, path = (row[key] for key in ("host_key", "top_frame_site_key", "name", "value", "path"))
    try:
        size = len(name.encode()) + len(value.encode())
        path.encode()
    except UnicodeEncodeError:
        return False
    if CONTROL.search(name + value + path) or ";" in name + value or "=" in name or name != name.strip(" ") or value != value.strip(" "):
        return False
    if not name and ("=" in value or value.startswith("__")):  # It would be sent as a cookie with a name.
        return False
    if not 0 < size <= 4096 or not path.startswith("/") or len(path) > 4096 or not HOST.fullmatch(host) or len(host) > 254:
        return False
    if host.rsplit(".", 1)[-1].isdigit():
        try:
            ipaddress.IPv4Address(host)
        except ValueError:
            return False
    prefix = name.lower()
    if prefix.startswith("__host-") and (path != "/" or host.startswith(".")):
        return False
    return bool(row["is_secure"]) or not site and not prefix.startswith(("__host-", "__secure-"))


class Jar:
    """The cookies that come along, and what became of the others."""

    def __init__(self):
        self.now = time.time_ns() // 1000
        self.kept = {}
        self.lost = set()
        self.left = collections.Counter()

    def lose(self, host, name, path):
        self.lost.add((str(host).lower(), str(name), str(path)))

    def add(self, host, name, value, path, *, expires, created, accessed, updated, secure, httponly, samesite,
            site="", ancestor=0, priority=1, scheme=0, port=-1, source=0):
        """Times are microseconds since 1970. Of two that Chromium takes for
        one cookie, the one renewed last stays."""
        if not all(isinstance(text, str) for text in (host, name, value, path, site)):
            raise ValueError("not text")
        host = host.lower()
        secure = flag(secure)

        def moment(value):
            return min(number(value), self.now) + CHROMIUM_EPOCH if number(value) > 0 else 0

        row = dict(zip(COOKIE_COLUMNS, (
            moment(created) or self.now + CHROMIUM_EPOCH, host, site, name, value, b"", path,
            min(number(expires), self.now + LONGEST) + CHROMIUM_EPOCH, secure, flag(httponly), moment(accessed), 1, 1,
            int(priority) if priority in (0, 1, 2) else 1, int(samesite) if samesite in (0, 1, 2) else -1,
            int(scheme) if scheme in (1, 2) else 2 * secure, port if type(port) is int and 0 <= port <= 65535 else -1,
            moment(updated), int(source) if source in (1, 2, 3) else 0, int(bool(ancestor)) if site else 0)))
        if not canonical(row):
            raise ValueError("not a cookie Chromium loads")
        key = (host, site, row["has_cross_site_ancestor"], name, path)
        age = (row["last_update_utc"], row["last_access_utc"])
        if key not in self.kept or age > (self.kept[key]["last_update_utc"], self.kept[key]["last_access_utc"]):
            self.kept[key] = row

    def settle(self):
        """The rows for the store. A sign-in to Claude that cannot be read is
        a failure, and so is not one readable cookie."""
        rows = sorted((tuple(row.values()) for row in self.kept.values()), key=repr)
        present = {(host, name, path) for host, _, _, name, path in self.kept}
        self.lost -= present
        if self.lost and (not rows or any(CLAUDE.fullmatch(host) for host, _, _ in self.lost)):
            raise Refused("undecryptable")
        return rows


def cookie_value(row, passwords, version):
    value, hidden = row["value"], row["encrypted_value"]
    if not hidden:
        return value
    if value or not isinstance(hidden, bytes):
        raise ValueError("two values")
    digest = hashlib.sha256(row["host_key"].encode()).digest() if version >= 24 else b""
    for text in plaintexts(hidden, passwords):
        if text.startswith(digest):
            with contextlib.suppress(UnicodeDecodeError):
                value = text[len(digest):].decode()
                if not CONTROL.search(value):
                    return value
    raise ValueError("no key fits")


def add_chromium(jar, content, passwords):
    with package_database(content) as db:
        version = chromium_version(db)
        if not 18 <= version <= COOKIE_VERSION:
            raise Refused("unreadable")
        for row in table_rows(db, "cookies", [name for name in COOKIE_COLUMNS if name not in LATER_COLUMNS], LATER_COLUMNS):
            if row["is_persistent"] == 0 or row["has_expires"] == 0:
                jar.left["session_cookies"] += 1
                continue
            host, site = row["host_key"], row["top_frame_site_key"]
            try:
                expires = number(row["expires_utc"]) - CHROMIUM_EPOCH
                if expires <= jar.now:
                    continue
                site = site and site_of(site)
                jar.add(host, row["name"], cookie_value(row, passwords, version), row["path"], expires=expires,
                        created=number(row["creation_utc"]) - CHROMIUM_EPOCH, accessed=number(row["last_access_utc"]) - CHROMIUM_EPOCH,
                        updated=number(row["last_update_utc"]) - CHROMIUM_EPOCH, secure=row["is_secure"], httponly=row["is_httponly"],
                        samesite=row["samesite"], site=site, priority=row["priority"], scheme=row["source_scheme"],
                        ancestor=site and row.get("has_cross_site_ancestor", across_sites(host, site) if site else 0),
                        port=row["source_port"], source=row.get("source_type", 0))
            except (AttributeError, TypeError, ValueError):
                jar.lose(host, row["name"], row["path"])


def firefox_partition(jar, row):
    """Chromium's site and ancestor for Firefox's origin attributes. None for
    a cookie of a container, or of a site Firefox isolated by itself:
    Chromium has neither, and it would reach pages it never belonged to."""
    if not row["originAttributes"]:
        return "", 0
    attributes = dict(parse_qsl(row["originAttributes"].removeprefix("^"), strict_parsing=True))
    if "userContextId" in attributes:
        jar.left["container_cookies"] += 1
        return None
    if set(attributes) != {"partitionKey"} or not row.get("isPartitionedAttributeSet"):
        jar.left["isolated_cookies"] += 1
        return None
    found = re.fullmatch(r"\((https?),([a-z0-9._-]+)(,\d+)?(,f)?\)", attributes["partitionKey"])
    if not found:
        raise ValueError("not a partition")
    site = site_of(f"{found[1]}://{found[2]}")
    return site, bool(found[4]) or across_sites(row["host"], site)


def add_firefox(jar, row, unit, before_unset=False):
    """unit: microseconds in one step of expiry. before_unset: a missing
    SameSite was stored as Lax, with None beside it."""
    try:
        expires = number(row["expiry"]) * unit
        if expires <= jar.now:
            return
        partition = firefox_partition(jar, row)
        if partition is None:
            return
        samesite, secure = row["sameSite"], flag(row["isSecure"])
        if before_unset and samesite == 1 and row.get("rawSameSite") == 0 or samesite == 0 and not secure:
            samesite = -1
        jar.add(row["host"], row["name"], row["value"], row["path"], expires=expires, created=row["creationTime"],
                accessed=row["lastAccessed"], updated=row.get("updateTime", 0), secure=secure, httponly=row["isHttpOnly"],
                samesite=samesite, scheme={1: 1, 2: 2}.get(row["schemeMap"], 0), site=partition[0], ancestor=partition[1])
    except (AttributeError, KeyError, TypeError, ValueError):
        jar.lose(row.get("host"), row.get("name"), row.get("path"))


def add_firefox_store(jar, content):
    with package_database(content) as db:
        version = db.execute("PRAGMA user_version").fetchone()[0]
        if not 12 <= version <= 17:
            raise Refused("unreadable")
        for row in table_rows(db, "moz_cookies", FIREFOX_COLUMNS, FIREFOX_LATER):
            add_firefox(jar, row, 1000 if version >= 16 else 1000000, version < 15)


def add_listed(jar, cookies):
    """The list of a package without a browser's own files. The plugin writes
    it in Firefox's terms."""
    if not isinstance(cookies, list) or len(cookies) > MAX_ROWS:
        raise Refused("unreadable")
    for row in cookies:
        add_firefox(jar, fields(row, (*FIREFOX_COLUMNS, *FIREFOX_LATER)), 1000)


def add_desktop_listed(jar, cookies):
    """The list a package has beside Desktop's files, in the terms of the
    debugging protocol. The files' own rows stay as they are."""
    if not isinstance(cookies, list) or len(cookies) > MAX_ROWS:
        raise Refused("unreadable")
    for item in cookies:
        fields(item, ("name", "value", "url", "path", "secure", "httpOnly", "domain", "expires", "sameSite", "partitionKey"))
        if "expires" not in item:
            continue
        host = item.get("domain")
        try:
            host = host or urlsplit(item["url"]).hostname
            if not isinstance(item["expires"], (int, float)):
                raise ValueError("not a time")
            partition = item.get("partitionKey") or {}
            jar.add(host, item["name"], item["value"], item["path"], expires=int(item["expires"] * 1000000), created=jar.now,
                    accessed=0, updated=0, secure=item["secure"], httponly=item["httpOnly"],
                    samesite={"None": 0, "Lax": 1, "Strict": 2}.get(item.get("sameSite"), -1),
                    site=site_of(partition["topLevelSite"]) if partition else "", ancestor=partition.get("hasCrossSiteAncestor"))
        except (AttributeError, KeyError, OverflowError, TypeError, ValueError):
            jar.lose(host, item.get("name"), item.get("path"))


# Putting a sign-in in place.

def write_cookies(path, rows):
    with contextlib.closing(sqlite3.connect(path)) as db:
        db.execute("CREATE TABLE meta(key LONGVARCHAR NOT NULL UNIQUE PRIMARY KEY, value LONGVARCHAR)")
        db.executemany("INSERT INTO meta VALUES(?,?)", [("version", str(COOKIE_VERSION)), ("last_compatible_version", str(COOKIE_VERSION))])
        db.execute("CREATE TABLE cookies(" + ",".join(f"{name} {kind} NOT NULL" for name, kind in COOKIE_COLUMNS.items()) + ")")
        db.execute("CREATE UNIQUE INDEX cookies_unique_index ON cookies(host_key, top_frame_site_key, has_cross_site_ancestor,"
                   " name, path, source_scheme, source_port)")
        db.executemany("INSERT INTO cookies VALUES(" + ",".join("?" * len(COOKIE_COLUMNS)) + ")", rows)
        db.commit()


def stored_cookies(path):
    with contextlib.closing(sqlite3.connect(path.as_uri() + "?mode=ro", uri=True)) as db:
        if db.execute("PRAGMA quick_check").fetchone() != ("ok",):
            raise Refused("internal")
        return sorted(db.execute("SELECT " + ",".join(COOKIE_COLUMNS) + " FROM cookies"), key=repr)


def vacant(target, digest, used):
    """Whether target is free to be filled. False: this same package filled
    it before. Anything else in it is the user's and stays."""
    if target.is_symlink():
        raise Refused("internal")
    if not target.exists() or not any(target.iterdir()):
        return True
    marker = existing(target, MARKER)
    if marker and marker.is_file():
        with contextlib.suppress(ValueError, AttributeError):
            if json.loads(marker.read_bytes()).get("digest") == digest:
                return False
    raise Refused(used)


def place(staged, target, digest, cookies, rows, files):
    """Fills staged, reads all of it back and only then gives it target's
    name: target has everything or stays as it was."""
    staged.mkdir(mode=0o700)
    for name, content in files.items():
        *folders, last = name.split("/")
        write_file(private_directory(staged, *folders) / last, content)
    folder, last = cookies.rpartition("/")[::2]
    store = private_directory(staged, *filter(None, [folder])) / last
    write_cookies(store, rows)
    if stored_cookies(store) != rows or any((staged / name).read_bytes() != content for name, content in files.items()):
        raise Refused("internal")
    write_file(staged / MARKER, encoded({"digest": digest}))
    for current, _, _ in os.walk(staged):
        sync_folder(current)
    if target.exists():
        target.rmdir()
    staged.rename(target)
    sync_folder(target.parent)


def import_browser(state, cookies, base, staging, result):
    """The account's browser has no profile yet and gets one."""
    left, files, jar = result["excluded"], {}, Jar()
    if state:
        engine = fields(state, ("engine", "files", "secrets")).get("engine")
        if engine not in ("chrome", "firefox"):
            raise Refused("unknown_request")
        files = package_files(state.get("files"), engine)
    if not files and not cookies:
        return "missing"
    digest = hashlib.sha256(encoded(state["files"] if state else cookies)).hexdigest()
    target = private_directory(base, "home", ".config") / "chromium"
    if not vacant(target, digest, "browser_used"):
        return "kept"
    storage = {}
    if not state:
        add_listed(jar, cookies)
    elif engine == "firefox":
        if "cookies.sqlite" in files:
            add_firefox_store(jar, files["cookies.sqlite"])
        left["firefox_storage"] = len({name.split("/")[2] for name in files if re.match("storage/default/[^/]+/(ls|idb)/", name)})
    else:
        passwords = keyring_passwords(state.get("secrets") or [])
        for name in ("Default/Cookies", "Default/Network/Cookies"):
            if name in files:
                add_chromium(jar, files[name], passwords)
        storage = whole_storage(files)
        left["local_storage"] = int(not storage and any(name.startswith(LOCAL_STORAGE) for name in files))
        left["indexeddb"] = len(indexed_sites(files))
    rows = jar.settle()
    left.update(jar.left)
    left["unreadable_cookies"] += len(jar.lost)
    if not rows and not storage:
        return "missing"
    place(staging / "chromium", target, digest, "Default/Cookies", rows, storage)
    result.update(cookies=len(rows), storage=bool(storage), claude_web=any(
        host in ("claude.ai", ".claude.ai") and not site and SESSION.fullmatch(name) for _, host, site, name, *_ in rows))
    return "restored"


def whole_storage(files):
    """Local Storage's database, unless its index names a file that is not there."""
    prefix = LOCAL_STORAGE + "leveldb/"
    found = {name: content for name, content in files.items() if name.startswith(prefix) and LEVELDB.fullmatch(name[len(prefix):])}
    index = found.get(prefix + "CURRENT", b"").decode("latin-1").removesuffix("\n")
    return found if index.startswith("MANIFEST-") and prefix + index in found else {}


def indexed_sites(names):
    """The sites, or storage buckets, with an IndexedDB."""
    found = (re.match(r"Default/(IndexedDB/https?_.+?)\.indexeddb\.|Default/(WebStorage/[^/]+)/IndexedDB/", name) for name in names)
    return {match[1] or match[2] for match in found if match}


# Claude Desktop's grants: values of config.json that are encrypted JSON.

def read_config(content, names):
    """The sign-ins in config.json, without one a sign-out left behind: names
    are the files beside it. Desktop notes a grant it could not delete in a
    file named after the digest of the stored text; under another key the text
    is another, and the note would no longer hold."""
    try:
        config = json.loads(content)
    except (RecursionError, ValueError):
        raise Refused("unreadable") from None
    if not isinstance(config, dict):
        raise Refused("unreadable")
    for key in GRANTS:
        text = config.get(key)
        if isinstance(text, str) and f"wipe-owed-{key.replace(':', '-')}.{hashlib.sha256(text.encode()).hexdigest()}" in names:
            del config[key]
    return {key: config[key] for key in AUTH_KEYS if key in config}


def rekey(text, passwords):
    """An encrypted value under the built-in key, and what it says."""
    for plain in plaintexts(base64.b64decode(text, validate=True), passwords):
        with contextlib.suppress(ValueError):
            value = json.loads(plain)
            content = b"v10" + aes(FIXED_PASSWORD, plain, True)
            if aes(FIXED_PASSWORD, content[3:], False) != plain:
                raise Refused("internal")
            return base64.b64encode(content).decode(), value
    raise ValueError("no key fits")


def imported_config(config, passwords):
    result = {}
    for key in GRANTS + RECORDS:
        if key not in config:
            continue
        try:
            text, value = rekey(config[key], passwords)
        except (TypeError, ValueError):
            if key in RECORDS:
                continue
            raise Refused("undecryptable") from None
        # A sign-out can leave an empty one.
        if key in RECORDS or isinstance(value, dict) and any(entry is not None for entry in value.values()):
            result[key] = text
    return result if any(key in result for key in GRANTS) else {}


def import_desktop(auth, base, staging, result):
    fields(auth, ("cookies", "secrets", "files"))
    files = package_files(auth.get("files") or {}, "desktop")
    cookies = auth.get("cookies") or []
    digest = hashlib.sha256(encoded(auth["files"] if files else cookies)).hexdigest()
    passwords, jar = keyring_passwords(auth.get("secrets") or []), Jar()
    for name in ("Cookies", "Network/Cookies"):
        if name in files:
            add_chromium(jar, files[name], passwords)
    add_desktop_listed(jar, cookies)
    config = imported_config(read_config(files.get("config.json", b"{}"), files), passwords)
    rows = jar.settle()
    if not config and not any(CLAUDE.fullmatch(host) and SESSION.fullmatch(name) for host, _, _, name, _ in jar.kept):
        return "missing"
    target = private_directory(base) / "data"
    if not vacant(target, digest, "desktop_used"):
        if desktop_sign_in(target):
            return "restored"
        raise Refused("desktop_used")
    result["excluded"]["unreadable_cookies"] += len(jar.lost)
    place(staging / "data", target, digest, "Cookies", rows, {"config.json": encoded(config)} if config else {})
    return "restored"


def plugin_reply(program, request):
    """The plugin's own program on a request of its own."""
    run = subprocess.run([sys.executable, "-I", "-c", PLUGIN % len(program), "--stdin"], input=program + encoded(request),
                         stdout=subprocess.PIPE, stderr=subprocess.DEVNULL, timeout=20, check=False)
    if run.returncode:
        raise Refused("internal")
    return json.loads(run.stdout)


def code_oauth(content):
    """What credentials hold for Claude itself; they can be an MCP server's alone."""
    return json.loads(content).get("claudeAiOauth") or {}


def code_signs_in(oauth):
    return bool(oauth.get("accessToken") or oauth.get("refreshToken"))


def import_code(auth, account, program, home):
    fields(auth, ("credentials", "global"))
    state = plugin_reply(program, {"account": account, "cookies": [], "code_auth": auth, "code_account": account}).get("code")
    shared = home / ".local/share"
    data = shared / ("workbench" if os.path.lexists(shared / "workbench") or not (shared / "cage").is_dir() else "cage")
    # Read back also when it says restored: it answers from its own note when
    # it has been here before. When it does not, a sign-in that it found there
    # and left alone is one cause, which it does not name.
    content = (data / "claude-accounts" / account / "config/.credentials.json").read_bytes()
    there = code_signs_in(code_oauth(content))
    if state != "restored" and there and content != encoded(auth["credentials"]):
        raise Refused("code_used")
    if state != "restored" or not there:
        raise Refused("internal")
    return state


def restore(request, program, home, result):
    fields(request, ("account", "cookies", "browser_state", "code_auth", "code_account", "desktop_auth"))
    account = result["account"] = identifier(request.get("account"))
    code_account = identifier(request.get("code_account", account))
    state, cookies = request.get("browser_state"), request.get("cookies") or []
    base = private_directory(home, *PROFILES, account)
    staging = base / STAGING
    with closed(account, base):
        # What an import that was cut short left behind.
        clear(staging)
        try:
            staging.mkdir(mode=0o700)
            if not state and not cookies and base.joinpath("home", ".config", "chromium", MARKER).is_file():
                # Not sent again: the plugin goes by its own note of an earlier
                # import, which it makes also when there was nothing to put here.
                result["browser"] = "kept"
            for item, wanted, work in (
                ("browser", state or cookies, lambda _: import_browser(state, cookies, base, staging, result)),
                ("claude_code", request.get("code_auth"), lambda auth: import_code(auth, code_account, program, home)),
                ("desktop", request.get("desktop_auth"), lambda auth: import_desktop(auth, base, staging, result)),
            ):
                if not wanted:
                    continue
                try:
                    result[item] = work(wanted)
                except Exception as error:
                    result[item] = "failed"
                    result["failures"][item] = failure(error, result)
        finally:
            clear(staging)
    if result["browser"] == "failed":
        return None
    # The plugin takes no more than it sent; Cage's record has the number.
    reply = {"cookie_count": min(result["cookies"], len(cookies)), "code": result["claude_code"] or "missing",
             "desktop": result["desktop"] or "missing"}
    if result["browser"] == "kept":
        reply["browser_kept"] = True
    return reply


def clear(folder):
    if folder.is_symlink():
        raise Refused("internal")
    if folder.exists():
        shutil.rmtree(folder)


# Reading an account's sign-ins for a package.

def browser_folder(home, account, *parts):
    return existing(home, *PROFILES, account, "home", ".config", "chromium", *parts)


def desktop_folder(home, account):
    return existing(home, ".config", "Claude") if account == "default" else existing(home, *PROFILES, account, "data")


def desktop_config(folder):
    path = existing(folder, "config.json")
    return read_config(path.read_bytes(), {entry.name for entry in folder.iterdir()}) if path else {}


def cookie_file(folder):
    return existing(folder, "Cookies") or existing(folder, "Network", "Cookies")


def export_cookies(path, left):
    """The store with only what outlives the browser, how many cookies that
    is, and whether a sign-in to Claude is one of them."""
    with contextlib.closing(sqlite3.connect(path.as_uri() + "?mode=ro", uri=True)) as source, \
            contextlib.closing(sqlite3.connect(":memory:")) as copy:
        source.backup(copy)
        copy.execute("PRAGMA trusted_schema=OFF")
        if not 18 <= chromium_version(copy) <= COOKIE_VERSION:
            raise Refused("unreadable")
        now = time.time_ns() // 1000 + CHROMIUM_EPOCH
        left["session_cookies"] += copy.execute("DELETE FROM cookies WHERE is_persistent=0 OR has_expires=0").rowcount
        copy.execute("DELETE FROM cookies WHERE expires_utc<=?", (now,))
        found = copy.execute("SELECT host_key,name FROM cookies").fetchall()
        copy.commit()
        copy.execute("VACUUM")
        return copy.serialize(), len(found), any(CLAUDE.fullmatch(host) and SESSION.fullmatch(name) for host, name in found)


def granted(config):
    """Whether config.json has a grant that says something."""
    try:
        # The shortest there is, one block, says no more than {}.
        return any(len(base64.b64decode(config[key])) > 3 + 16 for key in GRANTS if key in config)
    except (TypeError, ValueError):
        raise Refused("unreadable") from None


def desktop_sign_in(folder):
    """Desktop's sign-in as files for a package, or None without one."""
    files, signed_in = {}, False
    config = desktop_config(folder)
    if config:
        files["config.json"] = encoded(config)
        signed_in = granted(config)
    store = cookie_file(folder)
    if store:
        files["Cookies"], _, session = export_cookies(store, collections.Counter())
        signed_in = signed_in or session
    return files if signed_in else None


def default_desktop(home):
    """Whether the default Desktop is signed in. While it is open only a grant
    tells: it writes its cookies later and keeps the store locked."""
    folder = desktop_folder(home, "default")
    if not folder:
        return False
    if granted(desktop_config(folder)):
        return True
    if window_open("default"):
        raise Refused("window_open")
    return desktop_sign_in(folder) is not None


def browser_sign_in(profile, result):
    """The browser's sign-ins as files for a package: none without a cookie
    that outlives the browser."""
    default, left = existing(profile, "Default"), result["excluded"]
    store = default and cookie_file(default)
    if not store:
        return {}
    content, result["cookies"], _ = export_cookies(store, left)
    if not result["cookies"]:
        return {}
    databases = [*default.glob("IndexedDB/*"), *default.glob("WebStorage/*/IndexedDB/*")]
    left["indexeddb"] = len(indexed_sites(entry.relative_to(profile).as_posix() for entry in databases))
    folder = existing(default, "Local Storage", "leveldb")
    storage = {}
    if folder:
        for entry in sorted(folder.iterdir()):
            if LEVELDB.fullmatch(entry.name) and entry.is_file() and not entry.is_symlink():
                storage[LOCAL_STORAGE + "leveldb/" + entry.name] = entry.read_bytes()
        storage = whole_storage(storage)
    left["local_storage"] = int(not storage and bool(folder or existing(default, "LocalStorage")))
    result["storage"] = bool(storage)
    return {"Default/Cookies": content, **storage}


def code_files(program, code):
    """Claude Code's sign-in in one directory as files for a package."""
    extras = plugin_reply(program, {"operation": "snapshot", "code": code}).get("vmDesktopExtras") or {}
    return {name: base64.b64decode(content) for name, content in extras.get("files", {}).items()}


def code_person(files):
    """Whose sign-in it is: the person and the organization, or None unless both are said."""
    account = json.loads(files.get(".claude/.claude.json", b"{}")).get("oauthAccount") or {}
    person = [account.get(key) for key in ("accountUuid", "organizationUuid")]
    return person if all(person) else None


def newest_code(program, code):
    """The account's sign-in. One made in the ordinary terminal was copied into
    the account's own directory once, and the terminal goes on renewing it in
    the default one, whose copy goes out when it lives longer. By now that may
    be another account's: anything it leaves open keeps it here."""
    files = code_files(program, code)
    if code == "default":
        return files
    with contextlib.suppress(Exception):
        person, ends = code_person(files), code_oauth(files[CREDENTIALS]).get("expiresAt")
        if person and type(ends) is int:
            other = code_files(program, "default")
            oauth = code_oauth(other[CREDENTIALS])
            if code_person(other) == person and code_signs_in(oauth) and type(oauth.get("expiresAt")) is int and oauth["expiresAt"] > ends:
                return other
    return files


def snapshot(request, program, home, result):
    fields(request, ("operation", "browser", "desktop", "code"))
    browser = identifier(request.get("browser") or "", "")
    desktop = identifier(request.get("desktop") or "", "", "default")
    code = identifier(request.get("code") or "", "", "default")
    result["account"] = browser or desktop
    reply, files, browser_files = {}, {}, {}
    with contextlib.ExitStack() as held:
        for account in dict.fromkeys(filter(None, (browser, desktop))):
            base = home if account == "default" else existing(home, *PROFILES, account)
            if base:
                held.enter_context(closed(account, base))
        if browser:
            profile = browser_folder(home, browser)
            browser_files = browser_sign_in(profile, result) if profile else {}
            result["browser"] = "included" if browser_files else "missing"
        if desktop:
            folder = desktop_folder(home, desktop)
            found = desktop_sign_in(folder) if folder else None
            result["desktop"] = "included" if found else "missing"
            files.update({".config/Claude/" + name: content for name, content in (found or {}).items()})
    if code:
        found = newest_code(program, code)
        signed_in = code_signs_in(code_oauth(found.get(CREDENTIALS, b"{}")))
        result["claude_code"] = "included" if signed_in else "missing"
        files.update(found if signed_in else {})
    if sum(map(len, [*files.values(), *browser_files.values()])) > MAX_EXPORT and result["storage"]:
        browser_files = {"Default/Cookies": browser_files["Default/Cookies"]}
        result["storage"], result["excluded"]["local_storage"] = False, 1
    if sum(map(len, [*files.values(), *browser_files.values()])) > MAX_EXPORT:
        raise Refused("too_large")

    def carried(contents):
        return {name: base64.b64encode(content).decode() for name, content in contents.items()}

    if browser_files:
        # Chromium's files are Chrome's; the plugin only knows Chrome.
        reply["browserState"] = {"engine": "chrome", "files": carried(browser_files)}
    if files:
        reply["vmDesktopExtras"] = {"files": carried(files)}
    return reply


def inventory(request, _program, home, result):
    """The accounts whose keyring the plugin has to read, for which it opens
    their window."""
    fields(request, ("operation", "browser", "desktop", "code"))
    browser = identifier(request.get("browser") or "", "")
    desktop = identifier(request.get("desktop") or "", "", "default")
    result["account"] = browser or desktop
    keyrings = []
    default = browser and browser_folder(home, browser, "Default")
    if default and cookie_file(default):
        keyrings.append(browser)
    folder = desktop and desktop_folder(home, desktop)
    if folder and desktop not in keyrings and (cookie_file(folder) or any(key in desktop_config(folder) for key in GRANTS)):
        keyrings.append(desktop)
    return {"keyrings": keyrings}


def secrets(request, program, _home, result):
    """Chromium's key a second time under Chrome's name, for an environment
    whose account browser is Chrome."""
    fields(request, ("operation", "account"))
    result["account"] = identifier(request.get("account"), "default")
    items = plugin_reply(program, request)["secrets"]
    if not any(item["attributes"].get("application") == "chrome" for item in items):
        items += [dict(item, label="Chrome Safe Storage", attributes=dict(item["attributes"], application="chrome"))
                  for item in items if item["attributes"].get("application") == "chromium"]
    return {"secrets": items}


OPERATIONS = {"inventory": inventory, "snapshot": snapshot, "secrets": secrets, "restore": restore}


def failure(error, result):
    """The code for error; for one without a cause to name, also the line."""
    code = "internal"
    if isinstance(error, Refused):
        code = error.code
    elif getattr(error, "errno", None) in (errno.ENOSPC, errno.EDQUOT) or getattr(error, "sqlite_errorcode", None) == sqlite3.SQLITE_FULL:
        code = "disk_full"
    if code in ("internal", "unreadable"):
        frame = error.__traceback__
        while frame:
            if frame.tb_frame.f_code.co_filename == failure.__code__.co_filename:
                result["line"] = frame.tb_lineno
            frame = frame.tb_next
    return code


def transfer(program_size, stream, home):
    """What the plugin gets, or None for a failure, and Cage's record."""
    result = {"op": "", "account": "", "result": "failed", "code": "", "browser": "", "claude_code": "", "desktop": "",
              "failures": {}, "cookies": 0, "storage": False, "claude_web": False, "excluded": collections.Counter(), "line": 0}
    reply = None
    try:
        program = stream.read(program_size)
        content = stream.read(MAX_REQUEST + 1)
        if len(content) > MAX_REQUEST:
            raise Refused("too_large")
        try:
            request = json.loads(content)
            operation = request.get("operation", "restore")
        except (AttributeError, RecursionError, ValueError):
            raise Refused("unknown_request") from None
        if not isinstance(operation, str) or operation not in OPERATIONS or "operation" in request and operation == "restore":
            raise Refused("unknown_request")
        result["op"] = operation
        reply = OPERATIONS[operation](request, program, home, result)
        result["code"] = next(iter(result["failures"].values()), "")
    except Exception as error:
        reply, result["code"] = None, failure(error, result)
    result["result"] = "failed" if result["code"] else "ok"
    result["excluded"] = [{"kind": kind, "count": count} for kind, count in sorted(result["excluded"].items()) if count]
    return reply, result


def main():
    os.umask(0o077)
    if sys.argv[1:] == ["default-desktop"]:
        answer = {}
        try:
            answer["signed_in"] = default_desktop(Path.home())
        except Exception as error:
            answer["code"] = failure(error, answer)
        print(json.dumps(answer), flush=True)
        return 0
    reply, result = transfer(int(sys.argv[1]), sys.stdin.buffer, Path.home())
    print(json.dumps({"reply": reply, "result": result}), flush=True)
    return 0 if reply is not None else 1


if __name__ == "__main__":
    raise SystemExit(main())
