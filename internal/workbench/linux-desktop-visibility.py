import fcntl
import json
import os
import select
import signal
import subprocess
import sys
import tempfile
import time
from pathlib import Path

def package_file(exe, package):
    """Whether exe is a file of the installed package, wherever a release
    of the package puts it."""
    info = Path('/var/lib/dpkg/info')
    for listing in [info / f'{package}.list', *info.glob(f'{package}:*.list')]:
        try:
            with listing.open(encoding='utf-8', errors='replace') as f:
                for line in f:
                    line = line.rstrip('\n')
                    if line == exe or (os.path.basename(line) == os.path.basename(exe) and os.path.realpath(line) == exe):
                        return True
        except OSError:
            continue
    return False


def desktop_program(exe):
    """Whether exe is the program of the claude-desktop package."""
    return exe == '/usr/lib/claude-desktop/claude-desktop' or package_file(exe, 'claude-desktop')


def browser_program(exe):
    """Whether exe is the account browser: Chromium, or Chrome where
    Chromium is missing (desktop-auth-browser.py)."""
    return (exe == '/usr/lib/chromium/chromium' or package_file(exe, 'chromium')
            or package_file(exe, 'google-chrome-stable'))


def owner(window, pid_atom, program):
    from Xlib import X
    prop = window.get_full_property(pid_atom, X.AnyPropertyType)
    if prop is None or len(prop.value) != 1:
        return None
    pid = int(prop.value[0])
    try:
        if not program(str(Path(f'/proc/{pid}/exe').resolve())):
            return None
        fields = Path(f'/proc/{pid}/stat').read_text().split(') ', 1)[1].split()
        return [pid, fields[19]]
    except (OSError, ValueError):
        return None


def visibility(show, runtime=None):
    # With a runtime folder: the account browser's own display
    # (/run/desktop-<id>), only while it runs without Desktop.
    browser = runtime is not None
    runtime = runtime or Path('/run/desktop-session')
    if not runtime.is_dir():
        return
    if browser and not (runtime / 'browser-only').exists():
        return
    # Startup and legacy unmanaged sessions must remain viewable before the
    # managed session is ready. Previously hidden windows can always restore.
    if not browser and not (runtime / 'keyring-ready').exists() and not (runtime / 'hidden-windows.json').exists():
        return
    from Xlib import X, display, error, protocol
    program = browser_program if browser else desktop_program
    number = (runtime / 'display').read_text().strip() if browser else '78'
    os.environ.update(DISPLAY=':' + number, XAUTHORITY=str(runtime / 'Xauthority'))
    os.umask(0o077)
    with (runtime / 'visibility.lock').open('a') as lock:
        fcntl.flock(lock, fcntl.LOCK_EX)
        connection = display.Display()
        try:
            root = connection.screen().root
            pid_atom = connection.intern_atom('_NET_WM_PID')
            saved_file = runtime / 'hidden-windows.json'
            saved = json.loads(saved_file.read_text()) if saved_file.exists() else {'windows': {}, 'active': 0}
            if show:
                mapped = []
                for key, identity in saved['windows'].items():
                    window = connection.create_resource_object('window', int(key))
                    try:
                        if owner(window, pid_atom, program) != identity:
                            continue
                        window.map()
                        mapped.append(window.id)
                    except error.XError:
                        continue
                connection.sync()
                target = saved['active'] if saved['active'] in mapped else (mapped[-1] if mapped else 0)
                if target:
                    root.send_event(protocol.event.ClientMessage(window=target, client_type=connection.intern_atom('_NET_ACTIVE_WINDOW'),
                                    data=(32, [2, X.CurrentTime, 0, 0, 0])),
                                    event_mask=X.SubstructureRedirectMask | X.SubstructureNotifyMask)
                    connection.sync()
                saved_file.unlink(missing_ok=True)
                return
            clients = root.get_full_property(connection.intern_atom('_NET_CLIENT_LIST'), X.AnyPropertyType)
            active = root.get_full_property(connection.intern_atom('_NET_ACTIVE_WINDOW'), X.AnyPropertyType)
            windows = []
            for wid in clients.value if clients is not None else []:
                window = connection.create_resource_object('window', int(wid))
                try:
                    identity = owner(window, pid_atom, program)
                    if identity is None or window.get_attributes().map_state != X.IsViewable:
                        continue
                    saved['windows'][str(window.id)] = identity
                    windows.append(window)
                except error.XError:
                    continue
            if not windows:
                return
            if active is not None and len(active.value) == 1 and str(int(active.value[0])) in saved['windows']:
                saved['active'] = int(active.value[0])
            # Save the owned windows before withdrawing them from the window manager.
            # Their IDs disappear from _NET_CLIENT_LIST while they are hidden.
            with tempfile.NamedTemporaryFile(mode='w', dir=runtime, prefix='hidden-windows-', delete=False) as pending:
                json.dump(saved, pending)
            Path(pending.name).replace(saved_file)
            for window in windows:
                try:
                    if owner(window, pid_atom, program) != saved['windows'][str(window.id)]:
                        continue
                    if browser:
                        # IconicState (ICCCM): the window manager minimizes the
                        # browser window, so the browser can treat its pages as
                        # hidden and stop painting them. Unmapped, it would not.
                        root.send_event(protocol.event.ClientMessage(window=window, client_type=connection.intern_atom('WM_CHANGE_STATE'),
                                        data=(32, [3, 0, 0, 0, 0])),
                                        event_mask=X.SubstructureRedirectMask | X.SubstructureNotifyMask)
                    else:
                        window.unmap()
                except error.XError:
                    continue
            connection.sync()
        finally:
            connection.close()


