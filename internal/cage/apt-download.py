"""Fetch the archives of the coming APT installation over a few connections.

APT fetches one archive after the other over a single connection to a host.
This asks APT for the list (--print-uris: address, name, size and the hash of
its signed index), fetches it with several connections, large archives in
parts, and puts an archive in APT's cache only when its size and SHA-256 are
the ones APT named. APT itself compares only the size of what is in its cache,
so nothing else may get there. The installation stays APT's: it takes the
archives from its cache and fetches itself whatever is missing there. So
nothing here is an error for the caller; the exit status only says whether
all are there.

What arrived stays in a directory beside the cache until its archive is
complete: a run after a dropped connection or a stop goes on from there.
"""
import base64
import collections
import errno
import hashlib
import http.client
import os
import re
import shlex
import shutil
import signal
import ssl
import subprocess
import sys
import threading
import time
import urllib.parse
import urllib.request
from pathlib import Path

CONNECTIONS = 6
# Less than this in all is APT's own: it is through before this would be.
LEAST_TOTAL = 4 << 20
# A large archive goes in parts of this size, so that several connections
# work on it and a dropped one loses little.
PART = 4 << 20
# A connection without work takes over half of what another still has to
# fetch, when that is at least this much.
LEAST_SPLIT = 1 << 20
# What is smaller it takes over as a whole from a connection that has worked
# this many seconds and would need as many more.
SLOW = 5
BLOCK = 64 << 10
TIMEOUT = 15
# Tries of one part without a byte in between, before its source is left.
TRIES = 4
# When all connections together bring less than a block in this many seconds
# APT takes over: it names the failure.
STALL = 45
# Sooner while nothing at all has arrived: nothing answers then.
SILENCE = 20
REPORT_EVERY = 0.5
# Without the progress lines, a line for the log this often.
SAY_EVERY = 30
# Finished archives reach the disk, and then APT's cache, this much at a time.
BATCH = 64 << 20
# Parts of an installation nobody went on with are dropped after this long.
KEEP = 7 * 24 * 3600

PLAN_LINE = re.compile(r"'([^']+)' (\S+) (\d+) SHA256:([0-9A-Fa-f]{64})$")


class LeaveToAPT(Exception):
    """This installation, or this archive, is one for APT alone."""


class NoSource(Exception):
    """This source does not serve the archive in the way needed here."""


class Archive:
    def __init__(self, sources, name, size, digest):
        self.sources, self.name, self.size, self.digest = sources, name, size, digest.lower()
        self.source = 0
        self.failed = False
        self.missing = 0  # Bytes still to fetch.


class Part:
    """Bytes start to end (not included) of an archive; position moves on as
    they arrive. Another connection may lower end (Transfer.take)."""

    def __init__(self, archive, start, end):
        self.archive, self.start, self.end, self.position = archive, start, end, start
        self.since = 0.0

    def left(self, now):
        """The seconds it still needs at its rate so far."""
        return (self.end - self.position) * (now - self.since) / max(self.position - self.start, 1)


def configuration():
    """APT's own configuration, by lower-case name; lists keep the last."""
    values = {}
    dump = subprocess.run(["apt-config", "dump"], stdout=subprocess.PIPE, stderr=subprocess.DEVNULL, text=True, check=True)
    for line in dump.stdout.splitlines():
        name, _, value = line.partition(" ")
        values[name.lower()] = value.strip().rstrip(";").strip('"')
    return values


def proxies(config):
    """The proxy per scheme as APT's methods choose it: their configuration,
    else the environment. A setup only APT understands stays APT's."""
    for name, value in config.items():
        if not value or not name.startswith("acquire::"):
            continue
        if re.match(r"acquire::(https?::proxy::.|https?::proxy-?auto-?detect|https::(ca|sslcert|sslkey|crl|issuer|verify))", name):
            raise LeaveToAPT("APT has download settings of its own")
    chosen = {}
    environment = urllib.request.getproxies_environment()
    for scheme in ("http", "https"):
        value = config.get(f"acquire::{scheme}::proxy") or (scheme == "https" and config.get("acquire::http::proxy")) or ""
        if value.upper() == "DIRECT":
            value = ""
        elif not value:
            value = environment.get(scheme, "")
        if value and urllib.parse.urlsplit(value).scheme != "http":
            raise LeaveToAPT("the proxy is not an HTTP proxy")
        chosen[scheme] = value
    return chosen


