import json
import os
from pathlib import Path
import tempfile
import types
import unittest
from unittest import mock

import account_wipe


def write(path: Path, text: str = "x"):
    path.parent.mkdir(parents=True, exist_ok=True)
    path.write_text(text, encoding="utf-8")


class AccountWipeTest(unittest.TestCase):
    def setUp(self):
        self.temp = tempfile.TemporaryDirectory()
        root = Path(self.temp.name)
        self.work = root / "work"
        self.browser = root / "browser"
        self.work.mkdir()
        self.browser.mkdir()

    def tearDown(self):
        self.temp.cleanup()

    def test_sign_ins_go_and_the_rest_stays(self):
        w, b = self.work, self.browser
        # Claude Code: the default login, an account folder and history.
        write(w / ".claude" / ".credentials.json", "{}")
        write(w / ".claude" / "projects" / "p" / "session.jsonl", "conversation")
        write(w / ".claude.json", json.dumps({"oauthAccount": {"emailAddress": "a@example.com"}, "primaryApiKey": "sk", "projects": {"/w": {}}}))
        account = w / ".local" / "share" / "workbench" / "claude-accounts" / "a1"
        write(account / ".credentials.json", "{}")
        write(account / ".claude.json", json.dumps({"oauthAccount": {}, "theme": "dark"}))
        # Claude Desktop: keyrings and its Electron profile.
        write(w / ".local" / "share" / "keyrings" / "login.keyring")
        write(w / ".config" / "Claude" / "Preferences", "{}")
        write(w / ".config" / "Claude" / "Cookies")
        write(w / ".config" / "Claude" / "Local Storage" / "leveldb" / "000003.log")
        write(w / ".config" / "Claude" / "claude_desktop_config.json", "{}")
        desktop = w / ".local" / "share" / "desktop-profiles" / ("0" * 24)
        write(desktop / "home" / ".local" / "share" / "keyrings" / "login.keyring")
        write(desktop / "data" / "Preferences", "{}")
        write(desktop / "data" / "Network" / "Cookies")
        write(desktop / "code" / ".credentials.json", "{}")
        # The browser: cookies and logins go, bookmarks and history stay.
        default = b / "profile" / "Default"
        write(default / "Preferences", "{}")
        write(default / "Cookies")
        write(default / "Network" / "Cookies")
        write(default / "Login Data")
        write(default / "Web Data")
        write(default / "IndexedDB" / "x")
        write(default / "Bookmarks", "{}")
        write(default / "History")
        write(b / "profile" / "Local State", "{}")
        write(b / "LoginProfiles" / "acct" / "cookies.json")
        write(b / "phone-profiles" / "p" / "Cookies")
        # Tailscale.
        write(w / ".config" / "tailnet" / "tailscaled.state")
        write(w / ".config" / "tailnet" / "settings.json", "{}")

        result = account_wipe.wipe(w, b, live=False)
        self.assertEqual(result["status"], "ok")

        gone = [
            w / ".claude" / ".credentials.json", account / ".credentials.json",
            w / ".local" / "share" / "keyrings", w / ".config" / "Claude" / "Cookies",
            w / ".config" / "Claude" / "Local Storage",
            desktop / "home" / ".local" / "share" / "keyrings", desktop / "data" / "Network" / "Cookies",
            desktop / "code" / ".credentials.json",
            default / "Cookies", default / "Network" / "Cookies", default / "Login Data", default / "Web Data",
            default / "IndexedDB", b / "LoginProfiles", b / "phone-profiles",
            w / ".config" / "tailnet" / "tailscaled.state",
        ]
        for path in gone:
            self.assertFalse(os.path.lexists(path), path)
        kept = [
            w / ".claude" / "projects" / "p" / "session.jsonl", w / ".config" / "Claude" / "claude_desktop_config.json",
            default / "Bookmarks", default / "History", default / "Preferences", b / "profile" / "Local State",
            w / ".config" / "tailnet" / "settings.json",
        ]
        for path in kept:
            self.assertTrue(path.exists(), path)
        config = json.loads((w / ".claude.json").read_text(encoding="utf-8"))
        self.assertEqual(config, {"projects": {"/w": {}}})
        self.assertEqual(json.loads((account / ".claude.json").read_text(encoding="utf-8")), {"theme": "dark"})

    def test_links_are_not_followed(self):
        outside = Path(self.temp.name) / "outside"
        write(outside / "Preferences", "{}")
        write(outside / "Cookies", "keep")
        try:
            (self.browser / "profile").symlink_to(outside, target_is_directory=True)
        except (OSError, NotImplementedError):
            self.skipTest("no symbolic links here")
        account_wipe.wipe(self.work, self.browser, live=False)
        self.assertTrue((outside / "Cookies").exists())

    def test_plugin_application_keyrings_go_and_their_data_stays(self):
        apps = self.work / ".local" / "share" / "desktop-apps"
        first, second = apps / ("1" * 24), apps / ("2" * 24)
        for app in (first, second):
            write(app / "keyring" / "keyrings" / "login.keyring", "sealed with the old account key")
            write(app / "input" / ".config" / "layout", "{}")
            write(app / "launch.lock", "")
        write(apps / "support.lock", "")
        account_wipe.wipe(self.work, self.browser, live=False)
        for app in (first, second):
            self.assertFalse(os.path.lexists(app / "keyring"))
            self.assertTrue((app / "input" / ".config" / "layout").exists())
            self.assertTrue((app / "launch.lock").exists())

    def test_an_opening_under_way_ends_before_the_services_stop(self):
        write(self.work / ".local" / "share" / "desktop-apps" / ("1" * 24) / "launch.lock", "")
        for holds, tries in ((2, 3), (10 ** 9, None)):  # finishes; never does
            calls = []

            def flock(_handle, _how):
                calls.append("lock")
                if len(calls) <= holds:
                    raise BlockingIOError

            fake = types.SimpleNamespace(LOCK_EX=2, LOCK_NB=4, flock=flock)
            with mock.patch.dict("sys.modules", {"fcntl": fake}), mock.patch.object(account_wipe, "OPENING_WAIT", 0.5), \
                    mock.patch.object(account_wipe.time, "sleep"), \
                    mock.patch.object(account_wipe, "stop_services", side_effect=lambda: calls.append("stop")), \
                    mock.patch.object(account_wipe, "stop_claude"):
                self.assertEqual(account_wipe.wipe(self.work, self.browser)["status"], "ok")
            self.assertEqual(calls[-1], "stop")
            if tries is not None:
                self.assertEqual(calls, ["lock"] * tries + ["stop"])

    def test_nothing_there_is_fine(self):
        self.assertEqual(account_wipe.wipe(self.work, self.browser, live=False)["removed"], 0)


if __name__ == "__main__":
    unittest.main()