def topmost(connection, program):
    """The program's window nearest the viewer, a minimized one too. None
    while it has none: a window its program hid is not listed."""
    from Xlib import X, error
    root = connection.screen().root
    pid_atom = connection.intern_atom('_NET_WM_PID')
    for name in ('_NET_CLIENT_LIST_STACKING', '_NET_CLIENT_LIST'):
        clients = root.get_full_property(connection.intern_atom(name), X.AnyPropertyType)
        if clients is not None:
            break
    for wid in reversed(clients.value if clients is not None else []):
        window = connection.create_resource_object('window', int(wid))
        try:
            if owner(window, pid_atom, program) is not None:
                return window
        except error.XError:
            continue
    return None


def in_front(connection, program):
    """Whether the program has the focus, itself or through a dialog, which
    another program can show for it (the portal's file chooser)."""
    from Xlib import X, error
    pid_atom = connection.intern_atom('_NET_WM_PID')
    active = connection.screen().root.get_full_property(connection.intern_atom('_NET_ACTIVE_WINDOW'), X.AnyPropertyType)
    window = None
    if active is not None and len(active.value) == 1 and active.value[0]:
        window = connection.create_resource_object('window', int(active.value[0]))
    try:
        for _ in range(4):
            if window is None:
                return False
            if owner(window, pid_atom, program) is not None:
                return True
            window = window.get_wm_transient_for()
    except error.XError:
        pass
    return False


def places(runtime, profile):
    """Where a Desktop runs and keeps its data, and its home: a numbered one,
    or without them the default one. Chooses its display."""
    number = (runtime / 'display').read_text().strip() if runtime else '78'
    runtime = runtime or Path('/run/desktop-session')
    os.environ.update(DISPLAY=':' + number, XAUTHORITY=str(runtime / 'Xauthority'))
    if profile:
        return runtime, profile / 'data', profile / 'home'
    return runtime, Path.home() / '.config/Claude', Path.home()


def running_desktop(data):
    """The program of the running Desktop that holds the data, or None."""
    try:
        pid = os.readlink(data / 'SingletonLock').rpartition('-')[2]
        exe = str(Path('/proc', pid, 'exe').resolve())
    except OSError:
        return None
    return exe if pid.isdigit() and desktop_program(exe) else None


