#!/usr/bin/python3
"""Open external links in the current Linux Desktop's own display and network."""
from contextlib import closing
import json
import os
import re
import shutil
import signal
import socket
import subprocess
import sys
import time
from pathlib import Path
from urllib.parse import parse_qs, urlsplit

LANG_RE = re.compile(r"^[A-Za-z]{2,3}(?:-[A-Za-z0-9]{2,8})*$")
POSIX_LOCALE_RE = re.compile(r"^([A-Za-z]{2,3})_([A-Za-z]{2,3})(?:\.[^@\s]+)?(?:@[^\s]+)?$")
DESKTOP_UPDATE_LOCALE_RE = re.compile(r"^[A-Za-z0-9-]+$")
DESKTOP_UPDATE_OPENER = "/usr/local/bin/xdg-open"


def claude_desktop_update(url):
    if url.scheme != "https" or url.username or url.password or url.port not in (None, 443):
        return False
    if (url.hostname or "").lower() != "code.claude.com" or url.fragment != "update":
        return False
    path = url.path.rstrip("/")
    if path == "/docs/desktop-linux":
        return True
    if path.startswith("/docs/") and path.endswith("/desktop-linux"):
        locale = path[len("/docs/"):-len("/desktop-linux")]
        return bool(DESKTOP_UPDATE_LOCALE_RE.fullmatch(locale))
    return False


def request_workbench(*args):
    # Direct delivery succeeds in the shared network namespace. Account Desktops
    # running in an isolated network namespace cross into PID 1's netns to reach
    # the local workbench event stream, matching account-routes/*/open.
    commands = [
        [DESKTOP_UPDATE_OPENER, *args],
        [
            "sudo", "-n", "nsenter", "--net=/proc/1/ns/net",
            "setpriv", f"--reuid={os.getuid()}", f"--regid={os.getgid()}", "--init-groups",
            DESKTOP_UPDATE_OPENER, *args,
        ],
    ]
    for command in commands:
        try:
            result = subprocess.run(
                command,
                stdin=subprocess.DEVNULL,
                stdout=subprocess.DEVNULL,
                stderr=subprocess.DEVNULL,
                timeout=5,
            )
            if result.returncode == 0:
                return True
        except (OSError, subprocess.SubprocessError):
            continue
    return False


def valid_language(value):
    value = (value or "").strip()
    return value if LANG_RE.match(value) else ""


def language_from_locale(value):
    match = POSIX_LOCALE_RE.match((value or "").strip())
    if not match:
        return ""
    return valid_language(f"{match.group(1).lower()}-{match.group(2).upper()}")


def read_env_file_language(path):
    try:
        for line in Path(path).read_text(encoding="utf-8", errors="replace").splitlines():
            key, sep, val = line.partition("=")
            if sep and key.strip() == "BROWSER_LANG":
                lang = valid_language(val.strip().strip("'\""))
                if lang:
                    return lang
    except OSError:
        pass
    return ""


def resolve_language(env=None, runtime_dir="", env_file="/etc/workbench/browser.env"):
    env = os.environ if env is None else env
    runtime_dir = runtime_dir or env.get("XDG_RUNTIME_DIR", "")
    if runtime_dir:
        try:
            lang = valid_language(Path(runtime_dir, "browser-language").read_text(encoding="utf-8", errors="replace"))
            if lang:
                return lang
        except OSError:
            pass
    for candidate in (
        valid_language(env.get("BROWSER_LANG", "")),
        read_env_file_language(env_file),
        language_from_locale(env.get("LC_ALL", "")),
        language_from_locale(env.get("LANG", "")),
    ):
        if candidate:
            return candidate
    return "en-US"


def native_language(lang):
    locale = os.getenv("LC_ALL") or os.getenv("LANG")
    return lang == "en-US" and language_from_locale(locale) == lang


