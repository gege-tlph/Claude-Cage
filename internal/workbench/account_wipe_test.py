import json
import os
from pathlib import Path
import tempfile
import types
import unittest
from unittest import mock

import account_wipe
import device_reset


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
        # The GitHub command line.
        write(w / ".config" / "gh" / "hosts.yml", "github.com:\n    oauth_token: x\n")
        write(w / ".config" / "gh" / "config.yml", "git_protocol: https\n")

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
            w / ".config" / "tailnet" / "tailscaled.state", w / ".config" / "gh" / "hosts.yml",
        ]
        for path in gone:
            self.assertFalse(os.path.lexists(path), path)
        kept = [
            w / ".claude" / "projects" / "p" / "session.jsonl", w / ".config" / "Claude" / "claude_desktop_config.json",
            default / "Bookmarks", default / "History", default / "Preferences", b / "profile" / "Local State",
            w / ".config" / "tailnet" / "settings.json", w / ".config" / "gh" / "config.yml",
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

    def test_market_applications_sign_out_and_keep_the_rest(self):
        w = self.work
        gone = [
            ".codex/auth.json", ".codex/.credentials.json", ".codex/secrets/codex_auth.age",
            ".config/Codex/Default/Cookies", ".config/Codex/Default/Local Storage/leveldb/000003.log",
            ".config/Codex/Partitions/codex-browser-app/Network/Cookies",
            ".gemini/jetski-standalone-oauth-token", ".gemini/antigravity-unified-session", ".gemini/oauth_creds.json",
            ".gemini/google_accounts.json", ".gemini/gemini-credentials.json", ".gemini/mcp-oauth-tokens-v2.json",
            ".gemini/antigravity/mcp_oauth_tokens.json", ".gemini/antigravity/remote_control_host_identity.json",
            ".gemini/antigravity-cli/antigravity-oauth-token", ".gemini/antigravity-browser-profile/Default/Cookies",
            ".config/Antigravity/Cookies", ".config/Antigravity/Partitions/hub-browser-1/Cookies",
            ".config/antigravity/plugin-secrets.json", ".config/antigravity/byok-secrets.json-123", ".config/antigravity/credential-user-scope",
            ".config/google-chrome/Default/Cookies", ".config/google-chrome/Profile 1/Login Data", ".config/google-chrome/Default/Web Data",
        ]
        kept = [
            ".codex/config.toml", ".codex/sessions/2026/12/24/rollout.jsonl", ".codex/history.jsonl", ".config/Codex/settings.json",
            ".gemini/settings.json", ".gemini/config/config.json", ".gemini/antigravity/conversations/1.pb",
            ".gemini/antigravity/brain/1/oauth-token-notes.md", ".gemini/commands/refresh-oauth-token.toml", ".gemini/agents/oauth_token-reviewer.md",
            ".gemini/policies/plugin-secrets-deny.toml", ".gemini/how-google_accounts-work.md", ".gemini/antigravity-browser-profile/Default/Bookmarks",
            ".config/Antigravity/app_storage.json", ".config/google-chrome/Default/Bookmarks", ".config/google-chrome/Default/History",
            ".config/google-chrome/Default/Local Extension Settings/a/000003.log", ".config/other-app/auth.json",
        ]
        for profile in (".config/Codex/Default", ".config/Codex/Partitions/codex-browser-app", ".gemini/antigravity-browser-profile/Default",
                        ".config/Antigravity", ".config/Antigravity/Partitions/hub-browser-1", ".config/google-chrome/Default", ".config/google-chrome/Profile 1"):
            kept.append(profile + "/Preferences")
        for root in (".mozilla/firefox/a1b2.default-release", ".config/mozilla/firefox/c3d4.default"):
            gone += [f"{root}/{name}" for name in (
                "cookies.sqlite", "cookies.sqlite-wal", "logins.json", "key4.db", "signedInUser.json", "webappsstore.sqlite",
                "sessionstore.jsonlz4", "sessionstore-backups/recovery.jsonlz4", "storage/default/https+++example.com/ls/data.sqlite")]
            kept += [f"{root}/{name}" for name in (
                "prefs.js", "places.sqlite", "extensions.json", "cert9.db", "storage/default/moz-extension+++1/idb/1.sqlite", "storage/permanent/chrome/idb/1.sqlite")]
        for path in gone + kept:
            write(w / path)
        account_wipe.wipe(self.work, self.browser, live=False)
        self.assertEqual([path for path in gone if os.path.lexists(w / path)], [])
        self.assertEqual([path for path in kept if not (w / path).is_file()], [])

    def test_a_file_in_place_of_a_folder_stops_nothing(self):
        w = self.work
        write(w / ".codex")
        write(w / ".gemini" / "antigravity-browser-profile")
        write(w / ".mozilla" / "firefox" / "a.default" / "prefs.js")
        write(w / ".mozilla" / "firefox" / "a.default" / "storage")
        write(w / ".config" / "google-chrome" / "Default" / "Preferences", "{}")
        write(w / ".config" / "google-chrome" / "Default" / "Network")
        write(self.browser / "LoginProfiles" / "acct" / "cookies.json")
        lstat = Path.lstat

        def linux_lstat(path):
            # Below a file Linux says ENOTDIR, where Windows says ENOENT.
            if any(parent.is_file() for parent in path.parents):
                raise NotADirectoryError(path)
            return lstat(path)

        with mock.patch.object(Path, "lstat", linux_lstat):
            account_wipe.wipe(self.work, self.browser, live=False)
        self.assertFalse((self.browser / "LoginProfiles").exists())

    def test_a_folder_root_cannot_read_stops_nothing(self):
        write(self.work / ".gemini" / "mounted" / "x")
        write(self.work / ".gemini" / "oauth_creds.json")
        iterdir = Path.iterdir

        def refused(path):
            if path.name == "mounted":
                raise PermissionError(path)
            return iterdir(path)

        with mock.patch.object(Path, "iterdir", refused):
            account_wipe.wipe(self.work, self.browser, live=False)
        self.assertFalse((self.work / ".gemini" / "oauth_creds.json").exists())

    def test_the_command_lines_that_write_a_sign_in_back(self):
        for comm, words, ends in (
            ("claude", ["claude"], True),
            ("claude.exe", ["/usr/lib/node_modules/@anthropic-ai/claude-code/bin/claude.exe", "--continue"], True),
            ("codex", ["/usr/lib/node_modules/@openai/codex/vendor/codex", "resume"], True),
            ("node", ["node", "/usr/bin/codex"], True),
            ("node", ["node", "--no-warnings=DEP0040", "/usr/local/bin/gemini"], True),
            ("node-MainThread", ["/usr/bin/node", "/home/dev/.npm-global/bin/gemini"], True),
            ("node", ["node", "/usr/lib/node_modules/@google/gemini-cli/dist/index.js"], True),
            ("agy", ["agy"], True),
            ("bash", ["bash"], False),
            ("node", ["node", "server.js"], False),
            ("vim", ["vim", "/home/dev/x/node_modules/@openai/codex/README.md"], False),
            ("tail", ["tail", "-f", "/home/dev/claude"], False),
            ("", [""], False),
        ):
            self.assertEqual(account_wipe.writes_sign_in(comm, "\0".join(words + [""]).encode()), ends, words)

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
                    mock.patch.object(account_wipe, "stop_sign_in_writers"):
                self.assertEqual(account_wipe.wipe(self.work, self.browser)["status"], "ok")
            self.assertEqual(calls[-1], "stop")
            if tries is not None:
                self.assertEqual(calls, ["lock"] * tries + ["stop"])

    def resetter(self):
        etc = Path(self.temp.name) / "etc"
        etc.mkdir(exist_ok=True)
        return device_reset.DeviceResetter(self.work, self.browser, etc_dir=etc, dbus_dir=etc / "dbus", ext_root=etc / "ext", live_system=False)

    def seed_environment(self, owner):
        w, b = self.work, self.browser
        write(w / ".claude" / ".credentials.json", owner)
        write(w / ".claude" / "projects" / "p" / "session.jsonl", f"history of {owner}")
        write(w / ".claude.json", json.dumps({"oauthAccount": {"emailAddress": owner}, "projects": {owner: {}}}))
        account = w / ".local" / "share" / "workbench" / "claude-accounts" / ("a" * 24) / "config"
        write(account / ".credentials.json", owner)
        write(account / ".claude.json", json.dumps({"oauthAccount": owner, "theme": "dark"}))
        write(w / ".config" / "Claude" / "Preferences", "{}")
        write(w / ".config" / "Claude" / "Cookies", owner)
        write(w / ".local" / "share" / "keyrings" / "login.keyring", owner)
        desktop = w / ".local" / "share" / "desktop-profiles" / ("b" * 24)
        # Opens without the keyring when it came with a migration package.
        for data in (w / ".config" / "Claude", desktop / "data"):
            write(data / "config.json", json.dumps({"oauth:tokenCacheV2": owner, "oauth:everydayRevokeOwed": owner, "scale": 2}))
        write(desktop / "code" / ".credentials.json", owner)
        write(desktop / "data" / "Preferences", "{}")
        write(desktop / "data" / "Network" / "Cookies", owner)
        write(desktop / "home" / ".local" / "share" / "keyrings" / "login.keyring", owner)
        write(b / "profile" / "Default" / "Preferences", "{}")
        write(b / "profile" / "Default" / "Cookies", owner)
        write(b / "profile" / "Default" / "Login Data", owner)
        write(b / "profile" / "Default" / "Bookmarks", f"bookmarks of {owner}")
        write(b / "LoginProfiles" / "acct" / "cookies.json", owner)
        write(b / "phone-profiles" / "p" / "Cookies", owner)

    def holding(self, needle):
        return sorted(path.relative_to(self.temp.name).as_posix() for path in Path(self.temp.name).rglob("*")
                      if path.is_file() and needle in path.read_text(encoding="utf-8", errors="replace"))

    def test_recovery_batches_lose_their_sign_ins_and_still_restore(self):
        resetter = self.resetter()
        items = ["browser_profile", "claude_code", "claude_desktop"]
        self.seed_environment("first-owner")
        first = resetter.reset({"items": items})["batch_id"]
        self.seed_environment("second-owner")
        second = resetter.reset({"items": items})["batch_id"]
        # What a restore replaced is a batch of its own.
        self.seed_environment("third-owner")
        replaced = resetter.restore(second)["replaced_batch_id"]
        self.assertEqual(account_wipe.wipe(self.work, self.browser, live=False)["status"], "ok")
        for owner in ("first-owner", "second-owner", "third-owner"):
            left = self.holding(owner)
            # History, bookmarks and the configuration's project list only.
            self.assertEqual(len(left), 3, left)
            self.assertTrue(any(path.endswith("session.jsonl") for path in left) and any(path.endswith("Bookmarks") for path in left), left)
        self.assertEqual({batch["id"] for batch in resetter.list_batches()}, {first, replaced})

        # The next owner signs in; a restored batch brings no old sign-in.
        self.seed_environment("next-owner")
        for batch in (first, replaced):
            self.assertEqual(resetter.restore(batch)["status"], "ok")
        config = json.loads((self.work / ".claude.json").read_text(encoding="utf-8"))
        self.assertEqual(config, {"projects": {"third-owner": {}}})
        self.assertEqual((self.work / ".claude" / "projects" / "p" / "session.jsonl").read_text(encoding="utf-8"), "history of third-owner")
        self.assertEqual((self.browser / "profile" / "Default" / "Bookmarks").read_text(encoding="utf-8"), "bookmarks of third-owner")
        self.assertFalse((self.work / ".claude" / ".credentials.json").exists())
        for data in (self.work / ".config/Claude", self.work / ".local/share/desktop-profiles" / ("b" * 24) / "data"):
            self.assertEqual(json.loads((data / "config.json").read_text(encoding="utf-8")), {"scale": 2})
        # What only the next owner's data had in the way of sign-ins stays.
        self.assertEqual((self.browser / "LoginProfiles" / "acct" / "cookies.json").read_text(encoding="utf-8"), "next-owner")

    def test_a_batch_without_a_readable_manifest_is_cleared_too(self):
        # A reset stopped between a move and its record, or a damaged one.
        root = self.work / ".device-reset-recovery"
        for name, manifest in (("a" * 32, None), ("b" * 32, "{"), ("c" * 32, '{"entries": [{"stored": [], "original": 1}, 5]}')):
            write(root / name / "claude_code" / "0" / ".credentials.json", "secret")
            write(root / name / "claude_code" / "0" / "history.jsonl", "conversation")
            write(root / name / "browser_profile" / "1" / "acct" / "cookies.json", "secret")
            write(root / name / "claude_desktop" / "4" / "login.keyring", "secret")
            if manifest is not None:
                write(root / name / "manifest.json", manifest)
        write(root / "notes" / "claude_code" / "0" / ".credentials.json", "not a batch")
        account_wipe.wipe(self.work, self.browser, live=False)
        self.assertEqual(self.holding("secret"), [])
        self.assertEqual(len(self.holding("conversation")), 3)
        self.assertEqual(len(self.holding("not a batch")), 1)

    def test_copies_set_aside_lose_their_sign_ins(self):
        share = self.work / ".local" / "share"
        account = share / "workbench" / "claude-accounts" / ("a" * 24)
        grants = account / "private-grants-1766000000000000000"
        write(grants, json.dumps({"mcpOAuth": {"linear": {"refreshToken": "secret"}}}))
        config = json.dumps({"primaryApiKey": "secret", "oauthAccount": {"emailAddress": "secret"}, "projects": {"/w": {}}})
        backups = [
            self.work / ".claude" / "backups" / ".claude.json.backup.1766000000000",
            account / "config" / "backups" / ".claude.json.backup.1766000000000",
            share / "workbench" / "claude-shared" / "backups" / ("a" * 24) / "claude.json-1766000000000000000",
        ]
        for path in backups:
            write(path, config)
        archive = share / "desktop-archives" / "default-abc" / ".config" / "Claude"
        write(archive / "Preferences", "{}")
        write(archive / "Cookies", "secret")
        write(archive / "Local Storage" / "leveldb" / "000003.log", "secret")
        kept = [
            self.work / ".claude" / "commands" / "private-grants-review.md",
            share / "workbench" / "claude-shared" / "backups" / "common" / "settings.json-1766000000000000000",
            archive / "claude_desktop_config.json",
        ]
        for path in kept:
            write(path, "kept")
        account_wipe.wipe(self.work, self.browser, live=False)
        self.assertEqual(self.holding("secret"), [])
        self.assertFalse(grants.exists())
        for path in backups:
            self.assertEqual(json.loads(path.read_text(encoding="utf-8")), {"projects": {"/w": {}}})
        self.assertEqual(len(self.holding("kept")), len(kept))

    def test_places_have_the_names_a_device_reset_gives_them(self):
        homes = {"work": self.work, "browser": self.browser}
        named = {}
        for item, places in device_reset.target_paths(self.work, self.browser).items():
            for index, (root, path) in enumerate(places):
                home = "work" if root == self.work else "browser"
                named[(home, path.relative_to(homes[home]).as_posix())] = f"{item}/{index}"
        for home, place, name, _ in account_wipe.PLACES:
            self.assertEqual(named.get((home, place), ""), name, place)

    def test_nothing_there_is_fine(self):
        self.assertEqual(account_wipe.wipe(self.work, self.browser, live=False)["removed"], 0)


if __name__ == "__main__":
    unittest.main()
