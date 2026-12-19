# The program a desktop application runs: app_program MODE WHERE PROGRAM
# (app-program.sh) for plugin applications, and claude-desktop-program
# (app_program.go) for Claude Desktop. Vendors rename or move their program between
# releases (Antigravity 2.42.0 ships antigravity-app where 2.41.3 shipped
# antigravity); a plugin, whose reviewed digest the installer's download
# hosts depend on, cannot follow at once, and the product names Claude
# Desktop's program itself. Nothing lets the program be named by hand. So
# the named program is used when it is there, and otherwise the one the
# release or package shows as its own.
#
# release DIR PROGRAM: PROGRAM is relative to the release in DIR. Without
#   it, the one program in PROGRAM's folder.
# package PACKAGE PROGRAM: PROGRAM is an absolute path. Without it, the
#   program the package's own menu entries start (Exec of its
#   /usr/share/applications entries), else the one program it puts in
#   /usr/bin or /bin. Read from dpkg's records (DPKG_ADMINDIR, DPKG_ROOT as
#   dpkg reads them); the program is under /usr or /opt.
#
# A program is an ELF executable or a #! script, never Chromium's helpers or
# a shared library; among several, the one whose name holds PROGRAM's or is
# held in it. Any program of the release or package is the vendor's as much
# as PROGRAM is. Prints the program; without a single one prints how many
# programs there were and exits with 3.
import glob, os, re, shlex, struct, sys

mode, where, declared = sys.argv[1:]
helpers = {"chrome-sandbox", "chrome_crashpad_handler", "crashpad_handler"}

def runnable(path):
    if not os.path.isfile(path) or not os.access(path, os.X_OK):
        return False
    with open(path, "rb") as f:
        head = f.read(64)
        if head.startswith(b"#!"):
            return True
        if len(head) < 64 or head[:4] != b"\x7fELF" or head[4] not in (1, 2) or head[5] not in (1, 2):
            return False
        order = "<" if head[5] == 1 else ">"
        kind = struct.unpack(order + "H", head[16:18])[0]
        if kind == 2:
            return True
        if kind != 3:
            return False
        # A position-independent executable names its interpreter; a shared
        # library does not.
        if head[4] == 2:
            offset = struct.unpack(order + "Q", head[32:40])[0]
            size, count = struct.unpack(order + "HH", head[54:58])
        else:
            offset = struct.unpack(order + "I", head[28:32])[0]
            size, count = struct.unpack(order + "HH", head[42:46])
        for index in range(min(count, 128)):
            f.seek(offset + index * size)
            entry = f.read(4)
            if len(entry) == 4 and struct.unpack(order + "I", entry)[0] == 3:
                return True
    return False

def program(name):
    return name not in helpers and not re.search(r"\.so(\.|$)", name)

def choose(paths):
    paths = sorted(set(paths))
    if len(paths) > 1:
        stem = os.path.basename(declared).lower()
        near = [path for path in paths if stem in os.path.basename(path).lower() or os.path.basename(path).lower() in stem]
        if len(near) == 1:
            paths = near
    if len(paths) != 1:
        print(len(paths))
        sys.exit(3)
    print(paths[0])
    sys.exit(0)

if mode == "release":
    path = os.path.join(where, declared)
    if os.path.isfile(path) and os.access(path, os.X_OK):
        print(declared)
        sys.exit(0)
    folder = os.path.dirname(declared)
    try:
        names = os.listdir(os.path.join(where, folder))
    except OSError:
        names = []
    choose([folder + "/" + name if folder else name for name in names
            if program(name) and not os.path.islink(os.path.join(where, folder, name)) and runnable(os.path.join(where, folder, name))])

root = os.environ.get("DPKG_ROOT", "")
def real(path):
    return root + path

def usable(path):
    return (path.startswith("/usr/") or path.startswith("/opt/")) and "/../" not in path and program(os.path.basename(path)) and runnable(real(path))

if os.path.isfile(real(declared)) and os.access(real(declared), os.X_OK):
    print(declared)
    sys.exit(0)
admin = os.environ.get("DPKG_ADMINDIR") or real("/var/lib/dpkg")
files = []
for listing in glob.glob(os.path.join(admin, "info", glob.escape(where) + ".list")) + glob.glob(os.path.join(admin, "info", glob.escape(where) + ":*.list")):
    with open(listing, encoding="utf-8", errors="replace") as f:
        files += [line.rstrip("\n") for line in f if line.strip()]
started = []
for entry in files:
    if not (entry.startswith("/usr/share/applications/") and entry.endswith(".desktop")):
        continue
    try:
        lines = open(real(entry), encoding="utf-8", errors="replace").read().splitlines()
    except OSError:
        continue
    section = ""
    for line in lines:
        line = line.strip()
        if line.startswith("["):
            section = line
        elif section == "[Desktop Entry]" and line.startswith("Exec="):
            try:
                words = shlex.split(line[len("Exec="):])
            except ValueError:
                words = []
            while words and (words[0] == "env" or ("=" in words[0] and not words[0].startswith("/"))):
                words = words[1:]
            if not words:
                continue
            path = words[0]
            if not path.startswith("/"):
                path = next((folder + "/" + path for folder in ("/usr/bin", "/bin") if runnable(real(folder + "/" + path))), "")
            if path and usable(path):
                started.append(path)
if started:
    choose(started)
choose([entry for entry in files if os.path.dirname(entry) in ("/usr/bin", "/bin") and usable(entry)])