def save_language_prefs(profile_dir, lang):
    default_dir = Path(profile_dir) / "Default"
    prefs_path = default_dir / "Preferences"
    # Debian Chromium already starts with en-US,en in this locale. Let it
    # initialise a new profile itself, but still repair old single-tag profiles.
    try:
        data = json.loads(prefs_path.read_text(encoding="utf-8"))
    except FileNotFoundError:
        data = {}
    except (OSError, ValueError):
        # Leave recovery of unreadable preferences to Chromium.
        return
    if not isinstance(data, dict):
        return
    intl = data.get("intl")
    if not isinstance(intl, dict):
        intl = {}
        data["intl"] = intl
    # A stock Chromium lists the base language after a regional tag (en-US, en).
    required = list(dict.fromkeys([lang, lang.split("-")[0]]))
    default = native_language(lang)
    changed = False
    for key in ("accept_languages", "selected_languages"):
        current = intl.get(key)
        # Chromium can omit a preference when it matches the default.
        if current is None and default:
            continue
        if isinstance(current, str) and current.split(",")[:len(required)] == required:
            continue
        intl[key] = ",".join(required)
        changed = True
    if not changed:
        return
    default_dir.mkdir(parents=True, exist_ok=True)
    tmp_path = prefs_path.with_name("Preferences.tmp")
    tmp_path.write_text(json.dumps(data), encoding="utf-8")
    os.chmod(tmp_path, 0o600)
    os.replace(tmp_path, prefs_path)


def clean_environment(env=None):
    source = os.environ if env is None else env
    return {k: v for k, v in source.items() if not k.upper().startswith("CAGE_")}


# Chromium keeps WebGL off on Mesa's software driver (llvmpipe). On a display
# without a 3D device these allow it, with compositing and raster in software
# (display-density.mjs, the workbench browser).
SOFTWARE_GL_FLAGS = ["--ignore-gpu-blocklist", "--disable-gpu-compositing", "--disable-gpu-rasterization"]


def display_has_gpu(display, heads_file="/run/gpu-display/heads.json",
                    session_file="/usr/local/libexec/claude-desktop-session"):
    # A GPU output draws with the host's GPU when gpu-display's listing says
    # so. Any other display is a VNC server, with a 3D device only when it
    # was started with a render node.
    number = re.fullmatch(r":(\d+)(?:\.\d+)?", display or "")
    try:
        with open(heads_file, encoding="utf-8") as f:
            listing = json.load(f)
        if number and any(str(head.get("display")) == number.group(1) for head in listing.get("heads", [])):
            return listing.get("accelerated") is not False
    except (OSError, ValueError, AttributeError, TypeError):
        pass
    try:
        with open(session_file, encoding="utf-8") as f:
            return re.search(r"\s-rendernode\s", f.read()) is not None
    except OSError:
        return False


def browser_flags(profile_dir, lang):
    # This is an interactive browser without a debugging transport. Keep
    # Chromium's own Blink defaults and isolate the account and network.
    flags = [
        "--user-data-dir=" + str(profile_dir),
        "--webrtc-ip-handling-policy=default_public_interface_only",
        # CAGE_PROFILE_BROWSER_FLAGS
    ]
    if not native_language(lang):
        flags.append("--lang=" + lang)
    # A renderer chosen in the environment profile, or WebGL turned off
    # there, is left as chosen.
    chosen = any(re.match(r"--(?:use-gl=|use-angle=|disable-webgl$|disable-3d-apis$)", flag) for flag in flags)
    if not chosen and not display_has_gpu(os.environ.get("DISPLAY")):
        flags += SOFTWARE_GL_FLAGS
    return flags


def sign_in(url):
    if url.scheme != "https" or url.username or url.password or url.port not in (None, 443):
        return False
    path = url.path.removeprefix("/cai/")
    if not path.startswith("/"):
        path = "/" + path
    official = {"claude.ai", "claude.com", "platform.claude.com", "platform.anthropic.com", "console.anthropic.com"}
    if url.hostname in official:
        roots = ("/login", "/auth", "/oauth", "/sso", "/sso-callback", "/magic-link", "/desktop/authorize", "/desktop/callback", "/api/auth")
        return any(path == root or path.startswith(root + "/") for root in roots)
    provider = ((url.hostname == "api.workos.com" and path.startswith("/sso/")) or
                (url.hostname == "accounts.google.com" and path.startswith("/o/oauth2/")))
    redirects = parse_qs(url.query, keep_blank_values=True).get("redirect_uri", [])
    if not provider or len(redirects) != 1:
        return False
    try:
        callback = urlsplit(redirects[0])
        return (callback.scheme == "https" and not callback.username and not callback.password
                and callback.port in (None, 443) and callback.hostname in official)
    except ValueError:
        return False


