"""Sign-ins the environment keeps, cleared after a keyless password reset or
after the account is deleted.

Cleared: Claude Code logins (every account), Claude Desktop logins and the
keyrings sealed with the old account key (plugin desktop applications' too),
the browser's site cookies and saved logins, the account browsers' login
jars, the sign-ins the market's desktop applications keep in files of their
own (Codex, Antigravity, Chrome, Firefox) and share with the vendor's command
line, the GitHub command line's, and the Tailscale node's. Kept: conversation
history, bookmarks and history, settings, the projects, the environment itself.
The same goes for the data a quick device reset set aside: a recovery batch
keeps everything but the sign-ins and can still be restored.

Only main() names the real homes. Nothing follows a symbolic link, and every
path stays inside the home it belongs to. Prints one JSON line.
"""
import json
import os
from pathlib import Path
import re
import shutil
import signal
import stat
import subprocess
import sys
import time

# Inside a Chromium or Electron profile (or an Electron user-data folder,
# which is one): what holds a site's sign-in. History, Bookmarks, Favicons,
# Preferences, Sessions and extensions are not touched.
SIGN_IN_NAMES = {
    "Cookies", "Cookies-journal", "Extension Cookies", "Extension Cookies-journal",
    "Login Data", "Login Data-journal", "Login Data For Account", "Login Data For Account-journal",
    "Web Data", "Web Data-journal", "Account Web Data", "Account Web Data-journal",
    "Trust Tokens", "Trust Tokens-journal", "Local Storage", "Session Storage",
    "IndexedDB", "Service Worker", "Storage", "WebStorage", "File System", "databases",
    "blob_storage", "shared_proto_db", "Sync Data", "GCM Store", "Shared Dictionary",
}
# Inside a profile's Network folder (newer Chromium keeps cookies there).
NETWORK_SIGN_IN = {"Cookies", "Cookies-journal", "Trust Tokens", "Trust Tokens-journal"}
PROFILE_DEPTH = 5
# How long an opening of a plugin desktop application may take to finish.
OPENING_WAIT = 20
# A recovery batch in ~/.device-reset-recovery (device_reset.py).
BATCH_RE = re.compile(r"^[0-9a-f]{32}\Z")
CLAUDE_CONFIG_KEYS = ("oauthAccount", "primaryApiKey")
# Claude Desktop's own in its config.json. One that came with a migration
# package (login_transfer.py) opens without the keyring until Desktop renews it.
DESKTOP_GRANTS = ("oauth:tokenCache", "oauth:tokenCacheV2", "oauth:staleSessionLatch",
                  "oauth:everydayRevokeOwed", "oauth:everydayRevokeOwedUnreadable")
# What login_transfer.py names its working folder, which holds sign-ins when an
# import is cut short, and its note of the package a folder came from.
IMPORT_STAGING = ".login-import"
IMPORT_MARKER = ".login-import.json"
# Sign-ins to other services that an account change set aside (claude-account.py).
PRIVATE_GRANTS = re.compile(r"private-grants-\d+\Z")
# In ~/.codex: the ChatGPT or API sign-in, those of MCP servers, and the
# encrypted store used instead of either.
CODEX_SIGN_IN = ("auth.json", ".credentials.json", "secrets")
# The files Antigravity and the Gemini command line keep sign-ins, keys and
# paired remote devices in, and what they write before replacing one.
GOOGLE_SIGN_IN = re.compile(
    r"([\w-]+-oauth-token(-[\w-]+)?"
    r"|(mcp_oauth_tokens|mcp-oauth-tokens(-v\d+)?|a2a-oauth-tokens|oauth_creds|google_accounts|gemini-credentials"
    r"|plugin-secrets|byok-secrets|remote_control_mesh_identity|remote_control_host_identity)\.json([.-].*)?"
    r"|credential-user-scope(-\d+)?)\Z")
