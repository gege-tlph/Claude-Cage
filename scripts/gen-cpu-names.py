#!/usr/bin/env python3
"""Builds the processor name table a guest's CPU name is picked from.

Usage:
    git clone --depth 1 --no-checkout https://github.com/InstLatx64/InstLatx64 <instlat>
    git clone --depth 1 --no-checkout https://github.com/linuxhw/LsCPU <lscpu>
    git clone --depth 1 --no-checkout https://github.com/linuxhw/DMI <dmi>
    python3 -I scripts/gen-cpu-names.py <instlat> <lscpu> <dmi> \\
        scripts/data/cpu-names-public.tsv third_party/lima/pkg/driver/qemu/cpuchoice

Writes names.csv and names-sources.json (the commit or hash of each source,
counts) into the given directory. The clones are read from git objects, so paths
Windows cannot check out do not matter. See docs/cpu-names.md.

Every name is one a real processor reported; nothing is typed in by hand.
Sources, most exact first:
  cpuid  InstLatx64 CPUID dumps: the brand string (CPUID 0x80000002 to
         0x80000004) byte for byte, padding included.
  lscpu  linuxhw/LsCPU (CC BY 4.0): "Model name" of lscpu on real hardware,
         the kernel's copy of the brand string with outer spaces trimmed.
  dmi    linuxhw/DMI (CC BY 4.0): the SMBIOS processor Version the firmware
         copied from the brand string. Taken only when two machines report
         it and it reads like a whole brand string of its vendor (see
         firmware_name); a name that is the start of another name of the
         same design is a truncated copy and is left out.
  public scripts/data/cpu-names-public.tsv (scripts/collect-cpu-names.py):
         names lscpu, /proc/cpuinfo, py-cpuinfo or Steam reported in public
         files on GitHub, for the designs the other sources end before.
         Taken only when two repositories report it and it reads like a
         whole brand string of its vendor.
Firmware sometimes writes its own variant of a name ("with" for "w/",
"Radeon(TM)", doubled spaces). A name only firmware reports must continue
after its model number the way some name a processor reported (cpuid,
lscpu, public) of the same vendor does (suffix_shape), and of the names of
one design that share a model (model_key) only one stays: the one a
processor reported, else the one written like the design's reported names,
else the one most machines report.
Names from lscpu, public and dmi get the padding the cpuid dumps of the same
processor design show when those dumps agree on it, else the padding the
firmware copies agree on.

A row is: vendor, display family, display model, the steppings the name was
seen with, logical processors of one package (the most common report),
name, source. Left out: processor designs a Windows Hypervisor Platform
guest cannot run on (no second-level address translation: Intel before
Nehalem, AMD before family 10h), virtual machines, engineering samples and
other placeholders, names without the vendor's name, names with a comma or
"=" (QEMU option syntax), and names whose thread count no report gives.
Rows come out sorted.
"""
import collections
import csv
import hashlib
import json
import os
import re
import subprocess
import sys

VENDORS = ("AuthenticAMD", "GenuineIntel")
# Sources whose names are the processor's own brand string.
REPORTED = {"cpuid", "lscpu", "public"}
PLACEHOLDER = re.compile(
    r"eng(ineering)? sample|\bsample\b|\bES\b|0000|QEMU|virtual|unknown|not specified|"
    r"to be filled|default string|^Genuine Intel\(R\) CPU|^Intel\(R\) Genuine|CoreT\b|[,=]",
    re.IGNORECASE,
)
# What a brand string looks like; firmware strings must match one of these.
BRAND = {
    "GenuineIntel": re.compile(
        r"^(?:\d+th Gen )?Intel\(R\) (?:Core\(TM\)|Xeon\(R\)|Pentium\(R\)|Celeron\(R\)|Atom\(TM\)|Processor)"
        r"|^Intel Atom\(R\)|^Intel\(R\) N\d"
    ),
    "AuthenticAMD": re.compile(r"^AMD (?:Ryzen|RYZEN|Athlon|EPYC|A\d|E\d|FX|Phenom|Opteron|Sempron|PRO|Custom|\d)"),
}


