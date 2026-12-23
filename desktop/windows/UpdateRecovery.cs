using System.ComponentModel;
using System.Diagnostics;
using System.Security.Cryptography;

namespace Cage.Windows;

// How an interrupted installation was settled (installation-files.ps1): none
// was pending, or the folder has the previous version, the one that was being
// installed, or one with files missing. Otherwise the cause that keeps it from
// being repaired, with the path and Windows' error code.
internal sealed record Settled(string Outcome, string Path = "", int Code = 0)
{
    public static readonly Settled None = new("none");
    public bool Repaired => Outcome is "none" or "previous" or "installed";
    public bool NewVersion => Outcome == "installed";
    // Something the user can clear away, after which the same call works.
    public bool Temporary => Outcome is "in_use" or "disk_full" or "failed";

    // The three lines the script leaves. Null when it could not write them.
    public static Settled? Read(string[] report) => report.Length < 3 || report[0].Length == 0 ? null
        : new Settled(report[0], report[1], int.TryParse(report[2], out var code) ? code : 0);

    public static Settled From(Exception error, string path)
    {
        // Facility 7 carries a Win32 error.
        var code = error is Win32Exception native ? native.NativeErrorCode : (error.HResult & 0x1fff0000) == 0x00070000 ? error.HResult & 0xffff : 0;
        return new Settled(code is 39 or 112 ? "disk_full" : code is 5 or 32 or 33 ? "in_use" : "failed", path, code);
    }
}

// The App's entry in Windows' list of installed apps.
internal interface IAppRegistration
{
    string? Location { get; }
    void SetVersion(string version);
}

[System.Runtime.Versioning.SupportedOSPlatform("windows")]
internal sealed class AppRegistration : IAppRegistration
{
    // Cage.nsi UNINSTALL_KEY, in the 64-bit view as there.
    private const string Entry = @"Software\Microsoft\Windows\CurrentVersion\Uninstall\ClaudeCage";

    private static T Open<T>(bool writable, Func<Microsoft.Win32.RegistryKey?, T> use)
    {
        using var user = Microsoft.Win32.RegistryKey.OpenBaseKey(Microsoft.Win32.RegistryHive.CurrentUser, Microsoft.Win32.RegistryView.Registry64);
        using var key = user.OpenSubKey(Entry, writable);
        return use(key);
    }

    public string? Location => Open(false, key => key?.GetValue("InstallLocation") as string);
    public void SetVersion(string version) => Open(true, key => { key?.SetValue("DisplayVersion", version); return 0; });
}

internal static class UpdateRecovery
{
    public static string BackendPath(string backup) => Path.Combine(backup, "resources", "cage.exe");

    // The record of a file transaction, beside the installation. It has the
    // second name while at most Cage.exe has been exchanged.
    public static string Record(string target) => target + ".cage-installation.json";
    public static bool Pending(string target) => File.Exists(Record(target)) || File.Exists(Record(target) + ".prepared");

    // A program that the App cannot open without, when it is not there.
    public static string? Missing(string target) =>
        new[] { Path.Combine(target, "Cage.exe"), BackendPath(target) }.FirstOrDefault(path => !File.Exists(path));

    // The installer registers a version last: one that was interrupted, or
    // undone, left another. Only an entry of this very folder is changed.
    public static void RegisterVersion(string target, IAppRegistration registration)
    {
        try
        {
            var version = FileVersionInfo.GetVersionInfo(Path.Combine(target, "Cage.exe")).ProductVersion;
            if (!UpdatePolicy.IsVersion(version ?? "") || registration.Location is not { Length: > 0 } location) return;
            if (string.Equals(Path.TrimEndingDirectorySeparator(location), Path.TrimEndingDirectorySeparator(target), StringComparison.OrdinalIgnoreCase))
                registration.SetVersion(version!);
        }
        catch (Exception error) when (error is IOException or UnauthorizedAccessException or System.Security.SecurityException) { }
    }

    // NSIS may reject an update or restore its original directory before it
    // exits. A started installer alone does not mean the App was replaced.
    public static bool OriginalIntact(string target, string backup)
    {
        try
        {
            if (Pending(target) || !Directory.Exists(target) || !Directory.Exists(backup)) return false;
            UpdatePolicy.PlainPath(target); UpdatePolicy.PlainPath(backup);
            if (!File.Exists(Path.Combine(backup, "Cage.exe")) || !File.Exists(Path.Combine(backup, "Cage.install-id"))) return false;
            foreach (var source in Directory.EnumerateFiles(backup, "*", SearchOption.AllDirectories))
            {
                var installed = Path.Combine(target, Path.GetRelativePath(backup, source));
                UpdatePolicy.PlainPath(source); UpdatePolicy.PlainPath(installed);
                using var before = File.OpenRead(source);
                using var after = File.OpenRead(installed);
                if (before.Length != after.Length || !SHA256.HashData(before).AsSpan().SequenceEqual(SHA256.HashData(after))) return false;
            }
            return true;
        }
        catch (IOException) { return false; }
        catch (UnauthorizedAccessException) { return false; }
    }

