# Adds one MCP server to every Claude client of this user: Claude Code reads
# it over HTTP, the desktop app starts a small relay program instead.
# ENTRY and RELAY (JSON strings) are defined by the lines placed before this
# script; the server's name is the first argument and "add" or "remove" the
# second.
import json
import os
import sys
import tempfile
from pathlib import Path


def data_root(home):
    # Environments whose components predate the current names keep the data
    # under the former one until their next update moves it.
    current = home / ".local/share/workbench"
    former = home / ".local/share/cage"
    return former if not os.path.lexists(current) and former.is_dir() else current


def profile_files(home):
    files = [home / ".claude.json"]
    accounts = data_root(home) / "claude-accounts"
    files += [d / ".claude.json" for d in sorted(accounts.glob("*/config")) if d.is_dir()]
    desktops = home / ".local/share/desktop-profiles"
    files += [d / ".claude.json" for d in sorted(desktops.glob("*/code")) if d.is_dir()]
    return files


def desktop_config_dirs(home):
    dirs = []
    default = home / ".config/Claude"
    if default.is_dir():
        dirs.append(default)
    desktops = home / ".local/share/desktop-profiles"
    dirs += [d for d in sorted(desktops.glob("*/data")) if d.is_dir()]
    return dirs


MISSING = object()


def write_private(path, text, mode=0o600, *, original=None):
    """Replaces path in one step; returns whether its content changed.

    original is the content the caller read (MISSING: no file): when the
    client rewrote the file meanwhile, nothing is written and OSError says so.
    """
    try:
        current = path.read_bytes()
    except FileNotFoundError:
        current = MISSING
    if original is not None and current != original:
        raise OSError("client settings changed during synchronization")
    if current == text.encode("utf-8"):
        return False
    path.parent.mkdir(parents=True, exist_ok=True)
    handle, temporary = tempfile.mkstemp(dir=path.parent, prefix="." + path.name + ".")
    try:
        with os.fdopen(handle, "w", encoding="utf-8") as output:
            output.write(text)
        os.chmod(temporary, mode)
        if original is MISSING:
            # Install only if the client has not created its own settings meanwhile.
            os.link(temporary, path)
            os.unlink(temporary)
        else:
            if original is not None and path.read_bytes() != original:
                raise OSError("client settings changed during synchronization")
            os.replace(temporary, path)
    except BaseException:
        if os.path.lexists(temporary):
            os.unlink(temporary)
        raise
    return True


def add_server(path, name, entry, ours):
    """Adds the entry to a client's configuration; returns whether it wrote.

    ours tells whether an existing entry of this name is one written here, as
    opposed to the user's own server, which is kept.
    """
    try:
        data = json.loads(path.read_text(encoding="utf-8"))
    except FileNotFoundError:
        data = {}
    except ValueError:
        # The client may be part-way through rewriting it; the next start retries.
        return False
    if not isinstance(data, dict):
        return False
    servers = data.get("mcpServers")
    if not isinstance(servers, dict):
        servers = {}
    current = servers.get(name)
    if current == entry or (current is not None and not ours(current)):
        return False
    servers[name] = entry
    data["mcpServers"] = servers
    mode = path.stat().st_mode & 0o777 if path.exists() else 0o600
    return write_private(path, json.dumps(data, indent=2), mode)


def remove_server(path, name, ours):
    """Removes the entry written here from a client's configuration."""
    try:
        data = json.loads(path.read_text(encoding="utf-8"))
    except (FileNotFoundError, ValueError):
        return False
    servers = data.get("mcpServers") if isinstance(data, dict) else None
    if not isinstance(servers, dict) or name not in servers or not ours(servers[name]):
        return False
    del servers[name]
    if not servers:
        del data["mcpServers"]
    return write_private(path, json.dumps(data, indent=2), path.stat().st_mode & 0o777)


def relay_files(home, name):
    return home / ".local/share/mcp-relay/relay.py", home / ".config/mcp-relay" / (name + ".json")