def addresses(uri):
    """The http(s) addresses of an archive. A mirror list is read as APT's
    mirror method does: its lines in their order of priority."""
    if uri.startswith(("http://", "https://")):
        return [uri]
    # mirror+file:/etc/apt/mirrors/debian.list/pool/…: the list, then the path.
    named = re.match(r"mirror\+file:(?://)?(/.+?\.list)/(.+)$", uri)
    if not named:
        return []
    listed, rest = named.groups()
    found = []
    try:
        lines = Path(listed).read_text(encoding="utf-8").splitlines()
    except (OSError, UnicodeDecodeError):
        return []
    for line in lines:
        fields = line.split("#", 1)[0].split()
        if not fields:
            continue
        rank = re.fullmatch(r"priority:(\d+)", fields[1]) if len(fields) == 2 else None
        if not fields[0].startswith(("http://", "https://")) or len(fields) > 1 and not rank:
            return []  # A list with more to it is for APT.
        found.append((int(rank[1]) if rank else sys.maxsize, fields[0].rstrip("/") + "/" + rest))
    return [address for _, address in sorted(found, key=lambda entry: entry[0])]


def plan(command):
    """The archives APT would fetch for this command. Without the option APT
    names their MD5 sums here."""
    listed = subprocess.run(["apt-get", "-qq", "--print-uris", "-o", "Acquire::ForceHash=SHA256", *command],
                            env={**os.environ, "LC_ALL": "C"},
                            stdin=subprocess.DEVNULL, stdout=subprocess.PIPE, stderr=subprocess.DEVNULL, text=True)
    if listed.returncode:
        raise LeaveToAPT("APT gave no list")
    archives = []
    for line in listed.stdout.splitlines():
        found = PLAN_LINE.match(line.strip())
        if not found:
            continue
        uri, name, size, digest = found.groups()
        sources = [a for a in addresses(uri) if "@" not in urllib.parse.urlsplit(a).netloc]
        if not sources or os.path.basename(name) != name or not name.endswith(".deb") or int(size) <= 0:
            continue
        archives.append(Archive(sources, name, int(size), digest))
    return archives


class Connection:
    """One kept-alive connection at a time, as one of APT's methods has."""

    def __init__(self, chosen, agent):
        self.proxies, self.agent = chosen, agent
        self.tls = ssl.create_default_context()
        self.open, self.target = None, None

    def close(self):
        if self.open is not None:
            self.open.close()
        self.open, self.target = None, None

    def request(self, address, headers):
        """The answer to a GET, after redirects."""
        for _ in range(6):
            url = urllib.parse.urlsplit(address)
            if url.scheme not in ("http", "https") or not url.hostname:
                raise NoSource("address")
            answer = self.get(url, headers)
            if answer.status not in (301, 302, 303, 307, 308):
                return answer
            answer.read(BLOCK)
            if not answer.isclosed():
                self.close()
            following = urllib.parse.urljoin(address, answer.headers.get("Location", ""))
            if url.scheme == "https" and not following.startswith("https:"):
                raise NoSource("redirect")
            address = following
        raise NoSource("redirects")

    def get(self, url, headers):
        port = url.port or (443 if url.scheme == "https" else 80)
        proxy = self.proxies.get(url.scheme, "")
        if proxy and urllib.request.proxy_bypass_environment(f"{url.hostname}:{port}"):
            proxy = ""
        through = urllib.parse.urlsplit(proxy) if proxy else None
        path = urllib.parse.urlunsplit(("", "", url.path or "/", url.query, ""))
        sent = {"User-Agent": self.agent, **headers}
        login = {}
        if through and through.username is not None:
            pair = urllib.parse.unquote(through.username) + ":" + urllib.parse.unquote(through.password or "")
            login = {"Proxy-Authorization": "Basic " + base64.b64encode(pair.encode()).decode()}
        target = (url.scheme, url.hostname, port, proxy)
        reused = self.target == target and self.open is not None
        if not reused:
            self.close()
            if url.scheme == "https":
                host, at = (through.hostname, through.port or 80) if through else (url.hostname, port)
                self.open = http.client.HTTPSConnection(host, at, timeout=TIMEOUT, context=self.tls)
                if through:
                    self.open.set_tunnel(url.hostname, port, headers=login)
            else:
                host, at = (through.hostname, through.port or 80) if through else (url.hostname, port)
                self.open = http.client.HTTPConnection(host, at, timeout=TIMEOUT)
            self.target = target
        if through and url.scheme == "http":
            path = urllib.parse.urlunsplit(("http", url.netloc, url.path or "/", url.query, ""))
            sent.update(login)
        try:
            self.open.request("GET", path, headers=sent)
            return self.open.getresponse()
        except (OSError, http.client.HTTPException):
            self.close()
            if not reused:
                raise
        # The server had closed the idle connection: once more on a new one.
        return self.get(url, headers)