def display(signature):
    base = signature >> 8 & 0xF
    family = base + (signature >> 20 & 0xFF if base == 0xF else 0)
    model = signature >> 4 & 0xF
    if base in (6, 0xF):
        model |= (signature >> 16 & 0xF) << 4
    return family, model, signature & 0xF


def printable(name):
    return bool(name.strip()) and all(0x20 <= ord(ch) < 0x7F for ch in name) and len(name) <= 48


# Intel family 6 designs numbered after Nehalem (0x1A) that have no EPT:
# Dunnington and the Atoms before Silvermont.
NO_EPT = {0x1C, 0x1D, 0x26, 0x27, 0x35, 0x36}


def hosts_guests(vendor, family, model):
    """Whether the design has second-level address translation, which the Windows Hypervisor Platform needs."""
    if vendor == "GenuineIntel":
        return (family == 6 and model >= 0x1A and model not in NO_EPT) or 0xF < family <= 0x20
    return 0x10 <= family <= 0x20


VENDOR_WORD = {"GenuineIntel": re.compile(r"\bIntel\b", re.IGNORECASE), "AuthenticAMD": re.compile(r"\bAMD\b", re.IGNORECASE)}


class Table:
    def __init__(self):
        # (vendor, family, model) -> trimmed name -> record
        self.rows = collections.defaultdict(dict)

    def add(self, source, vendor, family, model, stepping, threads, name):
        if vendor not in VENDORS or not printable(name) or PLACEHOLDER.search(name.strip()):
            return
        if not hosts_guests(vendor, family, model) or not VENDOR_WORD[vendor].search(name):
            return
        key = (vendor, family, model)
        record = self.rows[key].setdefault(
            name.strip(),
            {"raw": None, "firmware": collections.Counter(), "steppings": set(), "threads": collections.Counter(), "sources": set()},
        )
        if source == "cpuid":
            record["raw"] = name
        elif source == "dmi":
            record["firmware"][name] += 1
        record["steppings"].add(stepping)
        if threads > 0:
            record["threads"][threads] += 1
        record["sources"].add(source)


def leaves_of(text):
    leaf = re.compile(r"^CPUID ([0-9A-F]{8}): ([0-9A-F]{8})-([0-9A-F]{8})-([0-9A-F]{8})-([0-9A-F]{8})(?: \[SL ([0-9A-F]{2})\])?")
    section = re.compile(r"^------\[ CPUID Registers / Logical CPU #(\d+) \]------")
    leaves, sections = {}, 0
    for line in text.splitlines():
        if section.match(line):
            sections += 1
            continue
        m = leaf.match(line)
        if m and sections <= 1:
            key = (m.group(1), m.group(6) or "00")
            leaves.setdefault(key, m.groups()[1:5])
    return leaves, sections


def little_endian(registers):
    return b"".join(int(r, 16).to_bytes(4, "little") for r in registers)


def read_instlat(table, repo):
    wanted = re.compile(r"^(?:" + "|".join(VENDORS) + r")/[^/]+_CPUID\d*\.txt$")
    for _, text in git_reports(repo, wanted):
        leaves, sections = leaves_of(text)
        needed = [("00000000", "00"), ("00000001", "00")] + [(f"8000000{i}", "00") for i in (2, 3, 4)]
        if any(k not in leaves for k in needed):
            continue
        zero = leaves[("00000000", "00")]
        eax, _, ecx, _ = leaves[("00000001", "00")]
        if int(ecx, 16) >> 31 & 1:  # taken inside a virtual machine
            continue
        raw = b"".join(little_endian(leaves[(f"8000000{i}", "00")]) for i in (2, 3, 4)).rstrip(b"\0")
        try:
            brand = raw.decode("ascii")
        except UnicodeDecodeError:
            continue
        threads = 0
        if ("0000000B", "01") in leaves:
            threads = int(leaves[("0000000B", "01")][1], 16) & 0xFFFF
        family, model, stepping = display(int(eax, 16))
        table.add("cpuid", little_endian([zero[1], zero[3], zero[2]]).decode("latin-1"),
                  family, model, stepping, threads or sections, brand)


