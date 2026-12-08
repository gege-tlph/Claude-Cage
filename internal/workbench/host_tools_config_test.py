"""Temporary fixtures only; never inspect the actual user's home."""
import importlib.util
import json
from pathlib import Path
import tempfile
import unittest
from unittest.mock import patch

spec = importlib.util.spec_from_file_location("host_tools_config", Path(__file__).with_name("host_tools_config.py"))
config = importlib.util.module_from_spec(spec)
spec.loader.exec_module(config)

ENTRY = {"type": "http", "url": "http://127.0.0.1:18962/", "headers": {"Authorization": "Bearer t"}}


def ours(current):
    return isinstance(current, dict) and current.get("url") == ENTRY["url"]


class HostToolsConfigTests(unittest.TestCase):
    def setUp(self):
        temporary = tempfile.TemporaryDirectory()
        self.addCleanup(temporary.cleanup)
        self.home = Path(temporary.name)

    def write_json(self, path, value):
        path.parent.mkdir(parents=True, exist_ok=True)
        path.write_text(json.dumps(value))

    def test_every_profile_is_found(self):
        account = self.home / ".local/share/workbench/claude-accounts/work/config"
        account.mkdir(parents=True)
        desktop_code = self.home / ".local/share/desktop-profiles/0123456789abcdef01234567/code"
        desktop_code.mkdir(parents=True)
        self.assertEqual(
            config.profile_files(self.home),
            [self.home / ".claude.json", account / ".claude.json", desktop_code / ".claude.json"],
        )

    def test_entry_is_added_beside_existing_settings(self):
        path = self.home / ".claude.json"
        path.write_text(json.dumps({"theme": "dark", "mcpServers": {"other": {"command": "x"}}}))
        path.chmod(0o640)
        self.assertTrue(config.add_server(path, "computer", ENTRY, ours))
        data = json.loads(path.read_text())
        self.assertEqual(data["theme"], "dark")
        self.assertEqual(data["mcpServers"], {"other": {"command": "x"}, "computer": ENTRY})
        self.assertEqual(path.stat().st_mode & 0o777, 0o640)

    def test_missing_file_is_created_private(self):
        path = self.home / ".claude.json"
        self.assertTrue(config.add_server(path, "computer", ENTRY, ours))
        self.assertEqual(json.loads(path.read_text()), {"mcpServers": {"computer": ENTRY}})
        self.assertEqual(path.stat().st_mode & 0o777, 0o600)

    def test_unchanged_entry_is_not_rewritten(self):
        path = self.home / ".claude.json"
        config.add_server(path, "computer", ENTRY, ours)
        before = path.stat().st_ino
        self.assertFalse(config.add_server(path, "computer", ENTRY, ours))
        self.assertEqual(path.stat().st_ino, before)

    def test_new_token_replaces_the_old_entry(self):
        path = self.home / ".claude.json"
        config.add_server(path, "computer", ENTRY, ours)
        newer = dict(ENTRY, headers={"Authorization": "Bearer u"})
        self.assertTrue(config.add_server(path, "computer", newer, ours))
        self.assertEqual(json.loads(path.read_text())["mcpServers"]["computer"], newer)

    def test_the_users_own_server_of_that_name_is_kept(self):
        path = self.home / ".claude.json"
        own = {"type": "http", "url": "https://example.com/mcp"}
        path.write_text(json.dumps({"mcpServers": {"computer": own}}))
        self.assertFalse(config.add_server(path, "computer", ENTRY, ours))
        self.assertEqual(json.loads(path.read_text())["mcpServers"]["computer"], own)

    def test_unreadable_file_is_left_alone(self):
        path = self.home / ".claude.json"
        path.write_text("{not json")
        self.assertFalse(config.add_server(path, "computer", ENTRY, ours))
        self.assertEqual(path.read_text(), "{not json")
        self.assertEqual([p.name for p in self.home.iterdir()], [".claude.json"])

    def test_desktop_app_gets_a_relay_and_keeps_its_preferences(self):
        desktop = self.home / ".config/Claude"
        desktop.mkdir(parents=True)
        (desktop / "claude_desktop_config.json").write_text(json.dumps({"preferences": {"sidebarMode": "x"}}))
        config.configure(self.home, "computer", ENTRY, "# relay\n")
        config.configure(self.home, "computer", ENTRY, "# relay\n")
        program = self.home / ".local/share/mcp-relay/relay.py"
        endpoint = self.home / ".config/mcp-relay/computer.json"
        self.assertEqual(program.read_text(), "# relay\n")
        self.assertEqual(json.loads(endpoint.read_text()), {"url": ENTRY["url"], "headers": ENTRY["headers"]})
        self.assertEqual(endpoint.stat().st_mode & 0o777, 0o600)
        data = json.loads((desktop / "claude_desktop_config.json").read_text())
        self.assertEqual(data["preferences"], {"sidebarMode": "x"})
        self.assertEqual(data["mcpServers"]["computer"], {"command": "/usr/bin/python3", "args": [str(program), str(endpoint)]})
        self.assertNotIn("Bearer", (desktop / "claude_desktop_config.json").read_text())

    def test_without_the_desktop_app_nothing_is_installed_for_it(self):
        config.configure(self.home, "computer", ENTRY, "# relay\n")
        self.assertFalse((self.home / ".config").exists())
        self.assertFalse((self.home / ".local/share/mcp-relay").exists())
        self.assertIn("computer", json.loads((self.home / ".claude.json").read_text())["mcpServers"])

    def test_removal_takes_back_only_what_was_added(self):
        desktop = self.home / ".config/Claude"
        desktop.mkdir(parents=True)
        (desktop / "claude_desktop_config.json").write_text(json.dumps({"preferences": {"a": 1}}))
        code = self.home / ".claude.json"
        code.write_text(json.dumps({"theme": "dark", "mcpServers": {"other": {"command": "x"}}}))
        config.configure(self.home, "computer", ENTRY, "# relay\n")
        config.unconfigure(self.home, "computer", ENTRY)
        self.assertEqual(json.loads(code.read_text()), {"theme": "dark", "mcpServers": {"other": {"command": "x"}}})
        self.assertEqual(json.loads((desktop / "claude_desktop_config.json").read_text()), {"preferences": {"a": 1}})
        self.assertFalse((self.home / ".config/mcp-relay").exists())
        self.assertFalse((self.home / ".local/share/mcp-relay").exists())

    def test_removal_keeps_the_users_own_server_of_that_name(self):
        code = self.home / ".claude.json"
        own = {"type": "http", "url": "https://example.com/mcp"}
        code.write_text(json.dumps({"mcpServers": {"computer": own}}))
        config.unconfigure(self.home, "computer", ENTRY)
        self.assertEqual(json.loads(code.read_text())["mcpServers"]["computer"], own)

    def test_numbered_desktop_profiles_are_configured_and_cleaned(self):
        default_desktop = self.home / ".config/Claude"
        default_desktop.mkdir(parents=True)
        first = self.home / ".local/share/desktop-profiles/0123456789abcdef01234567/data"
        second = self.home / ".local/share/desktop-profiles/fedcba9876543210fedcba98/data"
        first_code = first.parent / "code"
        first.mkdir(parents=True)
        second.mkdir(parents=True)
        first_code.mkdir(parents=True)
        (first / "claude_desktop_config.json").write_text(json.dumps({"preferences": {"sidebarMode": "chat"}}))
        own_desktop = {"command": "/usr/local/bin/custom"}
        (second / "claude_desktop_config.json").write_text(json.dumps({"mcpServers": {"computer": own_desktop}}))

        config.configure(self.home, "computer", ENTRY, "# relay\n")
        program = self.home / ".local/share/mcp-relay/relay.py"
        endpoint = self.home / ".config/mcp-relay/computer.json"
        expected_relay = {"command": "/usr/bin/python3", "args": [str(program), str(endpoint)]}
        self.assertEqual(json.loads((default_desktop / "claude_desktop_config.json").read_text())["mcpServers"]["computer"], expected_relay)
        first_data = json.loads((first / "claude_desktop_config.json").read_text())
        self.assertEqual(first_data["preferences"], {"sidebarMode": "chat"})
        self.assertEqual(first_data["mcpServers"]["computer"], expected_relay)
        self.assertEqual(json.loads((second / "claude_desktop_config.json").read_text())["mcpServers"]["computer"], own_desktop)
        self.assertEqual(json.loads((first_code / ".claude.json").read_text())["mcpServers"]["computer"], ENTRY)

        config.unconfigure(self.home, "computer", ENTRY)
        self.assertEqual(json.loads((first / "claude_desktop_config.json").read_text()), {"preferences": {"sidebarMode": "chat"}})
        self.assertEqual(json.loads((second / "claude_desktop_config.json").read_text())["mcpServers"]["computer"], own_desktop)
        self.assertEqual(json.loads((first_code / ".claude.json").read_text()), {})
        self.assertFalse((self.home / ".config/mcp-relay").exists())
        self.assertFalse((self.home / ".local/share/mcp-relay").exists())

    def test_numbered_desktop_alone_installs_relay(self):
        numbered = self.home / ".local/share/desktop-profiles/0123456789abcdef01234567/data"
        numbered.mkdir(parents=True)
        config.configure(self.home, "computer", ENTRY, "# relay\n")
        program = self.home / ".local/share/mcp-relay/relay.py"
        endpoint = self.home / ".config/mcp-relay/computer.json"
        self.assertTrue(program.is_file())
        self.assertTrue(endpoint.is_file())
        self.assertEqual(
            json.loads((numbered / "claude_desktop_config.json").read_text())["mcpServers"]["computer"],
            {"command": "/usr/bin/python3", "args": [str(program), str(endpoint)]},
        )
        self.assertFalse((self.home / ".config/Claude").exists())

    def test_host_mode_denies_guest_bash_and_restores_cleanly(self):
        default_settings = self.home / ".claude/settings.json"
        default_settings.parent.mkdir(parents=True)
        default_settings.write_text(json.dumps({"theme": "dark", "permissions": {"deny": ["WebFetch"]}}))

        account = self.home / ".local/share/workbench/claude-accounts/work/config"
        account.mkdir(parents=True)
        # User already denied Bash in this account: turning host mode off must keep it.
        (account / "settings.json").write_text(json.dumps({"permissions": {"deny": ["Bash"]}}))

        desktop_code = self.home / ".local/share/desktop-profiles/0123456789abcdef01234567/code"
        desktop_code.mkdir(parents=True)

        config.configure(self.home, "computer", ENTRY, "# relay\n", host_mode=True)

        self.assertEqual(
            json.loads(default_settings.read_text()),
            {"theme": "dark", "permissions": {"deny": ["WebFetch", "Bash"]}},
        )
        self.assertEqual(
            json.loads((account / "settings.json").read_text()),
            {"permissions": {"deny": ["Bash"]}},
        )
        self.assertEqual(
            json.loads((desktop_code / "settings.json").read_text()),
            {"permissions": {"deny": ["Bash"]}},
        )

        # Turning off commands plugin (host_mode=False) while keeping MCP removes
        # only the Bash deny rules we added.
        config.configure(self.home, "computer", ENTRY, "# relay\n", host_mode=False)
        self.assertEqual(
            json.loads(default_settings.read_text()),
            {"theme": "dark", "permissions": {"deny": ["WebFetch"]}},
        )
        self.assertEqual(
            json.loads((account / "settings.json").read_text()),
            {"permissions": {"deny": ["Bash"]}},
        )
        self.assertEqual(json.loads((desktop_code / "settings.json").read_text()), {})
        self.assertFalse((self.home / ".config/mcp-relay/host-mode.json").exists())

        # Re-enable then unconfigure completely removes both MCP and managed Bash deny.
        config.configure(self.home, "computer", ENTRY, "# relay\n", host_mode=True)
        config.unconfigure(self.home, "computer", ENTRY)
        self.assertEqual(
            json.loads(default_settings.read_text()),
            {"theme": "dark", "permissions": {"deny": ["WebFetch"]}},
        )
        self.assertEqual(
            json.loads((account / "settings.json").read_text()),
            {"permissions": {"deny": ["Bash"]}},
        )
        self.assertFalse((self.home / ".config/mcp-relay").exists())

    # The rule ledger (upstream 7b2b44dd/3d54e640/da862787/0820ef5d), for the
    # Bash deny host mode adds: the user's own rules stay, and a revoke that
    # meets a client rewriting its settings is retried, not lost.
    def test_old_managed_list_is_read_as_owning_the_bash_deny(self):
        settings = self.home / ".claude/settings.json"
        self.write_json(settings, {"permissions": {"deny": ["WebFetch", "Bash"]}})
        state = config.host_mode_state_file(self.home)
        self.write_json(state, {"managed": [str(settings)]})
        config.configure(self.home, "computer", ENTRY, "# relay", host_mode=True)
        self.assertEqual(json.loads(state.read_text()), {"rules": {str(settings): {"deny": ["Bash"]}}})
        config.configure(self.home, "computer", ENTRY, "# relay", host_mode=False)
        self.assertEqual(json.loads(settings.read_text())["permissions"], {"deny": ["WebFetch"]})
        self.assertFalse(state.exists())

    def test_users_own_server_of_that_name_gets_no_bash_deny(self):
        profile = self.home / ".claude.json"
        self.write_json(profile, {"mcpServers": {"computer": {"type": "http", "url": "http://127.0.0.1:9/"}}})
        config.configure(self.home, "computer", ENTRY, "# relay", host_mode=True)
        self.assertFalse((self.home / ".claude/settings.json").exists())
        self.assertFalse(config.host_mode_state_file(self.home).exists())

    def test_bash_revoke_keeps_the_users_copy_across_a_retry(self):
        settings = self.home / ".claude/settings.json"
        other = self.home / ".local/share/workbench/claude-accounts/work/config/settings.json"
        user = {"ask": ["Edit"], "allow": ["Read(./notes)"]}
        self.write_json(settings, {"permissions": user})
        self.write_json(other, {})
        config.configure(self.home, "computer", ENTRY, "# relay", host_mode=True)
        data = json.loads(settings.read_text())
        self.assertEqual(data["permissions"]["deny"], ["Bash"])
        # The user denies Bash too, after host mode did.
        data["permissions"]["deny"].append("Bash")
        self.write_json(settings, data)
        original = other.read_text()
        other.write_text("{")
        with self.assertRaisesRegex(ValueError, "retry permission cleanup"):
            config.unconfigure(self.home, "computer", ENTRY)
        self.assertEqual(json.loads(settings.read_text())["permissions"], {**user, "deny": ["Bash"]})
        other.write_text(original)
        config.unconfigure(self.home, "computer", ENTRY)
        self.assertEqual(json.loads(settings.read_text())["permissions"], {**user, "deny": ["Bash"]})
        self.assertEqual(json.loads(other.read_text()), {})
        self.assertFalse(config.host_mode_state_file(self.home).exists())

    def test_first_enable_does_not_replace_a_settings_file_created_by_the_client(self):
        settings = self.home / ".claude/settings.json"
        user = {"permissions": {"ask": ["Edit"], "deny": ["Bash"]}}
        write = config.write_private

        def create_settings(path, *args, **kwargs):
            if path == settings and not path.exists():
                self.write_json(path, user)
            return write(path, *args, **kwargs)

        with patch.object(config, "write_private", create_settings):
            with self.assertRaises(OSError):
                config.configure(self.home, "computer", ENTRY, "# relay", host_mode=True)
        self.assertEqual(json.loads(settings.read_text()), user)
        config.configure(self.home, "computer", ENTRY, "# relay", host_mode=True)
        config.unconfigure(self.home, "computer", ENTRY)
        self.assertEqual(json.loads(settings.read_text()), user)

    def test_client_writing_the_exact_pending_settings_keeps_ownership(self):
        for existing in (False, True):
            with self.subTest(existing=existing):
                home = self.home / ("existing" if existing else "new")
                settings = home / ".claude/settings.json"
                settings.parent.mkdir(parents=True)
                if existing:
                    self.write_json(settings, {"theme": "dark"})
                write = config.write_private

                def client_finishes_first(path, text, *args, **kwargs):
                    if path == settings:
                        path.write_text(text)
                    return write(path, text, *args, **kwargs)

                with patch.object(config, "write_private", client_finishes_first):
                    with self.assertRaises(OSError):
                        config.configure(home, "computer", ENTRY, "# relay", host_mode=True)
                user = settings.read_bytes()
                self.assertEqual(json.loads(user)["permissions"], {"deny": ["Bash"]})
                config.configure(home, "computer", ENTRY, "# relay", host_mode=True)
                config.unconfigure(home, "computer", ENTRY)
                self.assertEqual(settings.read_bytes(), user)
                self.assertFalse(config.host_mode_state_file(home).exists())

    def test_bash_revoke_retries_when_the_client_changes_its_settings(self):
        settings = self.home / ".claude/settings.json"
        config.configure(self.home, "computer", ENTRY, "# relay", host_mode=True)
        write = config.write_private

        def client_edit(path, *args, **kwargs):
            if path == settings:
                current = json.loads(path.read_text())
                current["permissions"]["ask"] = ["Edit"]
                self.write_json(path, current)
            return write(path, *args, **kwargs)

        with patch.object(config, "write_private", client_edit):
            with self.assertRaises(OSError):
                config.unconfigure(self.home, "computer", ENTRY)
        config.unconfigure(self.home, "computer", ENTRY)
        self.assertEqual(json.loads(settings.read_text()), {"permissions": {"ask": ["Edit"]}})


if __name__ == "__main__":
    unittest.main()
