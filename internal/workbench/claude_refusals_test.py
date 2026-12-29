import datetime as dt
import hashlib
import json
import os
from pathlib import Path
import tempfile
import time
import unittest

here = Path(__file__).parent
helper = {"__name__": "statistics"}
exec(compile((here / "token_usage.py").read_text(encoding="utf-8"), "token_usage.py", "exec"), helper)
exec(compile((here / "claude_refusals.py").read_text(encoding="utf-8"), "claude_refusals.py", "exec"), helper)

SESSION = "0f6b1c9e-7a55-4a3e-9f0a-1b2c3d4e5f60"
ASK = {"type": "user", "message": {"role": "user", "content": "PRIVATE question"}}


class RefusalTests(unittest.TestCase):
    def setUp(self):
        self.temp = tempfile.TemporaryDirectory()
        self.addCleanup(self.temp.cleanup)
        self.home = Path(self.temp.name).resolve()
        self.accounts = self.home / "accounts"
        self.path = self.home / ".claude/projects/PRIVATE-project" / (SESSION + ".jsonl")
        self.path.parent.mkdir(parents=True)
        self.now = time.time()

    def row(self, key="msg_1", age=10, category="cyber", **message):
        stamp = dt.datetime.fromtimestamp(self.now - age, dt.timezone.utc).isoformat().replace("+00:00", "Z")
        return {"type": "assistant", "uuid": "u-" + key, "timestamp": stamp, "cwd": "/PRIVATE", "message": {
            "id": key, "model": "claude-opus-5-6", "stop_reason": "refusal", "content": [{"type": "text", "text": "PRIVATE answer"}],
            "stop_details": {"type": "refusal", "category": category, "explanation": "PRIVATE why"}, **message}}

    def write(self, rows, path=None, mode="a"):
        path = path or self.path
        path.parent.mkdir(parents=True, exist_ok=True)
        with open(path, mode, encoding="utf-8") as stream:
            for row in rows:
                stream.write(row if isinstance(row, str) else json.dumps(row) + "\n")

    def look(self, since=None, files=None, start=None, titles=False):
        since = self.now - 60 if since is None else since
        return helper["refusals"](self.home, self.accounts, {"since": since, "start": since if start is None else start, "files": files, "titles": titles})

    def test_a_refused_answer_is_named_without_the_conversation(self):
        self.write([{"type": "user", "message": {"content": 'PRIVATE "refusal"'}}, self.row(), self.row(),
                    self.row("msg_2", stop_reason="end_turn"), {"type": "ai-title", "aiTitle": "PRIVATE title"}])
        result = self.look()
        self.assertEqual(len(result["refusals"]), 1)
        found = result["refusals"][0]
        self.assertEqual({k: found[k] for k in ("t", "model", "category", "source", "session")},
                         {"t": int(self.now - 10), "model": "claude-opus-5-6", "category": "cyber", "source": "default", "session": SESSION})
        self.assertNotIn("PRIVATE", json.dumps(result))
        self.assertNotIn("msg_1", json.dumps(result))
        self.assertEqual(found["record"], hashlib.sha256(json.dumps(self.row()).encode()).hexdigest())

    def test_the_shared_sign_in_shows_by_a_fingerprint_only(self):
        key = lambda: helper["refusals"](self.home, self.accounts, {"since": 0})["login"]
        self.assertEqual(key(), {"key": "", "at": 0})
        credentials, names = self.home / ".claude/.credentials.json", self.home / ".claude.json"
        credentials.write_text('{"claudeAiOauth":{"accessToken":"PRIVATE"}}', encoding="utf-8")
        first = key()
        self.assertEqual((len(first["key"]), first["at"]), (32, int(credentials.stat().st_mtime)))
        names.write_text(json.dumps({"projects": {"/PRIVATE": {}}, "oauthAccount": {"emailAddress": "PRIVATE@a.com"}}), encoding="utf-8")
        second = key()
        names.write_text(json.dumps({"projects": {}, "oauthAccount": {"emailAddress": "PRIVATE@a.com"}}), encoding="utf-8")
        self.assertEqual(second, key())  # What else Claude Code writes there says nothing.
        self.assertNotEqual(first["key"], second["key"])
        self.assertNotIn("PRIVATE", json.dumps([first, second]))
        names.write_text("[broken", encoding="utf-8")
        self.assertEqual(len(key()["key"]), 32)

    def test_a_question_tried_again_is_one_refusal(self):
        ask = lambda text, **more: {"type": "user", "message": {"role": "user", "content": text}, **more}
        shown = self.row("shown-1", 7, model="<synthetic>") | {"isApiErrorMessage": True, "error": "invalid_request"}
        answer = {"type": "user", "message": {"content": [{"type": "tool_result", "content": "x"}]}}
        self.write([ask("one"), self.row("msg_1", 10), answer, ask("caveat", isMeta=True), self.row("msg_2", 8), shown])
        first = self.look()
        self.assertEqual([(entry["t"], entry["model"]) for entry in first["refusals"]], [(int(self.now - 10), "claude-opus-5-6")])
        # The rest of the same question, written after the look.
        self.write([self.row("msg_3", 6)])
        second = self.look(files=first["files"])
        self.assertEqual(second["refusals"], [])
        self.write([ask("two"), self.row("shown-2", 5, model="<synthetic>") | {"isApiErrorMessage": True}])
        self.assertEqual([entry["t"] for entry in self.look(files=second["files"])["refusals"]], [int(self.now - 5)])

    def test_another_reason_is_another_refusal(self):
        self.write([ASK, self.row("msg_1", 10, "bio"), self.row("msg_2", 9, "cyber"), self.row("msg_3", 8, "cyber")])
        first = self.look()
        self.assertEqual([entry["category"] for entry in first["refusals"]], ["bio", "cyber"])
        self.write([self.row("msg_4", 7, "bio"), self.row("msg_5", 6, "cryptanalysis")])
        self.assertEqual([entry["category"] for entry in self.look(files=first["files"])["refusals"]], ["cryptanalysis"])

    def test_more_than_one_look_can_tell_are_told_by_the_next(self):
        for number in range(3):
            path = self.path.with_name(SESSION[:-1] + str(number) + ".jsonl")
            self.write([row for i in range(50) for row in (ASK, self.row(f"msg_{number}_{i}"))], path)
        first = self.look()
        second = self.look(files=first["files"])
        self.assertEqual((len(first["refusals"]), first["pending"], len(second["refusals"]), second["pending"]), (100, True, 50, False))
        self.assertEqual(len({entry["id"] for entry in first["refusals"] + second["refusals"]}), 150)

    def original(self, found):
        return helper["original"](self.home, self.accounts, {"file": found["file"], "record": found["record"]})

    def test_the_original_is_that_question_and_its_refused_answers_only(self):
        said = self.row("msg_2", stop_reason=None, content=[{"type": "text", "text": "I begin 中文 <b>"}])
        tool = self.row("msg_1", stop_reason="tool_use", content=[{"type": "tool_use", "name": "Bash", "input": {"command": "SECRET"}}])
        result = {"type": "user", "message": {"content": [{"type": "tool_result", "content": "SECRET"}]}}
        asked = {"type": "user", "message": {"content": "asked 中文"}}
        self.write([{"type": "user", "message": {"content": "SECRET before"}}, self.row("msg_0", stop_reason="end_turn"), asked, tool, result,
                    self.row("msg_1b", stop_reason="end_turn"), said, self.row("msg_2"), self.row("msg_3"), {"type": "user", "message": {"content": "SECRET after"}}, self.row("msg_4")])
        found = self.look()["refusals"][0]
        answer = self.original(found)
        lines = self.path.read_bytes().splitlines()
        self.assertEqual([line.encode() for line in answer["lines"]], [lines[2], lines[6], lines[7], lines[8]])
        self.assertEqual(answer["omitted"], 0)
        self.assertIn(found["record"], [hashlib.sha256(line.encode()).hexdigest() for line in answer["lines"]])
        self.assertNotIn("SECRET", "".join(answer["lines"]))
        self.assertEqual(self.original({**found, "record": "0" * 64})["lines"], [])
        self.assertEqual(self.original({**found, "file": "0" * 32})["lines"], [])

    def test_the_summary_of_a_compacted_session_is_no_question(self):
        summary = {"type": "user", "isCompactSummary": True, "message": {"content": "SECRET whole conversation"}}
        self.write([ASK, summary, self.row()])
        lines = self.original(self.look()["refusals"][0])["lines"]
        self.assertEqual([json.loads(line)["type"] for line in lines], ["user", "assistant"])
        self.assertNotIn("SECRET", "".join(lines))

    def test_an_original_that_is_too_long_loses_whole_lines_but_never_the_record(self):
        self.write([{"type": "user", "message": {"content": "x" * 1_200_000}}, self.row(), *(self.row("msg_1", category="bio") for _ in range(60))])
        found = self.look()["refusals"][0]
        answer = self.original(found)
        self.assertEqual((len(answer["lines"]), answer["omitted"]), (50, 12))
        self.assertLessEqual(sum(len(line.encode()) + 1 for line in answer["lines"]), 1 << 20)
        self.assertIn(found["record"], [hashlib.sha256(line.encode()).hexdigest() for line in answer["lines"]])

    def test_the_title_goes_along_only_when_asked_and_the_users_own_comes_first(self):
        self.write([self.row(), {"type": "ai-title", "aiTitle": "first"}, {"type": "ai-title", "aiTitle": "  Port   scan\nhelp " + "x" * 200}])
        title = self.look(titles=True)["refusals"][0]["title"]
        self.assertTrue(title.startswith("Port scan help x") and len(title) == 80, title)
        self.write([{"type": "custom-title", "customTitle": "mine"}])
        self.assertEqual(self.look(titles=True)["refusals"][0]["title"], "mine")
        self.assertNotIn("title", self.look()["refusals"][0])

    def test_nothing_from_before_the_report_was_on(self):
        self.write([self.row(age=1000)])
        first = self.look(since=0)
        self.assertEqual((first["refusals"], first["files"]), ([], {}))
        self.assertEqual(self.look(since=self.now - 5, start=self.now - 5)["refusals"], [])
        # Written a little after its own time: still found by the next look.
        self.write([self.row("late", age=40)])
        self.assertEqual(len(self.look(since=self.now - 20, start=self.now - 600)["refusals"]), 1)

    def test_it_reads_on_from_where_it_was(self):
        self.write([self.row()])
        first = self.look()
        self.assertEqual(self.look(files=first["files"])["refusals"], [])
        half = json.dumps(self.row("msg_3"))
        self.write([ASK, half[:40]])
        middle = self.look(files=first["files"])
        self.assertEqual(middle["refusals"], [])
        self.write([half[40:] + "\n"])
        self.assertEqual(len(self.look(files=middle["files"])["refusals"]), 1)
        self.write([self.row("msg_4")], mode="w")
        self.assertEqual(len(self.look(files={name: 10**9 for name in middle["files"]})["refusals"]), 1)

    def test_older_versions_a_helper_and_an_account_of_its_own(self):
        old = self.row("old")
        old["isApiErrorMessage"] = True
        old["message"].update(stop_reason="stop_sequence", model="<synthetic>", content=[{"type": "text", "text": "API Error: this request appears to violate our Usage Policy"}])
        del old["message"]["stop_details"]
        own = self.accounts / ("a" * 24) / "config/projects/p" / (SESSION + ".jsonl")
        self.write([old], own)
        self.write([{"type": "ai-title", "aiTitle": "parent"}])
        self.write([self.row("child", category="BAD category!")], self.path.with_suffix("") / "subagents/agent-1.jsonl")
        found = {entry["source"]: entry for entry in self.look(titles=True)["refusals"]}
        self.assertEqual((found["a" * 24]["category"], found["a" * 24]["model"]), ("usage_policy", ""))
        self.assertEqual((found["default"]["category"], found["default"]["session"], found["default"]["title"]), ("", SESSION, "parent"))

    def test_damaged_records_and_links_are_passed_over(self):
        self.write(['{"type":"assistant","message":{"stop_reason":"refusal"\n', '"refusal"\n', self.row(timestamp="x")])
        bad = self.row("msg_9")
        bad["timestamp"] = "yesterday"
        self.write([bad, ASK, self.row("msg_5")])
        self.assertEqual(len(self.look()["refusals"]), 2)


if __name__ == "__main__":
    unittest.main()