class Transfer:
    """Fetches the parts of all archives into the staging directory: a
    directory for each archive, in it a file for each part, named by the place
    of its first byte and a number. The length of such a file is what arrived
    of it; two may overlap, with the same bytes."""

    def __init__(self, archives, staging, chosen, agent, report=lambda received, total: None):
        self.archives, self.staging, self.report = archives, Path(staging), report
        self.proxies, self.agent = chosen, agent
        self.lock = threading.Lock()
        self.stop = threading.Event()
        self.waiting, self.active = collections.deque(), []
        self.received = 0
        # When the newest request that was answered well had been sent.
        self.answered = 0.0
        self.total = sum(a.size for a in archives)

    def place(self, archive):
        # The name alone is not enough: a source of its own may have another
        # archive under it. cage_apt_fetch_tidy (guest.go) reads the name.
        return self.staging / f"{archive.name}-{archive.digest[:16]}"

    def saved(self, archive):
        """The stretches there already, in their order: (start, end, file)."""
        found = []
        try:
            entries = list(self.place(archive).iterdir())
        except FileNotFoundError:
            return []
        for entry in entries:
            start = re.fullmatch(r"(\d+)\.\d+", entry.name)
            if start and entry.is_file() and not entry.is_symlink():
                found.append((int(start[1]), int(start[1]) + entry.stat().st_size, entry))
        return sorted(found, key=lambda stretch: stretch[:2])

    def create(self, part):
        """A new file for the part: another connection may still write to one
        that begins at the same place."""
        number = 0
        while True:
            try:
                return open(self.place(part.archive) / f"{part.start}.{number}", "xb", buffering=0)
            except FileExistsError:
                number += 1

    def prepare(self):
        large, small = [], []
        for archive in self.archives:
            self.place(archive).mkdir(mode=0o700, parents=True, exist_ok=True)
            at, gaps = 0, []
            for start, end, entry in self.saved(archive):
                if end == start or start >= archive.size:
                    entry.unlink()
                    continue
                if start > at:
                    gaps.append((at, start))
                at = max(at, min(end, archive.size))
            if at < archive.size:
                gaps.append((at, archive.size))
            archive.missing = sum(end - start for start, end in gaps)
            self.received += archive.size - archive.missing
            for start, end in gaps:
                while start < end:
                    upto = end if end - start < PART * 3 // 2 else start + PART
                    (large if archive.size > PART else small).append(Part(archive, start, upto))
                    start = upto
        # The large archives first: the small ones then fill the gaps, and no
        # connection is left alone with a large one at the end.
        self.waiting.extend(large + small)

    def take(self):
        """The next part, or some of one under way: half of the longest, or
        all that is left of a slow one; None when there is nothing to help
        with."""
        now = time.monotonic()
        with self.lock:
            part = None
            while self.waiting and part is None:
                part = self.waiting.popleft()
                if part.archive.failed:
                    part = None
            active = [p for p in self.active if not p.archive.failed and p.end > p.position]
            if part is None and active:
                helped = max(active, key=lambda p: p.end - p.position)
                rest = helped.end - helped.position
                start = helped.position + rest // 2
                if rest < 2 * LEAST_SPLIT:
                    # One still without its first byte is not slow yet: the
                    # next connection would wait for it just as long.
                    slow = [p for p in active if now - p.since >= (SLOW if p.position > p.start else TIMEOUT)]
                    helped = max(slow, key=lambda p: p.left(now), default=None)
                    if helped is None or helped.left(now) < SLOW:
                        return None
                    start = helped.position
                part = Part(helped.archive, start, helped.end)
                helped.end = start
            if part is not None:
                part.since = now
                self.active.append(part)
            return part

    def arrived(self, part, count):
        """The part goes on by those of count bytes that belong to it."""
        with self.lock:
            count = max(0, min(count, part.end - part.position))
            part.position += count
            part.archive.missing -= count
            self.received += count

    def work(self):
        connection = Connection(self.proxies, self.agent)
        try:
            while not self.stop.is_set():
                part = self.take()
                if part is None:
                    with self.lock:
                        if not self.active and not self.waiting:
                            return
                    # Others still work: one of them may drop its part.
                    self.stop.wait(0.2)
                    continue
                try:
                    self.fetch(connection, part)
                finally:
                    with self.lock:
                        self.active.remove(part)
        finally:
            connection.close()

    def fetch(self, connection, part):
        archive, tries, failed = part.archive, 0, 0.0
        with self.create(part) as output:
            while not self.stop.is_set() and not archive.failed and part.position < part.end:
                source, before = archive.source, part.position
                wait, refused, alone = 0, False, False
                try:
                    self.read(connection, part, archive.sources[source], output)
                except NoSource:
                    connection.close()
                    tries, refused = TRIES, True
                except (OSError, http.client.HTTPException, ValueError) as error:
                    connection.close()
                    if isinstance(error, OSError) and error.errno in (errno.ENOSPC, errno.EDQUOT, errno.EROFS):
                        self.stop.set()
                        return
                    if part.position > before:
                        # It had been working: on from there, at once unless
                        # it had brought next to nothing.
                        tries, wait = 0, 0 if part.position - before >= BLOCK else 0.5
                    else:
                        # Whether a request made since the last try got its
                        # answer. Bytes alone do not tell: those of requests
                        # from before an outage still arrive during it.
                        alone, failed = self.answered > failed, time.monotonic()
                        tries += 1
                        wait = min(2 ** (tries - 1), 8)
                if part.position >= part.end:
                    return
                if tries >= TRIES:
                    with self.lock:
                        # The first part that gives a source up moves the
                        # archive on to the next one.
                        if archive.source == source:
                            archive.source += 1
                        if archive.source >= len(archive.sources):
                            # While nothing else is answered either it may be
                            # the line, not the archive: from the first source
                            # again, until it is back or STALL ends it. Its
                            # parts go behind those of the other archives,
                            # which show which of the two it is.
                            archive.source = 0
                            archive.failed = archive.failed or refused or alone
                            if not archive.failed and part.position < part.end:
                                self.waiting.append(Part(archive, part.position, part.end))
                                part.end = part.position
                                self.waiting = collections.deque(sorted(self.waiting, key=lambda p: p.archive is archive))
                            return
                    tries = 0
                elif wait:
                    self.stop.wait(wait)

    def read(self, connection, part, address, output):
        archive, first = part.archive, part.position
        whole = first == 0 and part.end == archive.size
        # The end as it is now: another connection may take over the rest
        # meanwhile, and this one then leaves the answer unread.
        last, sent = part.end - 1, time.monotonic()
        answer = connection.request(address, {} if whole else {"Range": f"bytes={first}-{last}"})
        if answer.status in (408, 429) or answer.status >= 500:
            raise OSError(f"HTTP {answer.status}")
        if answer.headers.get("Content-Encoding", "identity") != "identity":
            raise NoSource("encoding")
        if whole and answer.status == 200:
            expected = archive.size
            if answer.headers.get("Content-Length") != str(expected):
                raise NoSource("length")
        elif not whole and answer.status == 206:
            expected = last + 1 - first
            if answer.headers.get("Content-Range") != f"bytes {first}-{last}/{archive.size}":
                raise NoSource("range")
        else:
            raise NoSource(f"HTTP {answer.status}")
        with self.lock:
            self.answered = max(self.answered, sent)
        came = 0
        while came < expected:
            if self.stop.is_set() or archive.failed or part.position >= part.end:
                connection.close()
                return
            block = answer.read1(min(BLOCK, expected - came))
            if not block:
                raise OSError("the connection ended early")
            came += len(block)
            # A block counts once it is written. What goes beyond the part,
            # another connection's by now, is the same bytes twice.
            view = memoryview(block)
            while view:
                view = view[output.write(view):]
            self.arrived(part, len(block))
        # Read to its end, so that the connection can be used again.
        answer.read(1)

    def run(self):
        """True once every archive is there."""
        self.prepare()
        begun = self.received
        workers = [threading.Thread(target=self.work, daemon=True) for _ in range(CONNECTIONS)]
        for worker in workers:
            worker.start()
        moved, counted, said = time.monotonic(), self.received, 0.0
        try:
            while any(w.is_alive() for w in workers):
                time.sleep(0.05)
                now = time.monotonic()
                if now - said >= REPORT_EVERY:
                    said = now
                    self.report(min(self.received, self.total), self.total)
                if self.received - counted >= BLOCK:
                    moved, counted = now, self.received
                elif now - moved >= (STALL if self.received > begun else SILENCE):
                    self.stop.set()
                    break
        finally:
            self.stop.set()
            for worker in workers:
                worker.join(1)
        self.report(min(self.received, self.total), self.total)
        return all(a.missing == 0 and not a.failed for a in self.archives)

    def publish(self, cache):
        """Puts the archives that are there in APT's cache, and returns them.
        They are on the disk before they get their names: one cut off by a
        power loss would have the size APT looks for, and never be replaced.
        Their parts go only then, so that a stop loses none."""
        partial = Path(cache) / "partial"
        partial.mkdir(mode=0o700, exist_ok=True)
        there, joined = [], []

        def name():
            if joined and hasattr(os, "sync"):
                os.sync()
            while joined:
                archive = joined[0]
                os.replace(partial / (archive.name + ".joining"), Path(cache) / archive.name)
                shutil.rmtree(self.place(archive), ignore_errors=True)
                there.append(joined.pop(0))

        for archive in self.archives:
            if self.complete(archive) and self.join(archive, partial / (archive.name + ".joining")):
                joined.append(archive)
            if sum(a.size for a in joined) >= BATCH:
                name()
        name()
        return there

    def join(self, archive, joined):
        """Joins the parts of an archive. False, and nothing left, when it is
        not the one APT named. What is hashed is what is written."""
        digest, at = hashlib.sha256(), 0
        joined.unlink(missing_ok=True)
        whole = False
        flags = getattr(os, "O_BINARY", 0) | getattr(os, "O_NOFOLLOW", 0)
        try:
            with open(os.open(joined, os.O_WRONLY | os.O_CREAT | os.O_EXCL | flags, 0o600), "wb") as output:
                for start, end, entry in self.saved(archive):
                    if start > at:
                        break
                    with open(os.open(entry, os.O_RDONLY | flags), "rb") as source:
                        source.seek(at - start)
                        while block := source.read(min(1 << 20, max(0, min(end, archive.size) - at))):
                            digest.update(block)
                            output.write(block)
                            at += len(block)
            whole = at == archive.size and digest.hexdigest() == archive.digest
            if whole:
                os.chmod(joined, 0o644)
            else:
                shutil.rmtree(self.place(archive), ignore_errors=True)
                print(f"{archive.name} is not the archive APT expects; it is dropped and APT fetches it.", flush=True)
            return whole
        finally:
            if not whole:
                joined.unlink(missing_ok=True)

    def complete(self, archive):
        at = 0
        for start, end, _ in self.saved(archive):
            if start > at:
                return False
            at = max(at, end)
        return at >= archive.size