MAX_ADDRESS = 8192
# Shown in the terminal when a page for an account cannot open: there is no
# other browser it may use, as that would leave the account's route.
ACCOUNT_BROWSER_CLOSED = "在账号浏览器中打开页面失败，原因是账号浏览器没有运行。解决建议：在账号卡片点「账号浏览器」后重试。"
# Shown when the account's browser, started for the waiting page, failed.
ACCOUNT_BROWSER_START_FAILED = "在账号浏览器中打开页面失败，原因是账号浏览器没能启动。解决建议：在账号卡片点「账号浏览器」，按提示处理后重新授权。"
# account_opener's result for ACCOUNT_BROWSER_START_FAILED; the process exits 1.
BROWSER_START_FAILED = 3


def browser_address(address):
    if len(address.encode("utf-8")) > MAX_ADDRESS or any(c.isspace() or ord(c) < 32 for c in address):
        raise ValueError("invalid browser address")
    if address in ("", "about:blank"):
        return address
    url = urlsplit(address)
    if url.scheme not in ("http", "https") or not url.hostname or url.username is not None or url.password is not None:
        raise ValueError("invalid browser address")
    return address


def send_account_address(path, address, login_id="", action="open"):
    with socket.socket(socket.AF_UNIX, socket.SOCK_STREAM) as connection:
        connection.settimeout(5)
        connection.connect(str(path))
        data = browser_address(address).encode("utf-8")
        if login_id:
            data = (login_id + "\0" + action + "\0").encode("ascii") + data
        connection.sendall(data)
        connection.shutdown(socket.SHUT_WR)
        return 0 if connection.recv(1) == b"1" else 1


def browser_failure_time(account):
    # linux-account-desktop.sh marks a failed start of this account's browser
    # in its profile (a failed unit loses its runtime directory). Only a new
    # mark counts, even one made while request_workbench was running.
    marker = Path.home() / ".local/share/desktop-profiles" / account / "browser-start.failed"
    try:
        return marker.stat().st_mtime_ns
    except FileNotFoundError:
        return None


def account_opener(args):
    if len(args) < 2 or not re.fullmatch(r"[a-f0-9]{24}", args[0]):
        return 2
    account, *args = args
    login_id = ""
    if args[0] == "--login-id":
        if len(args) < 3 or not re.fullmatch(r"[a-f0-9]{24}", args[1]):
            return 2
        login_id = args[1]
        args = args[2:]
    if len(args) != 1:
        return 2
    # The interactive CLI also inherits xdg-open for project files and
    # installed application protocols. Leave those to the system opener.
    if not login_id and not args[0].startswith(("-", "http://", "https://", "about:")):
        os.execv(DESKTOP_UPDATE_OPENER, [DESKTOP_UPDATE_OPENER, args[0]])
    path = Path("/run", "desktop-" + account, "account-browser.sock")
    if args[0] in ("--finish-login", "--resume-login"):
        if not login_id:
            return 2
        if args[0] == "--finish-login" and not path.exists():
            return 0
        return send_account_address(path, "", login_id, args[0])
    data = sys.stdin.buffer.read(MAX_ADDRESS + 1).decode("utf-8") if args[0] == "--stdin" else args[0]
    # The host has already started a browser for explicit logins and stdin
    # opens. An interactive /login can outlive that browser by hours.
    if args[0] != "--stdin" and (not path.exists() or not login_id and sign_in(urlsplit(data))):
        browser_address(data)
        previous_failure = browser_failure_time(account)
        requested = request_workbench("--account-id", account, "--account-browser")
        if requested and not path.exists():
            deadline = time.monotonic() + 45
            while not path.exists() and time.monotonic() < deadline:
                failure = browser_failure_time(account)
                if failure is not None and failure != previous_failure:
                    return BROWSER_START_FAILED
                time.sleep(0.1)
    return send_account_address(path, data, login_id)