def host_mode_state_file(home):
    return home / ".config/mcp-relay/host-mode.json"


def read_managed_rules(state_path):
    """The permission rules this script added, by settings file.

    Earlier versions recorded only the files where they added the Bash deny
    ({"managed": [...]}); those own exactly that rule.
    """
    try:
        state = json.loads(state_path.read_text(encoding="utf-8"))
    except FileNotFoundError:
        return {}
    except ValueError:
        raise ValueError("Host mode journal is unreadable; retry permission cleanup") from None
    if not isinstance(state, dict):
        raise ValueError("Host mode journal is invalid")
    rules = {}
    for path in state.get("managed", []):
        if isinstance(path, str) and path:
            rules[path] = {"deny": ["Bash"]}
    recorded = state.get("rules", {})
    if isinstance(recorded, dict):
        for path, owned in recorded.items():
            if isinstance(path, str) and isinstance(owned, dict):
                rules[path] = {kind: [rule for rule in owned[kind] if isinstance(rule, str)]
                               for kind in ("allow", "deny") if isinstance(owned.get(kind), list)}
    return rules


def save_managed_rules(path, rules):
    if rules:
        write_private(path, json.dumps({"rules": rules}, sort_keys=True))
    else:
        path.unlink(missing_ok=True)


def update_rules(path, desired, records, state_path):
    """Brings the rules this script owns in path's permissions to desired.

    Rules the user wrote stay: a rule already there is not taken over, and a
    second copy the user added is not removed. Ownership is journaled before
    the settings are written, so an interrupted revoke is retried.
    """
    key = str(path)
    previous = records.get(key, {})
    if not desired and not previous:
        return
    try:
        original = path.read_bytes()
        data = json.loads(original.decode("utf-8"))
    except FileNotFoundError:
        original = MISSING
        data = {}
    except ValueError:
        if previous:
            raise ValueError("Client settings are being written; retry permission cleanup") from None
        return
    permissions = data.get("permissions", {}) if isinstance(data, dict) else None
    if not isinstance(permissions, dict):
        if previous:
            raise ValueError("Cannot clean up invalid client permissions")
        return
    permissions = dict(permissions)
    owned = {}
    pending = {}
    retained_ownership = {}
    for kind in ("allow", "deny"):
        current = permissions.get(kind, [])
        if not isinstance(current, list):
            if previous:
                raise ValueError("Cannot clean up invalid client permission rules")
            return
        wanted = desired.get(kind, [])
        prior = previous.get(kind, [])
        added = [rule for rule in wanted if rule not in current or rule in prior]
        if added:
            owned[kind] = added
        values = list(current)
        retained = set(prior)
        for rule in prior:
            if rule not in wanted and rule in values:
                values.remove(rule)
                if rule in values:
                    # The user added another copy. A retry must not remove it.
                    retained.discard(rule)
        if retained:
            retained_ownership[kind] = sorted(retained)
        if retained or added:
            pending[kind] = sorted(retained.union(added))
        values.extend(rule for rule in wanted if rule not in values)
        if values != current:
            if values:
                permissions[kind] = values
            else:
                permissions.pop(kind, None)

    if permissions != data.get("permissions", {}):
        def journal(ownership):
            if ownership:
                records[key] = ownership
            else:
                records.pop(key, None)
            save_managed_rules(state_path, records)

        if pending != previous:
            journal(pending)
        if permissions:
            data["permissions"] = permissions
        else:
            data.pop("permissions", None)
        mode = path.stat().st_mode & 0o777 if path.exists() else 0o600
        try:
            write_private(path, json.dumps(data, indent=2), mode, original=original)
        except OSError:
            # A failed write contributed no new rules to this client.
            if retained_ownership != pending:
                journal(retained_ownership)
            raise
    if owned:
        records[key] = owned
    else:
        records.pop(key, None)


def configured_server(path, name, expected):
    try:
        data = json.loads(path.read_text(encoding="utf-8"))
    except (FileNotFoundError, ValueError):
        return False
    servers = data.get("mcpServers") if isinstance(data, dict) else None
    return isinstance(servers, dict) and servers.get(name) == expected