# In a Firefox profile. It keeps session cookies with its open tabs
# (sessionstore), and local storage by site (storage).
FIREFOX_SIGN_IN = (
    "cookies.sqlite", "logins.json", "logins-backup.json", "logins.db", "key4.db", "key3.db", "signons.sqlite",
    "signedInUser.json", "credentialstate.sqlite", "webappsstore.sqlite", "sessionstore.jsonlz4", "sessionstore-backups",
    "storage/ls-archive.sqlite", "storage/private", "storage/temporary",
)
# Command lines that write their sign-in back while they run, and the packages
# of those that are scripts.
SIGN_IN_WRITERS = ("claude", "codex", "gemini", "agy")
SIGN_IN_WRITER_PACKAGES = ("@anthropic-ai/claude-code/", "@openai/codex/", "@google/gemini-cli/")
SCRIPT_RUNNERS = ("node", "nodejs", "bun")


def inside(path: Path, root: Path) -> bool:
    """path is root or below it, and no part of it below root is a link."""
    try:
        rel = path.relative_to(root)
    except ValueError:
        return False
    current = root
    for part in rel.parts:
        current = current / part
        try:
            if stat.S_ISLNK(current.lstat().st_mode):
                return False
        except (FileNotFoundError, NotADirectoryError):
            return True
    return True


def remove(path: Path, root: Path, removed: list):
    if not inside(path, root):
        return
    try:
        info = path.lstat()
    except (FileNotFoundError, NotADirectoryError):
        return
    if stat.S_ISDIR(info.st_mode):
        shutil.rmtree(path)
    else:
        path.unlink()
    removed.append(str(path))


def walk_dirs(root: Path, depth: int):
    """Real directories below root (root included), at most depth deep."""
    stack = [(root, 0)]
    while stack:
        current, level = stack.pop()
        yield current
        if level >= depth:
            continue
        try:
            with os.scandir(current) as entries:
                for entry in entries:
                    if entry.is_dir(follow_symlinks=False):
                        stack.append((Path(entry.path), level + 1))
        except OSError:
            continue


def is_profile(folder: Path) -> bool:
    return any((folder / name).is_file() for name in ("Preferences", "Cookies")) or (folder / "Network" / "Cookies").is_file()


def clear_profiles(root: Path, base: Path, removed: list):
    """Sign-ins in the profiles below root; root and every part of it below
    base must be real directories: a profile folder that is itself a link is
    not followed (CI 12-14: inside(root, root) never looked at root)."""
    if not root.is_dir() or not inside(root, base):
        return
    for folder in list(walk_dirs(root, PROFILE_DEPTH)):
        if not is_profile(folder):
            continue
        for name in SIGN_IN_NAMES:
            remove(folder / name, base, removed)
        for name in NETWORK_SIGN_IN:
            remove(folder / "Network" / name, base, removed)


def clear_claude_folder(root: Path, base: Path, removed: list):
    if not root.is_dir() or not inside(root, base):
        return
    for folder in list(walk_dirs(root, 3)):
        remove(folder / ".credentials.json", base, removed)
        strip_claude_config(folder / ".claude.json", base, removed)
        # An import cut short, and the note that keeps the same package from
        # being imported again.
        for path in [*folder.glob(".import-*"), folder / ".authorization-imported.json"]:
            remove(path, base, removed)
        # The backups of that file, Claude Code's own and claude-account.py's.
        for path in [*folder.glob(".claude.json.backup*"), *folder.glob("claude.json-*")]:
            strip_claude_config(path, base, removed)
        for path in list(folder.glob("private-grants-*")):
            if PRIVATE_GRANTS.match(path.name):
                remove(path, base, removed)


def strip_claude_config(path: Path, base: Path, removed: list, keys=CLAUDE_CONFIG_KEYS):
    """The signed-in account in a Claude Code config file; the rest stays
    (its projects, trust and settings)."""
    if not inside(path, base) or not path.is_file():
        return
    try:
        data = json.loads(path.read_text(encoding="utf-8"))
    except (OSError, ValueError):
        return
    if not isinstance(data, dict) or not any(key in data for key in keys):
        return
    for key in keys:
        data.pop(key, None)
    info = path.stat()
    temporary = path.with_name(path.name + ".account-wipe")
    temporary.write_text(json.dumps(data, ensure_ascii=False, indent=2), encoding="utf-8")
    os.chmod(temporary, stat.S_IMODE(info.st_mode))
    if hasattr(os, "geteuid") and os.geteuid() == 0:
        os.chown(temporary, info.st_uid, info.st_gid)
    os.replace(temporary, path)
    removed.append(str(path) + "#account")


