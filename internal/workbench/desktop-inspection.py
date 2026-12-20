"""Read only public identity notifications from the local Desktop process."""
import json
import re
import subprocess
from pathlib import Path

identifier = re.compile(r"[0-9a-f]{24}")
home = Path.home()
base = home / ".local/share/desktop-profiles"
# A Desktop opened before the environment's components were updated keeps
# running under the unit name of that time until it is closed.
legacy = "cage-claude-desktop.service"
units = subprocess.check_output([
    "systemctl", "show", "--property=Id,ActiveState,MainPID,Result,ExecMainStatus,InvocationID,ActiveEnterTimestampMonotonic,ExecStart", "desktop-*.service", legacy
], text=True)
running = {}
crashed = {}


def crash(values):
    """How a window that had opened ended by itself, or None. One that did not
    open is the opening's own failure, and one that took too long to close was
    closed."""
    if values.get("ActiveState") != "failed" or values.get("ActiveEnterTimestampMonotonic", "0") == "0":
        return None
    reason, status = values.get("Result", ""), values.get("ExecMainStatus", "")
    if reason not in ("exit-code", "signal", "core-dump", "oom-kill"):
        return None
    memory = 0
    if reason == "oom-kill":
        try:
            with open("/proc/meminfo") as info:
                memory = int(next(line.split()[1] for line in info if line.startswith("MemTotal:"))) // 1024
        except (OSError, StopIteration, ValueError, IndexError):
            pass
    return {
        "failure_id": values.get("InvocationID", ""), "failure_reason": reason,
        "failure_status": int(status) if status.isdigit() else 0, "memory_mib": memory,
        # The last argument of linux-account-desktop.sh's session is what it opened.
        "browser": " browser ; ignore_errors=" in values.get("ExecStart", ""),
    }


for unit in units.strip().split("\n\n"):
    values = dict(line.split("=", 1) for line in unit.splitlines() if "=" in line)
    if values.get("ActiveState") == "active":
        running["desktop-session.service" if values["Id"] == legacy else values["Id"]] = int(values["MainPID"])
    elif failure := crash(values):
        crashed[values["Id"]] = failure
result = {}
def inspect(instance, runtime, unit):
    active = unit in running
    result[instance] = {"running": active, "generation": running.get(unit, 0)}
    if unit in crashed:
        result[instance]["crash"] = crashed[unit]
    if active:
        result[instance]["browser_only"] = Path("/run", runtime, "browser-only").is_file()
        # A window of the account's own browser is open (desktop-auth-browser.py).
        result[instance]["browser_running"] = Path("/run", runtime, "browser-window").is_file()
        try:
            with Path("/run", runtime, "account.json").open() as status:
                observation = json.loads(status.read(4096))
        except (FileNotFoundError, ValueError):
            return
        if isinstance(observation, dict):
            result[instance]["identity"] = observation

if (home / ".config/Claude").is_dir() or "desktop-session.service" in running:
    inspect("default", "desktop-session", "desktop-session.service")
if base.is_dir():
    for folder in base.iterdir():
        if identifier.fullmatch(folder.name) and (folder / "launch.lock").is_file():
            unit = "desktop-" + folder.name
            inspect(folder.name, unit, unit + ".service")
print(json.dumps(result, separators=(",", ":")))
