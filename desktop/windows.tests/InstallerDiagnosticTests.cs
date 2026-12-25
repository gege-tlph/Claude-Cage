using Cage.Windows;

// Issue #1539: NSIS stopped an update with application_file_in_use while another
// process held resources\runtime\qemu\qemu-system-x86_64.exe, and the update
// result only reported exit code 2. The helper now repeats the known relative
// image from the installer record without naming or guessing a process.
internal static class InstallerDiagnosticTests
{
    public static void Run()
    {
        var root = Path.Combine(Path.GetTempPath(), "cage-installer-diagnostic-" + Guid.NewGuid().ToString("N"));
        Directory.CreateDirectory(root);
        var assertions = 0;
        void Check(bool value, string message) { assertions++; if (!value) throw new Exception(message); }
        // The failure the update reports: its reason and what to do, "" when
        // the record names no cause the update can report.
        static string Failure(string path, DateTime notBefore) =>
            UpdateInstaller.InstallerRecordedFailure(path, notBefore) is { } recorded ? recorded.Message + "。" + recorded.Next : "";
        try
        {
            var record = Path.Combine(root, "update-installer.json");
            var started = DateTime.UtcNow;
            string Detail(string json, DateTime? notBefore = null)
            {
                File.WriteAllText(record, json);
                return Failure(record, notBefore ?? started);
            }
            const string qemu = @"resources\runtime\qemu\qemu-system-x86_64.exe";
            // Exactly the bytes NSIS writes, with its escaped separators and CRLF.
            foreach (var phase in new[] { "checking_destination", "rechecking_running_application" })
            {
                var detail = Detail("{\"phase\":\"" + phase + "\",\"status\":\"failed\",\"helperExit\":\"application_file_in_use\",\"busyFile\":\"resources\\\\runtime\\\\qemu\\\\qemu-system-x86_64.exe\"}\r\n");
                Check(detail.Contains(qemu, StringComparison.Ordinal), phase + " did not report the busy QEMU image: " + detail);
                Check(detail.Contains("其他程序", StringComparison.Ordinal), phase + " still only asks to stop the environment: " + detail);
                Check(!detail.Contains(root, StringComparison.OrdinalIgnoreCase) && !detail.Contains("pid", StringComparison.OrdinalIgnoreCase), "detail exposed a full path or guessed a process");
            }
            foreach (var image in UpdateInstaller.ProbedApplicationFiles)
            {
                var detail = Detail(System.Text.Json.JsonSerializer.Serialize(new { phase = "checking_destination", status = "failed", helperExit = "application_file_in_use", busyFile = image }));
                Check(detail.Contains(image, StringComparison.Ordinal), "probed image was not reported: " + image);
            }
            Check(Detail("{\"phase\":\"completing_cancelled_upgrade\",\"status\":\"failed\",\"helperExit\":\"application_file_in_use/complete:1\",\"busyFile\":\"Cage.exe\"}").Contains("Cage.exe"),
                "a failed cancellation lost the busy image");

            // Records from older installers have no busyFile: keep generic advice.
            var legacy = Detail("{\"phase\":\"checking_destination\",\"status\":\"failed\",\"helperExit\":\"application_file_in_use\"}");
            Check(legacy.Length > 0 && !legacy.Contains(@"resources\", StringComparison.Ordinal), "legacy record invented a file: " + legacy);
            // An unknown or absolute name is never echoed back.
            foreach (var busy in new[] { @"C:\\Users\\someone\\secret.exe", @"..\\outside.exe", "notepad.exe", "Cage.exe\\n" })
            {
                var detail = Detail("{\"phase\":\"checking_destination\",\"status\":\"failed\",\"helperExit\":\"application_file_in_use\",\"busyFile\":\"" + busy + "\"}");
                Check(detail.Length > 0 && !detail.Contains("secret", StringComparison.Ordinal) && !detail.Contains("outside", StringComparison.Ordinal) && !detail.Contains("notepad", StringComparison.Ordinal),
                    "unknown busy file was reported: " + detail);
            }
            // Unrelated failures and malformed, oversized or stale records add nothing.
            Check(Detail("{\"phase\":\"unpacking_application\",\"status\":\"failed\",\"helperExit\":\"unpack_files\",\"busyFile\":\"Cage.exe\"}") == "", "unrelated failure reported a busy file");
            Check(Detail("{\"phase\":\"checking_destination\",\"helperExit\":\"application_file_in_use\",\"busyFile\":\"resources\\runtime") == "", "malformed record was used");
            Check(Detail("[]") == "", "non-object record was used");
            Check(Detail("{\"helperExit\":\"application_file_in_use\",\"busyFile\":\"Cage.exe\",\"pad\":\"" + new string('x', 16384) + "\"}") == "", "oversized record was read");
            Check(Detail("{\"helperExit\":\"application_file_in_use\",\"busyFile\":\"Cage.exe\"}", DateTime.UtcNow.AddMinutes(5)) == "", "stale record from an earlier setup was used");

            // Only the steps that take in the patched folder give up the patch.
            foreach (var (phase, refused) in new[] { ("copying_patched_application", true), ("verifying_patched_application", true), ("checking_destination", false), ("preparing_file_transaction", false), ("publishing_application", false), ("completed", false) })
            {
                File.WriteAllText(record, "{\"phase\":\"" + phase + "\",\"status\":\"failed\",\"helperExit\":\"1\"}\r\n");
                Check(UpdateInstaller.PatchRefused(record, started) == refused, "a failure at " + phase + (refused ? " kept" : " gave up") + " the patch");
                Check(!UpdateInstaller.PatchRefused(record, DateTime.UtcNow.AddMinutes(5)), "an earlier setup's record gave up the patch");
            }
            Check(!UpdateInstaller.PatchRefused(Path.Combine(root, "missing.json"), started), "a missing record gave up the patch");

            // #488: an image that cannot be opened for another reason than a
            // sharing violation, and an installer below Medium integrity. The
            // whole text is the one the App shows (ui/src/update-failure.test.mjs).
            string Whole(string json, string state)
            {
                File.WriteAllText(record, json);
                return UpdateInstaller.InstallerRecordedFailure(record, started) is { } recorded
                    ? UpdateInstaller.UpdateFailure(recorded.Message, state, recorded.Next) : "";
            }
            var unwritable = Whole("{\"phase\":\"checking_destination\",\"status\":\"failed\",\"helperExit\":\"application_file_not_writable/resources\\\\cage.exe:5\"}\r\n", "仍在用 0.3.3");
            Check(unwritable == @"更新失败，原因是 Windows 安装程序无法写入安装目录中的 resources\cage.exe（错误码 5），仍在用 0.3.3。解决建议：检查这个文件的属性和权限，以及安全软件的拦截记录，再重试更新。",
                "unwritable image: " + unwritable);
            var unknownImage = Whole("{\"phase\":\"checking_destination\",\"status\":\"failed\",\"helperExit\":\"application_file_not_writable/C:\\\\Users\\\\someone\\\\secret.exe:5\"}", "已恢复 0.3.3");
            Check(unknownImage == "更新失败，原因是 Windows 安装程序无法写入安装目录中的程序文件（错误码 5），已恢复 0.3.3。解决建议：检查安装目录中程序文件的属性和权限，以及安全软件的拦截记录，再重试更新。",
                "unwritable unknown image: " + unknownImage);
            var lowIntegrity = Whole("{\"phase\":\"checking_installer_integrity\",\"status\":\"failed\",\"helperExit\":\"installer_low_integrity/4096\"}\r\n", "仍在用 0.3.3");
            Check(lowIntegrity == "更新失败，原因是 Windows 安装程序以低完整性级别运行（4096），仍在用 0.3.3。解决建议：从发布页下载完整安装包，复制到桌面，在资源管理器里双击复制出来的那份。",
                "low integrity: " + lowIntegrity);
            foreach (var image in UpdateInstaller.ProbedApplicationFiles)
            {
                var detail = Detail(System.Text.Json.JsonSerializer.Serialize(new { phase = "rechecking_running_application", status = "failed", helperExit = "application_file_not_writable/" + image + ":1920" }));
                Check(detail.Contains(image + "（错误码 1920）", StringComparison.Ordinal), "unwritable probed image was not reported: " + detail);
            }
            // A cancelled upgrade that could not complete appends its own exit.
            var cancelled = Detail("{\"phase\":\"completing_cancelled_upgrade\",\"status\":\"failed\",\"helperExit\":\"application_file_not_writable/Cage.exe:5/complete:1\"}");
            Check(cancelled.Contains("Cage.exe（错误码 5）", StringComparison.Ordinal), "a failed cancellation lost the unwritable image: " + cancelled);
            // A record without a usable code or level falls back to the exit code.
            foreach (var helperExit in new[] { "application_file_not_writable/Cage.exe", "application_file_not_writable/Cage.exe:", "application_file_not_writable/Cage.exe:-5",
                "application_file_not_writable/Cage.exe:5x", "installer_low_integrity/", "installer_low_integrity/low", "installer_low_integrity/4096/complete:1", "installer_low_integrity" })
                Check(Detail("{\"helperExit\":\"" + helperExit + "\"}") == "", "malformed cause was reported: " + helperExit);

            File.Delete(record);
            Check(Failure(record, started) == "", "missing record produced a detail");

            // The installer may still hold its record open when the helper looks.
            File.WriteAllText(record, "{\"helperExit\":\"application_file_in_use\",\"busyFile\":\"Cage.exe\"}");
            using (new FileStream(record, FileMode.Open, FileAccess.ReadWrite, FileShare.None))
                Check(!OperatingSystem.IsWindows() || Failure(record, started) == "", "an unreadable record threw instead of being skipped");
        }
        finally { Directory.Delete(root, true); }
        Console.WriteLine($"Installer record diagnostics: {assertions} assertions passed.");
    }
}