def fetch_apart(transfer, user):
    """Runs the transfer as APT's own download user, which owns the staging
    directory and nothing else; the archives are checked and put in the cache
    by this process. A stop ends both at once."""
    sys.stdout.flush()
    child = os.fork()
    if child == 0:
        status = 1
        try:
            os.setgroups([])
            os.setgid(user.pw_gid)
            os.setuid(user.pw_uid)
            status = 0 if transfer.run() else 1
        except Exception as error:
            print(f"The parallel download stopped ({type(error).__name__}).", flush=True)
        finally:
            os._exit(status)

    def end(number, _):
        try:
            os.kill(child, signal.SIGKILL)
        finally:  # It may have ended: the archives are on their way then.
            os._exit(128 + number)

    for number in (signal.SIGTERM, signal.SIGINT, signal.SIGHUP):
        signal.signal(number, end)
    os.waitpid(child, 0)


def megabytes(count):
    return f"{count / 1e6:.1f} MB"


def main(command):
    import fcntl
    import pwd
    if not command:
        return 0
    archives = plan(command)
    # Two packages can name one archive only by mistake; the first counts.
    archives = list({a.name: a for a in reversed(archives)}.values())[::-1]
    if sum(a.size for a in archives) < LEAST_TOTAL:
        return 0
    config = configuration()
    chosen = proxies(config)
    named = subprocess.run(["apt-config", "shell", "cache", "Dir::Cache::archives/d"],
                           stdout=subprocess.PIPE, stderr=subprocess.DEVNULL, text=True, check=True)
    cache = Path(shlex.split(named.stdout)[0].partition("=")[2])
    if not cache.is_absolute():
        raise LeaveToAPT("APT has no cache")
    cache.mkdir(mode=0o755, parents=True, exist_ok=True)
    version = subprocess.run(["apt-get", "--version"], stdout=subprocess.PIPE, stderr=subprocess.DEVNULL, text=True).stdout.split()
    agent = config.get("acquire::http::user-agent") or f"Debian APT-HTTP/1.3 ({version[1] if len(version) > 1 else '3.0'})"

    user = pwd.getpwnam("_apt")
    staging = cache.with_name(cache.name + "-parts")
    if staging.is_symlink():
        raise LeaveToAPT("the staging directory is a link")
    staging.mkdir(mode=0o700, exist_ok=True)
    os.chown(staging, user.pw_uid, user.pw_gid)
    os.chmod(staging, 0o700)
    lock = os.open(staging, os.O_RDONLY | os.O_DIRECTORY | os.O_NOFOLLOW)
    try:
        fcntl.flock(lock, fcntl.LOCK_EX | fcntl.LOCK_NB)
    except BlockingIOError:
        raise LeaveToAPT("another download is under way") from None
    wanted = {f"{a.name}-{a.digest[:16]}" for a in archives}
    for entry in staging.iterdir():
        if entry.name not in wanted and time.time() - entry.lstat().st_mtime > KEEP:
            shutil.rmtree(entry, ignore_errors=True)
    total = sum(a.size for a in archives)
    space = os.statvfs(cache)
    if space.f_bavail * space.f_frsize < total + max(a.size for a in archives) + (256 << 20):
        raise LeaveToAPT("little disk space is left")

    shown = os.environ.get("CAGE_SETUP_PROGRESS") == "1"
    said = [time.monotonic()]

    def report(received, whole):
        if shown:
            print(f"CAGE_APT_BYTES {received} {whole}", flush=True)
        elif time.monotonic() - said[0] >= SAY_EVERY:
            said[0] = time.monotonic()
            print(f"Fetched {megabytes(received)} of {megabytes(whole)}.", flush=True)

    # The lock an installation holds from its beginning, its downloads
    # included: without it the system's own updates could begin meanwhile, and
    # the installation would find the packages locked. It goes with this
    # process, right before apt-get takes it. When another package manager has
    # it, cage_apt_get waits for that one afterwards.
    frontend = os.open("/var/lib/dpkg/lock-frontend", os.O_RDWR | os.O_CREAT | os.O_NOFOLLOW, 0o640)
    try:
        fcntl.lockf(frontend, fcntl.LOCK_EX | fcntl.LOCK_NB)
    except OSError:
        pass

    transfer = Transfer(archives, staging, chosen, agent, report)
    print(f"Fetching {len(archives)} packages ({megabytes(total)}) over up to {CONNECTIONS} connections.", flush=True)
    began = time.monotonic()
    try:
        fetch_apart(transfer, user)
        seconds = max(time.monotonic() - began, 0.1)
        there = transfer.publish(cache)
    finally:
        if shown:
            print("CAGE_APT_BYTES done", flush=True)
    if not any(staging.iterdir()):
        staging.rmdir()
    size = sum(a.size for a in there)
    print(f"Fetched {len(there)} of {len(archives)} packages ({megabytes(size)}) in {seconds:.0f} s"
          f" ({megabytes(size / seconds)}/s).", flush=True)
    if len(there) < len(archives):
        print("APT fetches the others.", flush=True)
        return 1
    return 0


if __name__ == "__main__":
    try:
        sys.exit(main(sys.argv[1:]))
    except LeaveToAPT as reason:
        print(f"APT fetches the packages itself: {reason}.", flush=True)
        sys.exit(1)
    except (OSError, ValueError, KeyError, IndexError, subprocess.SubprocessError) as error:
        print(f"APT fetches the packages itself ({type(error).__name__}).", flush=True)
        sys.exit(1)