def clear_desktop_grants(data: Path, base: Path, removed: list):
    """Claude Desktop's sign-ins in config.json of its data folder, and its
    notes of those it could not delete. Its settings stay. A file that cannot
    be read goes, as do the copies Desktop sets aside: it starts without them,
    and nobody can tell what they still say."""
    if not data.is_dir() or not inside(data, base):
        return
    for path in [*data.glob("wipe-owed-*"), *data.glob("config.json.*"), data / IMPORT_MARKER]:
        remove(path, base, removed)
    config = data / "config.json"
    strip_claude_config(config, base, removed, DESKTOP_GRANTS)
    if inside(config, base) and config.is_file():
        try:
            json.loads(config.read_text(encoding="utf-8"))
        except ValueError:
            remove(config, base, removed)


def clear_desktop_archives(archives: Path, base: Path, removed: list):
    if archives.is_dir() and inside(archives, base):
        for entry in sorted(archives.iterdir()):
            clear_desktop_grants(entry / ".config" / "Claude", base, removed)
    clear_profiles(archives, base, removed)


def clear_desktop_profiles(profiles: Path, base: Path, removed: list):
    if profiles.is_dir() and inside(profiles, base):
        for entry in sorted(profiles.iterdir()):
            if entry.is_dir() and not entry.is_symlink():
                remove(entry / IMPORT_STAGING, base, removed)
                remove(entry / "home" / ".config" / "chromium" / IMPORT_MARKER, base, removed)
                remove(entry / "home" / ".local" / "share" / "keyrings", base, removed)
                clear_desktop_grants(entry / "data", base, removed)
                clear_profiles(entry / "data", base, removed)
                clear_profiles(entry / "home" / ".config", base, removed)


def clear_desktop_apps(apps: Path, base: Path, removed: list):
    """A plugin desktop application keeps its own keyring, sealed with the
    old account key as well: it would not start with it in place. What else
    the application keeps stays."""
    if apps.is_dir() and inside(apps, base):
        for entry in sorted(apps.iterdir()):
            if entry.is_dir() and not entry.is_symlink():
                remove(entry / "keyring", base, removed)


def clear_codex(root: Path, base: Path, removed: list):
    for name in CODEX_SIGN_IN:
        remove(root / name, base, removed)


def clear_google_files(root: Path, base: Path, removed: list):
    """Conversations lie deeper than any sign-in and are not looked at."""
    if not root.is_dir() or not inside(root, base):
        return
    for folder in list(walk_dirs(root, 1)):
        try:
            paths = sorted(folder.iterdir())
        except OSError:
            # Gone by now, or a mount of the user's that root cannot read.
            if folder == root:
                raise
            continue
        for path in paths:
            if GOOGLE_SIGN_IN.match(path.name) and not path.is_dir():
                remove(path, base, removed)


def clear_gemini(root: Path, base: Path, removed: list):
    clear_google_files(root, base, removed)
    clear_profiles(root / "antigravity-browser-profile", base, removed)
    if root.is_dir() and inside(root, base):
        # Which of two sign-ins Antigravity uses; it has neither now.
        for flag in sorted(root.glob("*-unified-session")):
            if flag.is_file():
                remove(flag, base, removed)


def clear_firefox(root: Path, base: Path, removed: list):
    if not root.is_dir() or not inside(root, base):
        return
    for profile in list(walk_dirs(root, 1)):
        if not any((profile / name).is_file() for name in ("prefs.js", "cookies.sqlite")):
            continue
        for name in FIREFOX_SIGN_IN:
            for suffix in ("", "-wal", "-shm") if name.endswith((".sqlite", ".db")) else ("",):
                remove(profile / (name + suffix), base, removed)
        sites = profile / "storage" / "default"
        if sites.is_dir() and inside(sites, base):
            for site in sorted(sites.iterdir()):
                # Extensions keep their settings here; Chromium has those in a
                # folder of their own.
                if not site.name.startswith("moz-extension+++"):
                    remove(site, base, removed)