def close_browser_windows(children):
    # Closing a top-level window lets Chromium flush cookies on normal exit.
    # The same display can also contain Electron and other applications.
    from Xlib import X, display, error, protocol
    try:
        with closing(display.Display()) as connection:
            root = connection.screen().root
            clients = root.get_full_property(connection.intern_atom("_NET_CLIENT_LIST"), X.AnyPropertyType)
            windows = ([connection.create_resource_object("window", wid) for wid in clients.value]
                       if clients else root.query_tree().children)
            pids = {child.pid for child in children}
            wm_pid = connection.intern_atom("_NET_WM_PID")
            protocols = connection.intern_atom("WM_PROTOCOLS")
            close = connection.intern_atom("WM_DELETE_WINDOW")
            for window in windows:
                try:
                    owner = window.get_full_property(wm_pid, X.AnyPropertyType)
                    if owner and owner.value[0] in pids and close in (window.get_wm_protocols() or []):
                        window.send_event(protocol.event.ClientMessage(
                            window=window, client_type=protocols, data=(32, [close, X.CurrentTime, 0, 0, 0])))
                except error.BadWindow:
                    continue
            connection.sync()
    except (error.DisplayError, error.ConnectionClosedError):
        pass


def browser_result(children):
    """The session's result once its browser ended: 128 and the signal that
    ended it, as a shell reports one, so the workbench can say so; 0 for a
    browser that was closed."""
    for child in children:
        if child.returncode is not None and child.returncode < 0 and child.returncode != -signal.SIGTERM:
            return 128 - child.returncode
    return 0


