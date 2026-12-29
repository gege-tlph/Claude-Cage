"""List the answers Claude's safety checks refused, since a given time.

Runs after token_usage.py, whose sources() and transcripts() say which files
are Claude Code's own. Prints when, which model, which category, and the
SHA-256 of the record, by which the original can be told later from a changed
one; the session's own title only when asked. Never a message, a path or a
project.

Says as well when the sign-in the accounts share changed, by a fingerprint: one
made outside Cage lite's own terminals shows nowhere else.

Asked for the original of one record, it prints that question and the answers
refused to it, line by line as they are in the file, and nothing else of the
session.
"""
import time as _time

TITLE = 80
# A row is written a moment after its time: one from shortly before the last
# look is new all the same. The caller knows those it has by their ID.
LATE = 300
CATEGORY = re.compile(r"[a-z][a-z0-9_-]{0,39}\Z")
USER = re.compile(rb'"type":\s*"user"')
LOOK_BACK = 1 << 20
MOST = 100  # told by one look; the next reads on from there
# An original: Ferry takes 50 lines and 1 MB.
ORIGINAL_LINES, ORIGINAL_BYTES = 50, 1 << 20
SESSION = re.compile(r"[0-9a-f]{8}(?:-[0-9a-f]{4}){3}-[0-9a-f]{12}\Z")


def refusal(row, after, now):
    if not isinstance(row, dict) or row.get("type") != "assistant" or not isinstance(row.get("message"), dict):
        return None
    message = row["message"]
    category = ""
    if message.get("stop_reason") == "refusal":
        details = message.get("stop_details")
        category = details.get("category") if isinstance(details, dict) else ""
    elif row.get("isApiErrorMessage"):
        # Older versions: only the sentence of the error says so.
        content = message.get("content")
        texts = [block.get("text") for block in content if isinstance(block, dict)] if isinstance(content, list) else [content]
        if not any(isinstance(text, str) and "Usage Policy" in text for text in texts):
            return None
        category = "usage_policy"
    else:
        return None
    stamp = dt.datetime.fromisoformat(row["timestamp"].replace("Z", "+00:00"))
    if stamp.tzinfo is None or not after < stamp.timestamp() <= now + 300:
        return None
    model = message.get("model")
    key = message.get("id") or row.get("uuid")
    if not isinstance(key, str):
        return None
    return key, {"id": digest(key)[:16], "t": int(stamp.timestamp()),
                 "model": model if isinstance(model, str) and MODEL.fullmatch(model) else "",
                 "category": category if isinstance(category, str) and CATEGORY.fullmatch(category) else ""}


def title_of(path):
    """The name the session has in Claude Code's own list: the user's, else
    the one Claude Code gave it."""
    given = made = ""
    with open(path, "rb") as stream:
        for line in stream:
            if b'-title"' not in line or len(line) > 65536:
                continue
            try:
                row = json.loads(line)
            except ValueError:
                continue
            if isinstance(row, dict):
                if row.get("type") == "custom-title" and isinstance(row.get("customTitle"), str):
                    given = row["customTitle"]
                elif row.get("type") == "ai-title" and isinstance(row.get("aiTitle"), str):
                    made = row["aiTitle"]
    return " ".join((given or made).split())[:TITLE]


def question(line):
    """Whether the user asks something here, rather than a tool answering."""
    if not USER.search(line) or b'"tool_result"' in line:
        return False
    try:
        row = json.loads(line)
    except ValueError:
        return False
    # The summary of a compacted session is the whole conversation, not a question.
    return isinstance(row, dict) and row.get("type") == "user" and not row.get("isMeta") and not row.get("isCompactSummary")


def refused_before(path, offset):
    """What the question that is open at offset was refused for already."""
    refused = set()
    with open(path, "rb") as stream:
        stream.seek(max(0, offset - LOOK_BACK))
        for line in stream.read(min(offset, LOOK_BACK)).splitlines():
            if question(line):
                refused = set()
            elif b'"refusal"' in line or b"Usage Policy" in line:
                try:
                    entry = refusal(json.loads(line), 0, float("inf"))
                    if entry is not None:
                        refused.add(entry[1]["category"])
                except (ValueError, KeyError, TypeError, AttributeError):
                    continue
    return refused


def signed_in(home):
    """The sign-in in the shared directory, without a name: its fingerprint,
    "" when there is none, and when its credentials were written."""
    try:
        file = (home / ".claude/.credentials.json").stat()
    except OSError:
        return {"key": "", "at": 0}
    try:
        account = json.loads((home / ".claude.json").read_bytes()).get("oauthAccount") or {}
        subject = [account.get(name) for name in ("accountUuid", "emailAddress", "organizationUuid")]
    except (OSError, ValueError, AttributeError):
        subject = []
    return {"key": digest(json.dumps([file.st_ino, file.st_size, file.st_mtime_ns, subject]))[:32], "at": int(file.st_mtime)}