def git_reports(repo, wanted=None):
    """(path, text) of every file at HEAD of a clone, or of those whose path matches wanted."""
    listing = subprocess.run(["git", "-C", repo, "ls-tree", "-r", "-z", "HEAD"], capture_output=True, check=True).stdout
    files = []
    for entry in listing.split(b"\0"):
        if not entry:
            continue
        meta, path = entry.split(b"\t", 1)
        path = path.decode("utf-8", "replace")
        if meta.split()[1] == b"blob" and (wanted is None or wanted.search(path)):
            files.append((meta.split()[2], path))
    proc = subprocess.Popen(["git", "-C", repo, "cat-file", "--batch"], stdin=subprocess.PIPE, stdout=subprocess.PIPE)
    try:
        for sha, path in files:
            proc.stdin.write(sha + b"\n")
            proc.stdin.flush()
            size = int(proc.stdout.readline().split()[2])
            yield path, proc.stdout.read(size + 1)[:-1].decode("latin-1" if wanted else "utf-8", "replace")
    finally:
        proc.stdin.close()
        proc.wait()


def read_lscpu(table, repo):
    field = re.compile(r"^([A-Za-z][A-Za-z ()-]*?):\s+(.*)$")
    for _, text in git_reports(repo):
        f = {}
        for line in text.splitlines():
            m = field.match(line)
            if m and m.group(1) not in f:
                f[m.group(1)] = m.group(2).strip()
        if "Hypervisor vendor" in f or f.get("Virtualization type"):
            continue
        try:
            family, model = int(f["CPU family"]), int(f["Model"])
            stepping = int(f.get("Stepping", "-1"))
            threads = int(f.get("CPU(s)", "0")) // max(int(f.get("Socket(s)", "1") or "1"), 1)
        except (KeyError, ValueError):
            continue
        table.add("lscpu", f.get("Vendor ID"), family, model, stepping, threads, f.get("Model name", ""))


SKU = re.compile(r"\b[A-Za-z]{0,3}-?\d{3,5}[A-Za-z0-9+]*\b")
CLOCK = re.compile(r"@ ?\d+(?:\.\d+)?\s?[GM]Hz$")


def firmware_name(vendor, version):
    """A firmware Version string that reads like a whole brand string of its vendor."""
    name = version.strip()
    if not BRAND[vendor].search(name) or not SKU.search(name):
        return ""
    if "@" in name and not CLOCK.search(name):
        return ""
    return name


