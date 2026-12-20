import contextlib
import io
import json
from pathlib import Path
import runpy
import tempfile
import unittest
from unittest import mock

SCRIPT = Path(__file__).with_name("desktop-inspection.py")
DESKTOP, BROWSER = "a" * 24, "b" * 24


def unit(instance, state, result="success", status=0, entered=100, action="start", pid=0):
    session = f"/run/base /run/code persistent {action}"
    return "\n".join([
        f"Id=desktop-{instance}.service", f"ActiveState={state}", f"MainPID={pid}", f"Result={result}", f"ExecMainStatus={status}",
        f"InvocationID=run-{instance[0]}", f"ActiveEnterTimestampMonotonic={entered}",
        "ExecStart={ path=/bin/bash ; argv[]=/bin/bash -c exec session " + session + " ; ignore_errors=no ; start_time=[n/a] ; pid=1 }",
    ])


class DesktopInspectionTest(unittest.TestCase):
    def inspect(self, *units):
        with tempfile.TemporaryDirectory() as temp:
            home = Path(temp)
            for instance in (DESKTOP, BROWSER):
                folder = home / ".local/share/desktop-profiles" / instance
                folder.mkdir(parents=True)
                (folder / "launch.lock").touch()
            out = io.StringIO()
            with mock.patch("subprocess.check_output", return_value="\n\n".join(units) + "\n") as shown, \
                    mock.patch.object(Path, "home", return_value=home), contextlib.redirect_stdout(out):
                runpy.run_path(str(SCRIPT))
            self.assertIn("ExecStart", shown.call_args.args[0][2])
            return json.loads(out.getvalue())

    def test_a_window_that_ended_by_itself_says_how(self):
        seen = self.inspect(unit(DESKTOP, "failed", "exit-code", 137), unit(BROWSER, "failed", "signal", 11, action="browser"))
        self.assertEqual(seen[DESKTOP], {"running": False, "generation": 0, "crash": {
            "failure_id": "run-a", "failure_reason": "exit-code", "failure_status": 137, "memory_mib": 0, "browser": False}})
        self.assertEqual(seen[BROWSER]["crash"], {
            "failure_id": "run-b", "failure_reason": "signal", "failure_status": 11, "memory_mib": 0, "browser": True})

    def test_a_start_that_failed_and_a_slow_close_are_no_crash(self):
        seen = self.inspect(unit(DESKTOP, "failed", "exit-code", 1, entered=0), unit(BROWSER, "failed", "timeout", 15))
        self.assertEqual([seen[DESKTOP], seen[BROWSER]], [{"running": False, "generation": 0}] * 2)

    def test_running_and_closed_windows_have_none(self):
        seen = self.inspect(unit(DESKTOP, "active", pid=42), unit(BROWSER, "inactive"))
        self.assertEqual((seen[DESKTOP]["running"], seen[DESKTOP]["generation"]), (True, 42))
        self.assertNotIn("crash", seen[DESKTOP])
        self.assertNotIn("crash", seen[BROWSER])


if __name__ == "__main__":
    unittest.main()