def refusals(home, accounts, request):
    now = _time.time()
    since = request["since"]
    after = max(request.get("start") or 0, since - LATE)
    offsets = request.get("files") or {}
    result = {"version": 1, "now": now, "files": {}, "pending": False, "refusals": [], "login": signed_in(home)}
    if since <= 0:  # The first time: from now on.
        return result
    found, scanned, deadline = {}, 0, _time.monotonic() + 8
    for source, config in sources(home, accounts):
        for path in transcripts(config):
            name = digest(source + ":" + str(path.relative_to(config)))[:32]
            offset = offsets.get(name, 0)
            try:
                if path.stat().st_mtime < since - LATE and not offset:
                    continue
                with open(path, "rb") as stream:
                    size = os.fstat(stream.fileno()).st_size
                    if offset > size:
                        offset = 0
                    stream.seek(offset)
                    # Claude Code tries a refused question again and then writes a
                    # line for the user, each marked as refused: that is one refusal,
                    # unless another try is refused for something else.
                    first, refused = offset, None if offset else set()
                    while size > offset:
                        if scanned >= MAX_BYTES * 4 or _time.monotonic() > deadline or len(found) >= MOST:
                            result["pending"] = True
                            break
                        line = stream.readline()
                        if not line.endswith(b"\n"):
                            break  # Still being written.
                        offset += len(line)
                        scanned += len(line)
                        if question(line):
                            refused = set()
                            continue
                        if b'"refusal"' not in line and b"Usage Policy" not in line:
                            continue
                        try:
                            entry = refusal(json.loads(line), after, now)
                        except (ValueError, KeyError, TypeError, AttributeError):
                            continue
                        if entry is None:
                            continue
                        if refused is None:
                            refused = refused_before(path, first)
                        category = entry[1]["category"]
                        again = category in refused or bool(refused) and not category
                        refused.add(category)
                        if again or entry[0] in found:
                            continue
                        main = path
                        if path.parent.name == "subagents":  # A helper of the session whose folder it is in.
                            main = path.parent.parent.with_suffix(".jsonl")
                        session = main.stem if SESSION.fullmatch(main.stem) else ""
                        found[entry[0]] = {**entry[1], "file": name, "source": source, "session": session, "record": hashlib.sha256(line.rstrip(b"\r\n")).hexdigest()}
                        if request.get("titles") and main.is_file() and ordinary(main):
                            found[entry[0]]["title"] = title_of(main)
                result["files"][name] = offset
            except OSError:
                continue
    result["refusals"] = sorted(found.values(), key=lambda entry: entry["t"])
    return result


def only_text(message):
    content = message.get("content")
    return isinstance(content, str) or isinstance(content, list) and all(isinstance(block, dict) and block.get("type") == "text" for block in content)


def turn_of(path, record):
    """The question the record of that SHA-256 answers, and the answers refused
    to it with what they said until then. Not the tools used in between."""
    asked, kept, said, speaking, hit = [], [], [], None, False
    with open(path, "rb") as stream:
        for line in stream:
            if not line.endswith(b"\n"):
                break
            if question(line):
                if hit:
                    break
                asked, kept, said, speaking = [line.rstrip(b"\r\n")], [], [], None
                continue
            if b'"assistant"' not in line:
                continue
            try:
                row = json.loads(line)
            except ValueError:
                continue
            if not isinstance(row, dict) or row.get("type") != "assistant" or not isinstance(row.get("message"), dict):
                continue
            line = line.rstrip(b"\r\n")
            key = row["message"].get("id") or row.get("uuid")
            if key != speaking:
                speaking, said = key, []
            try:
                refused = refusal(row, 0, float("inf")) is not None
            except (ValueError, KeyError, TypeError, AttributeError):
                refused = False
            if refused:
                kept, said = kept + said + [line], []
                hit = hit or hashlib.sha256(line).hexdigest() == record
            elif only_text(row["message"]):
                said.append(line)
    return asked + kept if hit else []


def original(home, accounts, request):
    lines = []
    for source, config in sources(home, accounts):
        for path in transcripts(config):
            if not lines and digest(source + ":" + str(path.relative_to(config)))[:32] == request["file"]:
                try:
                    lines = turn_of(path, request["record"])
                except OSError:
                    pass
    texts, whole = [], len(lines)
    for line in lines:
        try:
            text = line.decode("utf-8")
        except UnicodeDecodeError:
            continue
        texts.append((len(line) + 1, hashlib.sha256(line).hexdigest() == request["record"], text))
    # Too long: whole lines go, the largest first, never the record itself.
    while len(texts) > ORIGINAL_LINES or sum(size for size, _, _ in texts) > ORIGINAL_BYTES:
        others = [entry for entry in texts if not entry[1]]
        if not others:
            return {"version": 1, "lines": [], "omitted": 0}
        texts.remove(max(others, key=lambda entry: entry[0]))
    if not any(entry[1] for entry in texts):
        texts, whole = [], 0
    return {"version": 1, "lines": [text for _, _, text in texts], "omitted": whole - len(texts)}


def answer():
    request = json.load(sys.stdin)
    if request.get("original"):
        home = Path.home()
        print(json.dumps(original(home, data_root(home) / "claude-accounts", request["original"]), separators=(",", ":")))
        return
    if type(request.get("since")) not in (int, float):
        raise ValueError("invalid time")
    home = Path.home()
    print(json.dumps(refusals(home, data_root(home) / "claude-accounts", request), separators=(",", ":")))


if __name__ == "__main__":
    try:
        answer()
    except Exception:
        # Never a line of a log, a path or an exception.
        print('{"error":"refusals_unavailable"}')
        sys.exit(1)