def read_dmi(table, repo):
    seen = collections.defaultdict(set)  # (vendor, family, model, name) -> machines
    pending = {}
    virtual = re.compile(r"Manufacturer: (QEMU|VMware|innotek|Xen|Red Hat|Parallels|Bochs)|Product Name: (Virtual Machine|VirtualBox|KVM)")
    for machine, (_, text) in enumerate(git_reports(repo)):
        if virtual.search(text):
            continue
        for section in text.split("\n\n"):
            if "Processor Information" not in [line.strip() for line in section.splitlines()]:
                continue
            f = {}
            for line in section.splitlines():
                m = re.match(r"^\t([A-Za-z ]+): ?(.*)$", line)
                if m and m.group(1) not in f:
                    f[m.group(1)] = m.group(2)
            id_bytes = f.get("ID", "").split()
            if len(id_bytes) < 4:
                continue
            try:
                signature = int("".join(reversed(id_bytes[:4])), 16)
                threads = int((f.get("Thread Count", "0").split() or ["0"])[0])
            except ValueError:
                continue
            version, maker = f.get("Version", "").rstrip("\r\n"), f.get("Manufacturer", "")
            vendor = "AuthenticAMD" if ("AMD" in maker or "Advanced Micro" in maker or version.strip().startswith("AMD")) else (
                "GenuineIntel" if "Intel" in maker or "Intel" in version else "")
            if not vendor:
                continue
            name = firmware_name(vendor, version)
            if not name:
                continue
            family, model, stepping = display(signature)
            key = (vendor, family, model, name)
            seen[key].add(machine)
            pending.setdefault(key, []).append((stepping, threads, version))
    names_of = collections.defaultdict(set)
    for vendor, family, model, name in seen:
        names_of[(vendor, family, model)].add(name)
    for (vendor, family, model), names in table.rows.items():
        names_of[(vendor, family, model)].update(names)
    for key, reports in pending.items():
        if len(seen[key]) < 2:
            continue
        others = names_of[key[:3]] - {key[3]}
        if any(other.startswith(key[3]) for other in others):
            continue
        for stepping, threads, version in reports:
            table.add("dmi", key[0], key[1], key[2], stepping, threads, version)


def read_public(table, path):
    """Rows of the GitHub snapshot that two repositories report; returns its collection date."""
    collected = ""
    with open(path, encoding="utf-8") as f:
        lines = [line.rstrip("\n") for line in f]
    for line in lines:
        m = re.match(r"# Collected (\d{4}-\d{2}-\d{2})", line)
        if m:
            collected = m.group(1)
    rows = [line.split("\t") for line in lines if line and not line.startswith("#")]
    header, rows = rows[0], rows[1:]
    if header[:7] != ["vendor", "family", "model", "steppings", "threads", "repos", "name"]:
        raise SystemExit(f"{path}: unexpected header {header}")
    for vendor, family, model, steppings, threads, repos, name, *_ in rows:
        if vendor not in VENDORS or int(repos) < 2 or firmware_name(vendor, name) != name.strip():
            continue
        for stepping in [int(s) for s in steppings.split(";") if s] or [-1]:
            table.add("public", vendor, int(family), int(model), stepping, int(threads), name)
    return collected


def model_key(name):
    """The product a name stands for: the name up to its model number, spacing and marks ignored."""
    plain = re.sub(r"\((?:R|TM|tm)\)", "", name)
    plain = " ".join(plain.split()).upper()
    m = SKU.search(plain)
    return plain[: m.end()] if m else plain


def suffix_shape(name):
    """How a name continues after its model number, digits generalised."""
    m = SKU.search(name)
    return re.sub(r"\d+", "9", name[m.end():]) if m else ""


def one_per_model(names, vendor_shapes):
    """Drops firmware variants: of the names sharing a model_key, keeps the most trustworthy."""
    trusted = {suffix_shape(n) for n, r in names.items() if r["sources"] & REPORTED}
    groups = collections.defaultdict(list)
    for name, r in names.items():
        if r["sources"] <= {"dmi"} and suffix_shape(name) not in vendor_shapes:
            continue
        groups[model_key(name)].append(name)
    keep = set()
    for members in groups.values():
        def rank(name):
            r = names[name]
            return (
                bool(r["sources"] & REPORTED),
                suffix_shape(name) in trusted,
                "  " not in name,
                sum(r["firmware"].values()),
                name,
            )
        keep.add(max(members, key=rank))
    return {name: r for name, r in names.items() if name in keep}


def padding_rule(raws):
    """("left"|"right"|None, length) every given raw name of a design shares, or (None, 0)."""
    rules = set()
    for raw in raws:
        if raw != raw.strip():
            side = "right" if raw.startswith(raw.strip()) else "left"
            rules.add((side, len(raw)))
        else:
            rules.add((None, 0))
    return rules.pop() if len(rules) == 1 else (None, 0)


