#!/usr/bin/env python3
"""Collects processor names from public text files on GitHub.

Finds files that show a processor's own name next to its family and model
(lscpu, /proc/cpuinfo, py-cpuinfo JSON, Steam system information, Java
crash logs, OSHI system details as in Minecraft crash reports, Geekbench
results) through
GitHub code search, one query per processor design (its family and model
in decimal), reads each file at the
commit the search returned and writes one row per name and design:

    vendor  family  model  steppings  threads  repos  name  examples

repos is the number of repositories that report the name, examples up to
two repository/path@commit references. threads is the logical processor
count of one package: containers, virtual machines and Java's processor
limits report fewer processors than the package has, never more, so each
repository counts with the highest count it reports, and threads is the
highest count two repositories report (else the highest one). A virtual
machine given the host's processor (the hypervisor flag, a Hypervisor
vendor line) still reports its name and design. The table is a
snapshot: scripts/gen-cpu-names.py reads it and docs/cpu-names.md describes
both.

Usage:
    GH_TOKEN=$(gh auth token) python3 -I scripts/collect-cpu-names.py \\
        scripts/data/cpu-names-public.tsv [cache-dir]
"""

import collections
import concurrent.futures
import datetime
import hashlib
import http.client
import json
import os
import re
import sys
import threading
import time
import urllib.error
import urllib.parse
import urllib.request

# Processor designs to look for: (vendor, display family, display model or
# None for the whole family). Intel family 6 from Alder Lake on, Intel's
# newer families, and AMD Zen 3 and later. Designs the other sources cover
# (they end in 2022 and 2025) are read up to OLD_RESULTS files; the newer
# ones up to the search's limit, and when more files match, once more per
# file extension.
OLD = (
    [("GenuineIntel", 6, m) for m in (0x8F, 0x97, 0x9A, 0xB7, 0xBA, 0xBE, 0xBF)]
    + [("AuthenticAMD", 25, m) for m in (0x01, 0x08, 0x10, 0x21, 0x40, 0x44, 0x50, 0x61, 0x74)]
)
NEW = (
    [("GenuineIntel", 6, m) for m in (0xAA, 0xAC, 0xAD, 0xAE, 0xAF, 0xB5, 0xB6, 0xBD, 0xC5, 0xC6, 0xCC, 0xCF, 0xD5, 0xD7, 0xDD)]
    + [("GenuineIntel", f, None) for f in (18, 19)]
    + [("AuthenticAMD", 25, m) for m in (0x11, 0x18, 0x75, 0x78, 0x7C, 0xA0)]
    + [("AuthenticAMD", 26, m) for m in (0x02, 0x08, 0x10, 0x11, 0x24, 0x44, 0x60, 0x68, 0x70)]
    + [("AuthenticAMD", 26, None)]
)
DESIGNS = OLD + NEW
# Newer names whose files a family/model query misses (it mostly finds
# Python's name-less "Intel64 Family 6 Model ..." strings), each with a word
# of one of the formats the parsers read; the design still comes from the
# file itself.
NAMES = ['"Ultra 5"', '"Ultra 7"', '"Ultra 9"', '"Ultra X7"', '"Ultra X9"', '"Core(TM) 5"', '"Core(TM) 7"',
         '"Ryzen AI"', '"RYZEN AI"']
FORMATS = ['"cpu family"', '"Processor Name"', '"Identifier"', "brand_raw", '"S U M M A R Y"']
EXTENSIONS = ["txt", "log", "json", "md", "out", "yaml", "yml", "csv", "html", "rst", "xml", "py", "ipynb"]
MAX_RESULTS = 1000
OLD_RESULTS = 300

API = "https://api.github.com"
RAW = "https://raw.githubusercontent.com"


def queries(vendor, family, model):
    """Code search queries for one design, as lscpu, /proc/cpuinfo and py-cpuinfo write it."""
    if model is None:
        return [f'"family {family}" "{vendor}"']
    return [f'"family {family}" "model {model}" "{vendor}"']