# Where sign-ins are: the home, the place in it, the name the place has in a
# recovery batch ("" for one a device reset leaves alone) and what clears it,
# there or in the batch.
PLACES = (
    ("work", ".claude", "claude_code/0", (clear_claude_folder,)),
    ("work", ".claude.json", "claude_code/1", (strip_claude_config,)),
    ("work", ".claude-accounts", "claude_code/2", (clear_claude_folder,)),
    ("work", ".local/share/workbench/claude-accounts", "claude_code/3", (clear_claude_folder,)),
    ("work", ".local/share/cage/claude-accounts", "claude_code/4", (clear_claude_folder,)),
    ("work", ".local/share/workbench/claude-shared/backups", "", (clear_claude_folder,)),
    ("work", ".config/Claude", "claude_desktop/0", (clear_desktop_grants, clear_profiles)),
    ("work", ".local/share/desktop-profiles", "claude_desktop/3", (clear_claude_folder, clear_desktop_profiles)),
    # What a restored default Desktop had before.
    ("work", ".local/share/desktop-archives", "", (clear_desktop_archives,)),
    # The keyrings are sealed with the old account key: the new one cannot
    # open them, and the Desktop would not start with them in place.
    ("work", ".local/share/keyrings", "claude_desktop/4", (remove,)),
    ("work", ".local/share/desktop-apps", "", (clear_desktop_apps,)),
    ("work", ".codex", "", (clear_codex,)),
    ("work", ".config/Codex", "", (clear_profiles,)),
    ("work", ".gemini", "", (clear_gemini,)),
    ("work", ".config/Antigravity", "", (clear_profiles,)),
    ("work", ".config/antigravity", "", (clear_google_files,)),
    ("work", ".config/google-chrome", "", (clear_profiles,)),
    ("work", ".mozilla/firefox", "", (clear_firefox,)),
    ("work", ".config/mozilla/firefox", "", (clear_firefox,)),
    # gh keeps its settings and aliases in config.yml beside it.
    ("work", ".config/gh/hosts.yml", "", (remove,)),
    ("work", ".config/tailnet/tailscaled.state", "", (remove,)),
    ("work", ".config/cage-tailnet/tailscaled.state", "", (remove,)),
    ("browser", "profile", "browser_profile/0", (clear_profiles,)),
    # Account sign-in jars and phone browsers hold sign-ins only.
    ("browser", "LoginProfiles", "browser_profile/1", (remove,)),
    ("browser", "phone-profiles", "browser_profile/2", (remove,)),
)


def batch_places(batch: Path, homes: dict):
    """The home and place each part of a recovery batch came from, by its
    name there; empty without a readable manifest."""
    manifest = batch / "manifest.json"
    places = {}
    try:
        if not inside(manifest, batch) or not manifest.is_file():
            return places
        entries = json.loads(manifest.read_text(encoding="utf-8"))["entries"]
        for entry in entries:
            home = "browser" if entry.get("root") == "browser" else "work"
            place = Path(entry["original"])
            if place.is_relative_to(homes[home]):
                places[entry["stored"]] = (home, place.relative_to(homes[home]).as_posix())
    except (OSError, ValueError, KeyError, TypeError, AttributeError):
        pass
    return places


def clear_recovery_batches(homes: dict, removed: list):
    """Sign-ins in the data device resets, and restores of it, set aside. A
    part the manifest does not name goes by its name in the batch."""
    root = homes["work"] / ".device-reset-recovery"
    if not root.is_dir() or not inside(root, homes["work"]):
        return
    by_place = {(home, place): clear for home, place, _, clear in PLACES}
    by_name = {name: clear for _, _, name, clear in PLACES if name}
    for batch in sorted(root.iterdir()):
        if not BATCH_RE.match(batch.name) or not batch.is_dir() or batch.is_symlink():
            continue
        places = batch_places(batch, homes)
        for item in sorted(batch.iterdir()):
            if not item.is_dir() or item.is_symlink():
                continue
            for part in sorted(item.iterdir()):
                name = f"{item.name}/{part.name}"
                for clear in by_place.get(places[name], ()) if name in places else by_name.get(name, ()):
                    clear(part, batch, removed)