def head(repo):
    return subprocess.run(["git", "-C", repo, "rev-parse", "HEAD"], capture_output=True, check=True, text=True).stdout.strip()


def main(instlat, lscpu, dmi, public, folder):
    output = os.path.join(folder, "names.csv")
    table = Table()
    read_instlat(table, instlat)
    read_lscpu(table, lscpu)
    read_dmi(table, dmi)
    collected = read_public(table, public)
    rows = []
    vendor_shapes = collections.defaultdict(set)
    for (vendor, _, _), names in table.rows.items():
        vendor_shapes[vendor] |= {suffix_shape(n) for n, r in names.items() if r["sources"] & REPORTED}
    for (vendor, family, model), names in table.rows.items():
        names = one_per_model(names, vendor_shapes[vendor])
        cpuid = [r["raw"] for r in names.values() if r["raw"] is not None]
        firmware = [raw for r in names.values() for raw in r["firmware"]]
        side, length = padding_rule(cpuid) if cpuid else padding_rule(firmware)
        for trimmed, r in names.items():
            if not r["threads"]:
                continue
            threads = max(r["threads"].items(), key=lambda kv: (kv[1], kv[0]))[0]
            name = r["raw"]
            if name is None:
                name = trimmed.ljust(length) if side == "right" else trimmed.rjust(length) if side == "left" else trimmed
            source = next(s for s in ("cpuid", "lscpu", "public", "dmi") if s in r["sources"])
            steppings = ";".join(str(s) for s in sorted(r["steppings"]) if s >= 0)
            rows.append((vendor, family, model, steppings, threads, name, source))
    rows.sort()
    with open(output, "w", newline="", encoding="ascii") as f:
        f.write("# Generated by scripts/gen-cpu-names.py; do not edit by hand. Sources: InstLatx64 CPUID dumps,\n")
        f.write("# linuxhw/LsCPU and linuxhw/DMI (Linux Hardware Project, CC BY 4.0, https://linux-hardware.org),\n")
        f.write("# public files on GitHub (scripts/data/cpu-names-public.tsv). See docs/cpu-names.md.\n")
        writer = csv.writer(f, quoting=csv.QUOTE_NONNUMERIC, lineterminator="\n")
        writer.writerow(["vendor", "family", "model", "steppings", "threads", "name", "source"])
        writer.writerows(rows)
    by_source = collections.Counter(r[6] for r in rows)
    with open(output, "rb") as f:
        digest = hashlib.sha256(f.read()).hexdigest()
    with open(public, "rb") as f:
        public_digest = hashlib.sha256(f.read()).hexdigest()
    sources = {
        "snapshot_date": collected,
        "names_sha256": digest,
        "names": len(rows),
        "designs": len({r[:3] for r in rows}),
        "by_source": dict(sorted(by_source.items())),
        "sources": [
            {"source": "cpuid", "repository": "https://github.com/InstLatx64/InstLatx64", "commit": head(instlat)},
            {"source": "lscpu", "repository": "https://github.com/linuxhw/LsCPU", "commit": head(lscpu),
             "license": "CC-BY-4.0", "attribution": "Linux Hardware Project, https://linux-hardware.org"},
            {"source": "dmi", "repository": "https://github.com/linuxhw/DMI", "commit": head(dmi),
             "license": "CC-BY-4.0", "attribution": "Linux Hardware Project, https://linux-hardware.org"},
            {"source": "public", "file": "scripts/data/cpu-names-public.tsv", "collected": collected,
             "sha256": public_digest},
        ],
    }
    with open(os.path.join(folder, "names-sources.json"), "w", encoding="ascii", newline="\n") as f:
        json.dump(sources, f, indent=2)
        f.write("\n")
    print(f"{len(rows)} names in {sources['designs']} processor designs ({dict(by_source)}) -> {output}")


if __name__ == "__main__":
    if len(sys.argv) != 6:
        sys.exit(__doc__)
    main(*sys.argv[1:])