class GitHub:
    def __init__(self, token, cache=None):
        self.token = token
        self.cache = cache
        self.last_search = 0.0

    def request(self, url, accept="application/vnd.github+json", auth=True):
        headers = {"Accept": accept, "User-Agent": "cpu-names-collector"}
        if auth:
            headers["Authorization"] = "Bearer " + self.token
        for attempt in range(6):
            try:
                with urllib.request.urlopen(urllib.request.Request(url, headers=headers), timeout=60) as response:
                    return response.read()
            except urllib.error.HTTPError as err:
                if err.code in (403, 429) and attempt < 5:
                    wait = int(err.headers.get("Retry-After") or 0)
                    reset = err.headers.get("X-RateLimit-Reset")
                    if not wait and reset:
                        wait = max(1, int(reset) - int(time.time()) + 1)
                    time.sleep(min(max(wait, 10), 120))
                    continue
                if err.code in (404, 451, 422):
                    return None
                raise
            except (urllib.error.URLError, TimeoutError, http.client.HTTPException, ConnectionError):
                if attempt < 5:
                    time.sleep(5)
                    continue
                return None
        return None

    def search(self, query, limit=MAX_RESULTS):
        """Every file the code search returns for query (at most limit)."""
        saved = None
        if self.cache:
            saved = os.path.join(self.cache, "search-" + hashlib.sha256(query.encode()).hexdigest()[:20] + ".json")
            if os.path.exists(saved):
                with open(saved, encoding="utf-8") as f:
                    total, items = json.load(f)
                return total, items
        total, items = self.search_pages(query, limit)
        if saved and items:
            with open(saved, "w", encoding="utf-8") as f:
                json.dump([total, items], f)
        return total, items

    def search_pages(self, query, limit):
        items, total = [], 0
        for page in range(1, limit // 100 + 1):
            pause = 6.5 - (time.monotonic() - self.last_search)
            if pause > 0:
                time.sleep(pause)
            self.last_search = time.monotonic()
            url = f"{API}/search/code?" + urllib.parse.urlencode({"q": query, "per_page": 100, "page": page})
            body = self.request(url)
            if body is None:
                break
            result = json.loads(body)
            items += result.get("items", [])
            if page == 1:
                total = result.get("total_count", 0)
            keep = ("path", "sha", "html_url")
            result["items"] = [
                {**{k: i[k] for k in keep}, "repository": {"full_name": i["repository"]["full_name"]}}
                for i in result.get("items", [])
            ]
            if len(result.get("items", [])) < 100 or len(items) >= min(total, limit):
                break
        return (total if items else 0), items


def files_for(github, query, log, new):
    total, items = github.search(query, MAX_RESULTS if new else OLD_RESULTS)
    log(f"{total:6d}  {query}")
    if not new or total <= MAX_RESULTS:
        return items
    for ext in EXTENSIONS:
        sub_total, sub_items = github.search(f"{query} extension:{ext}")
        log(f"{sub_total:6d}    extension:{ext}")
        items += sub_items
    return items


def commit_of(item):
    m = re.search(r"/blob/([0-9a-f]{40})/", item.get("html_url", ""))
    return m.group(1) if m else None


def fetch(github, item):
    repo, path, commit = item["repository"]["full_name"], item["path"], commit_of(item)
    if not commit:
        return None
    body = github.request(f"{RAW}/{repo}/{commit}/" + urllib.parse.quote(path), accept="*/*", auth=False)
    return body.decode("utf-8", "replace") if body is not None else None


def reports_of(github, cache, item):
    """The file's reports. Files are read into memory only; the cache keeps what was found, by blob."""
    key = os.path.join(cache, item["sha"] + ".json") if cache else None
    if key and os.path.exists(key):
        with open(key, encoding="utf-8") as f:
            return [tuple(r) for r in json.load(f)]
    text = fetch(github, item)
    if text is None:
        return []
    found = list(reports(text))
    if key:
        temporary = f"{key}.{threading.get_ident()}.tmp"
        try:
            with open(temporary, "w", encoding="utf-8") as f:
                json.dump(found, f)
            os.replace(temporary, key)
        except OSError:
            pass
    return found


# Each report: (vendor, family, model, stepping, threads, name, virtual).

# Start of a line, past a log prefix (time stamp, step name, quote marks).
LEAD = r"^(?:[^\n]{0,48}?[\s|>#*`\"'(\[-])?"


def first(pattern, text, flags=re.MULTILINE | re.IGNORECASE):
    m = re.search(pattern, text, flags)
    return m.group(1).strip() if m else None


def lscpu_reports(text):
    for chunk in re.split(r"(?m)^.{0,40}?\bArchitecture:", text)[1:]:
        chunk = chunk[:6000]
        name = first(LEAD + r"Model name:[ \t]*(.+?)[ \t|`]*$", chunk)
        sockets = int(first(LEAD + r"Socket\(s\):[ \t]*(\d+)", chunk) or 1) or 1
        family = first(LEAD + r"CPU family:[ \t]*(\d+)", chunk)
        model = first(LEAD + r"Model:[ \t]*(\d+)\b", chunk)
        if not (name and family and model):
            continue
        yield (
            first(LEAD + r"Vendor ID:[ \t]*(\S+)", chunk),
            int(family),
            int(model),
            int(first(LEAD + r"Stepping:[ \t]*(\d+)", chunk) or -1),
            int(first(LEAD + r"CPU\(s\):[ \t]*(\d+)", chunk) or 0) // sockets,
            name,
            bool(re.search(LEAD + r"Hypervisor vendor:", chunk, re.MULTILINE) or re.search(r"\bhypervisor\b", chunk)),
        )


def cpuinfo_reports(text):
    blocks = re.split(r"(?m)" + LEAD + r"processor[ \t]*:[ \t]*\d+[ \t]*$", text)[1:]
    seen = {}
    for block in blocks:
        block = block[:8000]
        name = first(LEAD + r"model name[ \t]*:[ \t]*(.+?)[ \t|`]*$", block)
        family = first(LEAD + r"cpu family[ \t]*:[ \t]*(\d+)", block)
        model = first(LEAD + r"model[ \t]*:[ \t]*(\d+)[ \t]*$", block)
        if not (name and family and model):
            continue
        key = (first(LEAD + r"vendor_id[ \t]*:[ \t]*(\S+)", block), int(family), int(model),
               int(first(LEAD + r"stepping[ \t]*:[ \t]*(\d+)", block) or -1), name)
        siblings = int(first(LEAD + r"siblings[ \t]*:[ \t]*(\d+)", block) or 0)
        virtual = bool(re.search(LEAD + r"flags[ \t]*:.*\bhypervisor\b", block, re.MULTILINE))
        count, sib, virt = seen.get(key, (0, 0, False))
        seen[key] = (count + 1, max(sib, siblings), virt or virtual)
    for key, (count, siblings, virtual) in seen.items():
        yield key[:4] + (siblings or count, key[4], virtual)


def pycpuinfo_reports(text):
    for m in re.finditer(r'"brand_raw"\s*:\s*"([^"]+)"', text):
        window = text[max(0, m.start() - 4000): m.end() + 4000]
        family = first(r'"family"\s*:\s*(\d+)', window)
        model = first(r'"model"\s*:\s*(\d+)', window)
        if not (family and model):
            continue
        yield (
            first(r'"vendor_id_raw"\s*:\s*"([^"]+)"', window),
            int(family),
            int(model),
            int(first(r'"stepping"\s*:\s*(\d+)', window) or -1),
            int(first(r'"count"\s*:\s*(\d+)', window) or 0),
            m.group(1),
            '"hypervisor"' in window,
        )


def steam_reports(text):
    for m in re.finditer(r"CPU Brand:[ \t]*(.+?)[ \t]*$", text, re.MULTILINE):
        window = text[max(0, m.start() - 400): m.end() + 800]
        family = first(r"CPU Family:[ \t]*0x([0-9a-f]+)", window)
        model = first(r"CPU Model:[ \t]*0x([0-9a-f]+)", window)
        if not (family and model):
            continue
        yield (
            first(r"CPU Vendor:[ \t]*(\S+)", window),
            int(family, 16),
            int(model, 16),
            int(first(r"CPU Stepping:[ \t]*0x([0-9a-f]+)", window) or "-1", 16),
            int(first(r"(\d+) logical processors", window) or 0),
            m.group(1),
            False,
        )


def hs_err_reports(text):
    """Java crash logs: "Host: <name>, N cores, ..." and "CPU: total N ... family F model M stepping S"."""
    for m in re.finditer(r"^Host: (.+?), (\d+) cores, ", text, re.MULTILINE):
        cpu = re.search(r"^CPU: total (\d+) .*?\bfamily (\d+) model (\d+) stepping (\d+)", text[m.end():], re.MULTILINE)
        if cpu:
            threads, family, model, stepping = map(int, cpu.groups())
            yield (None, family, model, stepping, threads, m.group(1), False)


def local_machine_reports(text):
    pattern = r"Local machine: (.+?) \((GenuineIntel|AuthenticAMD)\), Family (\d+), Model (\d+), Stepping (\d+)"
    for m in re.finditer(pattern, text):
        threads = first(r"(\d+) threads", text[m.end(): m.end() + 200])
        yield (m.group(2), int(m.group(3)), int(m.group(4)), int(m.group(5)), int(threads or 0), m.group(1), False)


def geekbench_reports(text):
    """Geekbench text results; only names that keep the (R)/(TM) marks, since Geekbench may shorten names."""
    for m in re.finditer(r"^CPU Information\s*\n\s*Name\s+(.+?)\s*$", text, re.MULTILINE):
        window = text[m.end(): m.end() + 600]
        ident = re.search(r"Identifier\s+(GenuineIntel|AuthenticAMD) Family (\d+) Model (\d+) Stepping (\d+)", window)
        if not ident or not re.search(r"\((?:R|TM|tm)\)", m.group(1)):
            continue
        threads = first(r"Topology\s+.*?(\d+) Threads", window)
        virtual = bool(re.search(r"Virtual Machine|KVM|QEMU|VMware|Hyper-V", text[: m.start()][-800:]))
        yield (ident.group(1), int(ident.group(2)), int(ident.group(3)), int(ident.group(4)), int(threads or 0), m.group(1), virtual)


def oshi_reports(text):
    """OSHI's processor details (Minecraft crash reports and other Java tools)."""
    for m in re.finditer(r"Processor Name:[ \t]*(.+?)[ \t]*$", text, re.MULTILINE):
        window = text[m.end(): m.end() + 600]
        ident = re.search(r"Identifier:[ \t]*(GenuineIntel|AuthenticAMD) Family (\d+) Model (\d+) Stepping (\d+)", window)
        if not ident:
            continue
        threads = first(r"Number of logical CPUs:[ \t]*(\d+)", window)
        yield (ident.group(1), int(ident.group(2)), int(ident.group(3)), int(ident.group(4)), int(threads or 0), m.group(1), False)


def geekbench_json_reports(text):
    """Geekbench JSON results: "Processor Brand" is the processor's own name ("Processor" a shortened one)."""
    for m in re.finditer(r'"name":\s*"Processor Brand",\s*"value":\s*"([^"]+)"', text):
        window = text[max(0, m.start() - 1500): m.end() + 1500]
        ident = re.search(r'"value":\s*"(GenuineIntel|AuthenticAMD) Family (\d+) Model (\d+) Stepping (\d+)"', window)
        if not ident:
            continue
        threads = first(r'"name":\s*"Processor Threads",\s*"value":\s*"?(\d+)', window)
        yield (ident.group(1), int(ident.group(2)), int(ident.group(3)), int(ident.group(4)), int(threads or 0), m.group(1), False)


PARSERS = (lscpu_reports, cpuinfo_reports, pycpuinfo_reports, steam_reports, hs_err_reports, local_machine_reports,
           geekbench_reports, oshi_reports, geekbench_json_reports)


def reports(text):
    text = text.replace("\r\n", "\n").replace("\r", "\n")
    if "\\n" in text and text.count("\\n") > text.count("\n"):
        text = text.replace("\\r", "").replace("\\n", "\n").replace("\\t", "\t")
    for parse in PARSERS:
        yield from parse(text)


def vendor_of(vendor, name):
    if vendor in ("GenuineIntel", "AuthenticAMD"):
        return vendor
    if re.search(r"\bIntel\b", name, re.IGNORECASE):
        return "GenuineIntel"
    if re.search(r"\bAMD\b", name, re.IGNORECASE):
        return "AuthenticAMD"
    return None


def package_threads(counts):
    """The highest count two repositories report, else the highest; 0 when none reports one."""
    counts = collections.Counter(c for c in counts if c > 0)
    shared = [c for c, n in counts.items() if n >= 2]
    return max(shared) if shared else max(counts, default=0)


def main(output, cache=None):
    token = os.environ.get("GH_TOKEN")
    if not token:
        sys.exit("GH_TOKEN is not set")
    if cache:
        os.makedirs(cache, exist_ok=True)
    github = GitHub(token, cache)
    log = lambda line: print(line, file=sys.stderr, flush=True)

    files = {}
    for design in DESIGNS:
        for query in queries(*design):
            for item in files_for(github, query, log, design in NEW):
                files.setdefault((item["repository"]["full_name"], item["path"]), item)
    for name in NAMES:
        for word in FORMATS:
            for item in files_for(github, f"{name} {word}", log, True):
                files.setdefault((item["repository"]["full_name"], item["path"]), item)
    log(f"{len(files)} files")

    rows = collections.defaultdict(lambda: {"steppings": set(), "threads": {}, "examples": []})
    wanted = {(v, f, m) for v, f, m in DESIGNS if m is not None}
    families = {(v, f) for v, f, m in DESIGNS if m is None}

    def work(item):
        return item, reports_of(github, cache, item)

    with concurrent.futures.ThreadPoolExecutor(8) as pool:
        for done, (item, found) in enumerate(pool.map(work, files.values()), 1):
            if done % 500 == 0:
                log(f"read {done}/{len(files)}")
            repo = item["repository"]["full_name"]
            for vendor, family, model, stepping, threads, name, _virtual in found:
                vendor = vendor_of(vendor, name)
                if vendor is None or not (32 <= min(map(ord, name)) and max(map(ord, name)) < 127):
                    continue
                if (vendor, family, model) not in wanted and (vendor, family) not in families:
                    continue
                row = rows[(vendor, family, model, name.strip())]
                if stepping >= 0:
                    row["steppings"].add(stepping)
                if repo not in row["threads"]:
                    row["threads"][repo] = 0
                    if len(row["examples"]) < 2:
                        row["examples"].append(f"{repo}/{item['path']}@{commit_of(item)}")
                row["threads"][repo] = max(row["threads"][repo], threads)

    with open(output, "w", encoding="utf-8", newline="\n") as f:
        f.write(f"# Collected {datetime.date.today().isoformat()} by scripts/collect-cpu-names.py from public files on GitHub.\n")
        f.write("vendor\tfamily\tmodel\tsteppings\tthreads\trepos\tname\texamples\n")
        for (vendor, family, model, name), row in sorted(rows.items()):
            threads = package_threads(row["threads"].values())
            if not threads:
                continue
            steppings = ";".join(str(s) for s in sorted(row["steppings"]))
            examples = " ".join(e.replace("\t", " ") for e in row["examples"])
            f.write(f"{vendor}\t{family}\t{model}\t{steppings}\t{threads}\t{len(row['threads'])}\t{name}\t{examples}\n")
    log(f"{len(rows)} names -> {output}")


if __name__ == "__main__":
    if len(sys.argv) not in (2, 3):
        sys.exit(__doc__)
    main(*sys.argv[1:])