def wait_for_openings(home: Path):
    """An application's opener holds launch.lock until its window is ready or
    it has failed. One under way would start after the stop below and write a
    keyring with the old key: let it finish first, within reason."""
    import fcntl
    deadline = time.monotonic() + OPENING_WAIT
    for lock in (home / ".local" / "share" / "desktop-apps").glob("*/launch.lock"):
        if not inside(lock, home):
            continue
        try:
            handle = os.open(lock, os.O_RDONLY | getattr(os, "O_NOFOLLOW", 0) | getattr(os, "O_NONBLOCK", 0))
        except OSError:
            continue
        try:
            while True:
                try:
                    fcntl.flock(handle, fcntl.LOCK_EX | fcntl.LOCK_NB)
                    break
                except OSError:
                    if time.monotonic() >= deadline:
                        break
                    time.sleep(0.2)
        finally:
            os.close(handle)


def stop_services():
    units = ["desktop-session", "browser-session", "browser-web-viewer"]
    try:
        listed = subprocess.run(["systemctl", "list-units", "--plain", "--no-legend", "desktop-*.service"],
                                check=False, capture_output=True, text=True, timeout=15).stdout
        units += [line.split()[0] for line in listed.splitlines() if line.split() and line.split()[0].startswith("desktop-")]
    except (OSError, subprocess.SubprocessError):
        pass
    subprocess.run(["systemctl", "stop", *units], check=False, stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL, timeout=120)


def writes_sign_in(comm: str, cmdline: bytes) -> bool:
    """A command line is told by its program, or by the script a runner was
    given: npm's link in a bin folder or the file in the package."""
    if comm in SIGN_IN_WRITERS:
        return True
    words = cmdline.decode("utf-8", errors="replace").split("\0")
    program = words[0]
    if os.path.basename(program) in SCRIPT_RUNNERS:
        program = next((word for word in words[1:] if word and not word.startswith("-")), "")
    return os.path.basename(program) in SIGN_IN_WRITERS or any(package in program for package in SIGN_IN_WRITER_PACKAGES)


def stop_sign_in_writers(home: Path):
    """The environment user's command lines that write their sign-in back."""
    try:
        uid = home.stat().st_uid
        names = os.listdir("/proc")
    except OSError:
        return
    pids = []
    for name in names:
        if not name.isdigit() or int(name) == os.getpid():
            continue
        proc = Path("/proc") / name
        try:
            if proc.stat().st_uid != uid:
                continue
            comm = (proc / "comm").read_text(encoding="utf-8", errors="replace").strip()
            cmdline = (proc / "cmdline").read_bytes()
        except OSError:
            continue
        if writes_sign_in(comm, cmdline):
            pids.append(int(name))
    for pid in pids:
        try:
            os.kill(pid, signal.SIGTERM)
        except OSError:
            pass
    deadline = time.monotonic() + 3
    while pids and time.monotonic() < deadline:
        pids = [pid for pid in pids if Path("/proc", str(pid)).exists()]
        time.sleep(0.1)
    for pid in pids:
        try:
            os.kill(pid, signal.SIGKILL)
        except OSError:
            pass


def wipe(work_home: Path, browser_home: Path, live: bool = True):
    removed = []
    if live:
        wait_for_openings(work_home)
        stop_services()
        stop_sign_in_writers(work_home)
    homes = {"work": work_home, "browser": browser_home}
    for home, place, _, clearers in PLACES:
        for clear in clearers:
            clear(homes[home] / place, homes[home], removed)
    clear_recovery_batches(homes, removed)
    return {"status": "ok", "removed": len(removed)}


def main():
    if len(sys.argv) != 3:
        sys.stderr.write("usage: account_wipe.py <work_home> <browser_home>\n")
        return 2
    work_home, browser_home = Path(sys.argv[1]), Path(sys.argv[2])
    if not work_home.is_absolute() or not browser_home.is_absolute():
        sys.stderr.write("homes must be absolute paths\n")
        return 2
    try:
        sys.stdout.write(json.dumps(wipe(work_home, browser_home)))
        return 0
    except Exception as exc:  # reported to the workbench, which retries at the next start
        sys.stderr.write(f"error: {exc}\n")
        return 1


if __name__ == "__main__":
    raise SystemExit(main())