def serve_account_browser(browser_only):
    # This process inherits the selected Desktop display, keyring and network
    # namespace. Only its workspace user can reach this filesystem socket.
    runtime = Path(os.environ["XDG_RUNTIME_DIR"])
    profile = Path.home() / ".config/chromium"
    browser = shutil.which("chromium") or shutil.which("google-chrome-stable")
    if not browser:
        return 1
    lang = resolve_language(os.environ, str(runtime))
    env = clean_environment()
    env.pop("CLAUDE_CONFIG_DIR", None)
    flags = browser_flags(profile, lang)
    children = []

    def open_address(address):
        nonlocal children
        address = browser_address(address)
        children = [child for child in children if child.poll() is None]
        if not children:
            save_language_prefs(profile, lang)
        elif not address and browser_only:
            return
        child = subprocess.Popen(
            [browser, *flags, address or "about:blank"], env=env,
            stdin=subprocess.DEVNULL, stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL,
        )
        # Chromium normally forwards a new tab to its profile's existing
        # process and exits. Report an immediate startup or forwarding error.
        try:
            code = child.wait(timeout=0.5)
        except subprocess.TimeoutExpired:
            children.append(child)
        else:
            if code:
                raise OSError("browser could not open the page")

    # Only an explicit Code login may be resumed. Never write its URL to a
    # workbench event, profile metadata or log. The CLI releases it on exit.
    pending = {}

    def handle_request(message):
        if "\0" not in message:
            open_address(message)
            return
        key, action, address = message.split("\0", 2)
        if not re.fullmatch("[a-f0-9]{24}", key):
            raise ValueError("invalid login")
        if action == "--finish-login":
            pending.pop(key, None)
            return
        if action == "--resume-login":
            if key not in pending:
                raise ValueError("login unavailable")
            address = pending[key][0]
        elif action != "open":
            raise ValueError("invalid browser request")
        elif sign_in(urlsplit(address)):
            # Both BROWSER and xdg-open can be invoked for one request.
            if key in pending and pending[key][0] == address:
                return
            open_address(address)
            pending[key] = (address, time.monotonic() + 900)
            return
        open_address(address)

    def stop(_signum, _frame):
        raise SystemExit(0)

    # The marker says a window of this browser is open, apart from Desktop in
    # the same unit. The controller reads it for the account card; the
    # environment's watcher wakes it on each change.
    window = runtime / "browser-window"
    shown = False

    def show_window_state():
        nonlocal shown
        alive = any(child.poll() is None for child in children)
        if alive != shown:
            if alive:
                window.touch()
            else:
                window.unlink(missing_ok=True)
            shown = alive

    result = 0
    path = runtime / "account-browser.sock"
    with socket.socket(socket.AF_UNIX, socket.SOCK_STREAM) as server:
        server.bind(str(path))
        try:
            path.chmod(0o600)
            server.listen(8)
            server.settimeout(0.5)
            signal.signal(signal.SIGTERM, stop)
            if browser_only:
                open_address("")
            while not browser_only or any(child.poll() is None for child in children):
                show_window_state()
                for key, (_, deadline) in list(pending.items()):
                    if deadline <= time.monotonic():
                        del pending[key]
                try:
                    connection, _ = server.accept()
                except TimeoutError:
                    continue
                with connection:
                    connection.settimeout(2)
                    try:
                        with connection.makefile("rb") as incoming:
                            handle_request(incoming.read(MAX_ADDRESS + 64).decode("utf-8"))
                        connection.sendall(b"1")
                    except (OSError, ValueError):
                        # A failed open closes this request without exposing its URL.
                        pass
            result = browser_result(children)
        finally:
            signal.signal(signal.SIGTERM, signal.SIG_IGN)
            path.unlink(missing_ok=True)
            window.unlink(missing_ok=True)
            running = [child for child in children if child.poll() is None]
            if running:
                try:
                    close_browser_windows(running)
                    deadline = time.monotonic() + 3
                    for child in running:
                        child.wait(timeout=max(0, deadline - time.monotonic()))
                except (OSError, ImportError, subprocess.TimeoutExpired):
                    pass
                finally:
                    for child in running:
                        if child.poll() is None:
                            child.terminate()
                    deadline = time.monotonic() + 2
                    for child in running:
                        try:
                            child.wait(timeout=max(0, deadline - time.monotonic()))
                        except subprocess.TimeoutExpired:
                            break
    return result


def main(address):
    if len(address) > 8192 or any(ord(c) < 32 for c in address):
        return 2
    url = urlsplit(address)
    if url.scheme not in ("http", "https") or not url.hostname:
        return 2
    if claude_desktop_update(url) and request_workbench("--desktop-update"):
        return 0
    browser = shutil.which("chromium") or shutil.which("google-chrome-stable")
    if not browser:
        return 1
    temporary = os.environ["XDG_RUNTIME_DIR"]
    lang = resolve_language(os.environ, temporary)
    env = clean_environment(os.environ)
    regular = Path.home() / ".config/chromium"
    if Path(temporary, "account-browser").is_file():
        return send_account_address(Path(temporary, "account-browser.sock"), address)
    try:
        save_language_prefs(regular, lang)
    except OSError:
        pass
    os.execve(browser, [browser, *browser_flags(regular, lang), address], env)


if __name__ == "__main__":
    try:
        args = sys.argv[1:]
        if len(args) == 2 and args[0] == "--serve" and args[1] in ("browser", "start"):
            sys.exit(serve_account_browser(args[1] == "browser"))
        if args and args[0] == "--account-id":
            result = account_opener(args[1:])
            if result == 1:
                print(ACCOUNT_BROWSER_CLOSED, file=sys.stderr)
            elif result == BROWSER_START_FAILED:
                print(ACCOUNT_BROWSER_START_FAILED, file=sys.stderr)
                result = 1
            sys.exit(result)
        sys.exit(main(args[0]) if len(args) == 1 else 2)
    except (OSError, ValueError):
        if len(sys.argv) > 1 and sys.argv[1] == "--account-id":
            print(ACCOUNT_BROWSER_CLOSED, file=sys.stderr)
        sys.exit(1)
