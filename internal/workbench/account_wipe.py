"""Sign-ins the environment keeps, cleared after a keyless password reset or
after the account is deleted.

Cleared: Claude Code logins (every account), Claude Desktop logins and the
keyrings sealed with the old account key (plugin desktop applications' too),
the browser's site cookies and saved logins, the account browsers' login
jars, and the Tailscale node's sign-in. Kept: conversation history,
bookmarks and history, settings, the projects, the environment itself.

Only main() names the real homes. Nothing follows a symbolic link, and every
path stays inside the home it belongs to. Prints one JSON line.
"""
import json
import os
from pathlib import Path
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
CLAUDE_CONFIG_KEYS = ("oauthAccount", "primaryApiKey")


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
        except FileNotFoundError:
            return True
    return True


def remove(path: Path, root: Path, removed: list):
    if not inside(path, root):
        return
    try:
        info = path.lstat()
    except FileNotFoundError:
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


def clear_claude_code(home: Path, removed: list):
    roots = [home / ".claude", home / ".claude-accounts",
             home / ".local" / "share" / "workbench" / "claude-accounts",
             home / ".local" / "share" / "cage" / "claude-accounts",
             home / ".local" / "share" / "desktop-profiles"]
    configs = [home / ".claude.json"]
    for root in roots:
        if not root.is_dir() or not inside(root, home):
            continue
        for folder in walk_dirs(root, 3):
            remove(folder / ".credentials.json", home, removed)
            configs.append(folder / ".claude.json")
    for config in configs:
        strip_claude_config(config, home, removed)


def strip_claude_config(path: Path, home: Path, removed: list):
    """The signed-in account in a Claude Code config file; the rest stays
    (its projects, trust and settings)."""
    if not inside(path, home) or not path.is_file():
        return
    try:
        data = json.loads(path.read_text(encoding="utf-8"))
    except (OSError, ValueError):
        return
    if not isinstance(data, dict) or not any(key in data for key in CLAUDE_CONFIG_KEYS):
        return
    for key in CLAUDE_CONFIG_KEYS:
        data.pop(key, None)
    info = path.stat()
    temporary = path.with_name(path.name + ".account-wipe")
    temporary.write_text(json.dumps(data, ensure_ascii=False, indent=2), encoding="utf-8")
    os.chmod(temporary, stat.S_IMODE(info.st_mode))
    if hasattr(os, "geteuid") and os.geteuid() == 0:
        os.chown(temporary, info.st_uid, info.st_gid)
    os.replace(temporary, path)
    removed.append(str(path) + "#account")


def clear_desktop(home: Path, removed: list):
    # The keyrings are sealed with the old account key: the new one cannot
    # open them, and the Desktop would not start with them in place.
    remove(home / ".local" / "share" / "keyrings", home, removed)
    clear_profiles(home / ".config" / "Claude", home, removed)
    profiles = home / ".local" / "share" / "desktop-profiles"
    if profiles.is_dir() and inside(profiles, home):
        for entry in sorted(profiles.iterdir()):
            if entry.is_dir() and not entry.is_symlink():
                remove(entry / "home" / ".local" / "share" / "keyrings", home, removed)
                clear_profiles(entry / "data", home, removed)
                clear_profiles(entry / "home" / ".config", home, removed)


def clear_desktop_apps(home: Path, removed: list):
    """A plugin desktop application keeps its own keyring, sealed with the
    old account key as well: it would not start with it in place. What else
    the application keeps stays."""
    apps = home / ".local" / "share" / "desktop-apps"
    if apps.is_dir() and inside(apps, home):
        for entry in sorted(apps.iterdir()):
            if entry.is_dir() and not entry.is_symlink():
                remove(entry / "keyring", home, removed)


def clear_browser(browser_home: Path, removed: list):
    clear_profiles(browser_home / "profile", browser_home, removed)
    # Account sign-in jars and phone browsers hold sign-ins only.
    remove(browser_home / "LoginProfiles", browser_home, removed)
    remove(browser_home / "phone-profiles", browser_home, removed)


def clear_tailnet(home: Path, removed: list):
    for folder in ("tailnet", "cage-tailnet"):
        remove(home / ".config" / folder / "tailscaled.state", home, removed)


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
            handle = os.open(lock, os.O_RDONLY | getattr(os, "O_NOFOLLOW", 0))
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


def stop_claude(home: Path):
    """Claude Code processes of the environment user write their login back."""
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
        if comm == "claude" or b"@anthropic-ai/claude-code/" in cmdline:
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
        stop_claude(work_home)
    clear_claude_code(work_home, removed)
    clear_desktop(work_home, removed)
    clear_desktop_apps(work_home, removed)
    clear_browser(browser_home, removed)
    clear_tailnet(work_home, removed)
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