    // The installed candidate may be unable to start. Use the existing backup's
    // verified controller to check the shared profile and stop any new process.
    public static async Task PrepareRollback(string backup, CancellationToken cancellation = default)
    {
        var (exit, result) = await Backend.JsonAt(BackendPath(backup), ["prepare-update", "--json", "--stop"], cancellation, Backend.StopDeadline);
        if (exit != 0 || result.Text("status") != "prepared")
            throw new IOException("旧版后台无法确认环境已停止，原应用备份已保留");
    }

    // A second start hands its window to the App already running and exits, so
    // the launched process need not be the one showing the candidate. An App
    // left running from the installation restarts the controller that rollback
    // stopped and holds program files open. Only its exact launcher path is
    // matched; other Cage installations keep running.
    public static async Task<bool> StopInstalledApps(string target)
    {
        var launcher = Path.Combine(target, "Cage.exe");
        var stopped = false;
        foreach (var process in Process.GetProcessesByName(Path.GetFileNameWithoutExtension(launcher)))
            using (process)
            {
                if (!string.Equals(ImagePath(process), launcher, StringComparison.OrdinalIgnoreCase)) continue;
                try
                {
                    process.Kill(); stopped = true;
                    await process.WaitForExitAsync().WaitAsync(TimeSpan.FromSeconds(10));
                }
                catch (Exception error) when (error is Win32Exception or InvalidOperationException or TimeoutException) { }
            }
        return stopped;
    }

    // Rollback moves the installed program folders. Windows refuses to move a
    // folder while a process runs an image inside it, which would leave the
    // candidate half detached. Wait for the stopped controller's children.
    public static async Task WaitForInstalledProcesses(string target, TimeSpan timeout)
    {
        var prefix = Path.GetFullPath(target).TrimEnd(Path.DirectorySeparatorChar) + Path.DirectorySeparatorChar;
        var deadline = DateTime.UtcNow + timeout;
        while (RunningFrom(prefix) is { } running)
        {
            if (DateTime.UtcNow >= deadline)
                throw new IOException("新版 Cage lite 的 " + running + " 仍在运行，安装目录尚未改动。请退出 Cage lite 后重试恢复");
            await Task.Delay(250);
        }
    }

    // Detach moves program folders even while a process runs an image inside
    // them, so a candidate started after the installation check runs from the
    // failed folder, where cleanup can neither delete nor move its files. Stop
    // it as before detach. One that keeps running leaves its unchanged program
    // files to the cleanup retention path rather than failing the rollback.
    public static async Task StopDetachedCandidate(string backup, string failed, TimeSpan timeout)
    {
        var prefix = Path.GetFullPath(failed).TrimEnd(Path.DirectorySeparatorChar) + Path.DirectorySeparatorChar;
        if (!await StopInstalledApps(failed) && RunningFrom(prefix) == null) return;
        try { await PrepareRollback(backup); }
        catch (Exception error) when (error is IOException or OperationCanceledException or Win32Exception or UnauthorizedAccessException) { }
        try { await WaitForInstalledProcesses(failed, timeout); }
        catch (IOException) { }
    }

    // The update would only meet the same obstacle. The next start of the App
    // repairs the installation before anything runs from it.
    public static void EnsureNoPendingTransaction(string target)
    {
        if (Pending(target))
            throw new IOException(UpdateInstaller.UpdateFailure("上次中断的安装还没有恢复完", "", "退出 Cage lite，重启电脑后再打开，会自动恢复"));
    }

    private static string? RunningFrom(string prefix)
    {
        foreach (var process in Process.GetProcesses())
            using (process)
                if (ImagePath(process) is { } path && path.StartsWith(prefix, StringComparison.OrdinalIgnoreCase))
                    return Path.GetFileName(path);
        return null;
    }

    private static string? ImagePath(Process process)
    {
        try { return process.MainModule?.FileName; }
        catch (Exception error) when (error is Win32Exception or InvalidOperationException or NotSupportedException) { return null; }
    }

    public static void CleanupDirectory(string? path)
    {
        if (path == null) return;
        try { Directory.Delete(path, true); }
        catch (IOException) { }
        catch (UnauthorizedAccessException) { }
    }

    // This only runs after workbench acknowledgement. Cleanup failures leave
    // files for later removal and cannot change the installation result.
    public static void CleanupAfterSuccess(string backup, string download, string marker)
    {
        CleanupDirectory(backup);
        CleanupDirectory(download);
        try { File.Delete(marker); }
        catch (IOException) { }
        catch (UnauthorizedAccessException) { }
    }
}