def sync_host_mode(home, name, entry, enabled):
    """In host mode, denies Claude Code's own Bash in every profile that uses
    this server, so shell commands go to this computer's tools; otherwise
    takes back only the rules recorded as added here."""
    state = host_mode_state_file(home)
    if not enabled and not state.exists():
        return
    state.parent.mkdir(parents=True, exist_ok=True)
    # A config refresh and a client launch can synchronize at the same time;
    # one that timed out on the host side may still be running here. (The
    # environment is Linux; the unit tests also run where fcntl is missing.)
    try:
        import fcntl
    except ImportError:
        fcntl = None
    descriptor = os.open(state.parent, os.O_RDONLY | os.O_DIRECTORY) if fcntl else None
    try:
        if fcntl:
            fcntl.flock(descriptor, fcntl.LOCK_EX)
        records = read_managed_rules(state)
        for profile in profile_files(home):
            settings = (home / ".claude" if profile.parent == home else profile.parent) / "settings.json"
            # Journals written before the data directory moved name the same
            # account settings through the former one: claim those entries
            # only when it is still the same folder.
            current = home / ".local/share/workbench"
            if settings.is_relative_to(current):
                former = home / ".local/share/cage" / settings.relative_to(current)
                if str(former) in records and former.parent.is_dir() and former.parent.samefile(settings.parent):
                    owned = records.setdefault(str(settings), {})
                    for kind, rules in records.pop(str(former)).items():
                        owned[kind] = list(dict.fromkeys(owned.get(kind, []) + rules))
            desired = {}
            # A user's own server named like this one never gets the deny.
            if enabled and configured_server(profile, name, entry):
                desired["deny"] = ["Bash"]
            update_rules(settings, desired, records, state)
        save_managed_rules(state, {p: rules for p, rules in records.items() if Path(p).is_file()})
    finally:
        if descriptor is not None:
            os.close(descriptor)


def configure(home, name, entry, relay, host_mode=False):
    for file in profile_files(home):
        add_server(file, name, entry, lambda current: isinstance(current, dict) and current.get("url") == entry["url"])
    desktops = desktop_config_dirs(home)
    if desktops:
        program, endpoint = relay_files(home, name)
        write_private(program, relay)
        write_private(endpoint, json.dumps({"url": entry["url"], "headers": entry.get("headers", {})}))
        local = {"command": "/usr/bin/python3", "args": [str(program), str(endpoint)]}
        for desktop in desktops:
            add_server(desktop / "claude_desktop_config.json", name, local, lambda current: isinstance(current, dict) and current.get("args") == local["args"])
    # Last: a settings file being rewritten fails this step for a retry,
    # after every client already has the entry.
    sync_host_mode(home, name, entry, host_mode)


def unconfigure(home, name, entry):
    """Takes back what configure wrote, leaving the user's own servers."""
    for file in profile_files(home):
        remove_server(file, name, lambda current: isinstance(current, dict) and current.get("url") == entry["url"])
    sync_host_mode(home, name, entry, False)
    program, endpoint = relay_files(home, name)
    args = [str(program), str(endpoint)]
    for desktop in desktop_config_dirs(home):
        remove_server(desktop / "claude_desktop_config.json", name, lambda current: isinstance(current, dict) and current.get("args") == args)
    # The endpoint file holds the token; the relay program has no other user.
    for file in (endpoint, program):
        try:
            file.unlink()
        except FileNotFoundError:
            pass
    for directory in (endpoint.parent, program.parent):
        try:
            directory.rmdir()
        except OSError:
            pass


if __name__ == "__main__":
    if sys.argv[2] == "remove":
        unconfigure(Path.home(), sys.argv[1], json.loads(ENTRY))  # noqa: F821
    else:
        configure(Path.home(), sys.argv[1], json.loads(ENTRY), RELAY, bool(globals().get("HOST_MODE", False)))  # noqa: F821