def start_again(runtime, data, home):
    """Claude Desktop only hides its window when it is closed there. A second
    start on the same data hands over to the running one, which shows its
    window again, and ends; a sign-in returns to it the same way
    (claude-open). None where no running Desktop holds the data: the second
    start would become a Desktop of its own."""
    exe = running_desktop(data)
    if exe is None:
        return None
    env = {'HOME': str(home), 'PATH': '/usr/local/bin:/usr/bin:/bin', 'XDG_RUNTIME_DIR': str(runtime),
           'DISPLAY': os.environ['DISPLAY'], 'XAUTHORITY': os.environ['XAUTHORITY']}
    try:
        env['DBUS_SESSION_BUS_ADDRESS'] = (runtime / 'bus-address').read_text().strip()
    except OSError:
        pass
    return subprocess.Popen([exe, f'--user-data-dir={data}'], env=env, cwd=home, start_new_session=True,
                            stdin=subprocess.DEVNULL, stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)


def window_hidden(runtime=None, profile=None):
    """Whether a running Desktop shows no window, as once its window was
    closed there (Ctrl+W). Only looks. A window put away while nobody views
    the display (visibility) is there, and so is one on its way."""
    from Xlib import X, display, error
    runtime, data, _ = places(runtime, profile)
    connection = display.Display()
    try:
        for _ in range(5):
            if (runtime / 'hidden-windows.json').exists():
                return False
            try:
                window = topmost(connection, desktop_program)
                if window is not None and window.get_attributes().map_state == X.IsViewable:
                    return False
            except error.XError:
                pass
            time.sleep(.1)
        return running_desktop(data) is not None
    finally:
        connection.close()


def bring_forward(name, runtime=None, profile=None):
    """Bring Desktop ('desktop') or its account's browser ('browser') to the
    front of the display they share, which either fills. Without a runtime
    folder: the default Desktop, alone on its display. Returns 'front';
    'absent' where the program shows no window; 'behind' where the window
    manager did not confirm it."""
    from Xlib import X, display, protocol
    program = desktop_program if name == 'desktop' else browser_program
    if runtime is None:
        visibility(True)
    runtime, data, home = places(runtime, profile)
    connection = display.Display()
    second = None
    try:
        root = connection.screen().root
        window = topmost(connection, program)
        if window is None and name == 'desktop':
            second = start_again(runtime, data, home)
            deadline = time.monotonic() + 10
            while window is None and time.monotonic() < deadline:
                time.sleep(.1)
                window = topmost(connection, program)
        if window is None:
            return 'absent'
        # Subscribe before asking: the window manager can clear the active
        # window for a moment between the old focus and the new one.
        root.change_attributes(event_mask=X.PropertyChangeMask)
        root.send_event(protocol.event.ClientMessage(window=window, client_type=connection.intern_atom('_NET_ACTIVE_WINDOW'),
                        data=(32, [2, X.CurrentTime, 0, 0, 0])),
                        event_mask=X.SubstructureRedirectMask | X.SubstructureNotifyMask)
        deadline = time.monotonic() + 3
        while not in_front(connection, program):
            remaining = deadline - time.monotonic()
            if remaining <= 0 or not connection.pending_events() and not select.select([connection], [], [], remaining)[0]:
                return 'behind'
            for _ in range(connection.pending_events()):
                connection.next_event()
        return 'front'
    finally:
        connection.close()
        if second is not None:
            # Left alone, a second start takes the place of a Desktop that
            # does not answer it within 20 s.
            try:
                second.wait(timeout=3)
            except subprocess.TimeoutExpired:
                os.killpg(second.pid, signal.SIGKILL)
                second.wait()


if __name__ == '__main__':
    if sys.argv[1] in ('desktop', 'browser'):
        print(bring_forward(sys.argv[1], *map(Path, sys.argv[2:])))
    elif sys.argv[1] == 'hidden':
        print('hidden' if window_hidden(*map(Path, sys.argv[2:])) else 'shown')
    else:
        visibility(sys.argv[1] == 'true', Path(sys.argv[2]) if len(sys.argv) > 2 else None)
