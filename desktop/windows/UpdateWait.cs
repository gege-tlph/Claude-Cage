using System.ComponentModel;
using System.Diagnostics;
using System.Security.Cryptography;
using System.Security.Principal;
using System.Text;

namespace Cage.Windows;

// A start of the App while an update replaces it, from a shortcut, the Start
// menu or a pinned taskbar button. It must neither become the App that the
// update then waits for in vain nor hold the program folder that a rollback
// moves.
internal static class UpdateWait
{
    public static string InstallPath => AppContext.BaseDirectory.TrimEnd(Path.DirectorySeparatorChar);

    // One App per user and profile; its update helper uses the same key.
    public static string InstanceKey()
    {
        var sid = WindowsIdentity.GetCurrent().User?.Value ?? Environment.UserName;
        return Convert.ToHexString(SHA256.HashData(Encoding.UTF8.GetBytes(sid + "\0" + Path.GetFullPath(Backend.Root).TrimEnd(Path.DirectorySeparatorChar).ToUpperInvariant())))[..24];
    }

    // Where a copy of this program runs while the installation is exchanged:
    // the private updates folder, or a temporary one of this profile when a
    // repair cannot put or start its copy there.
    public static string[] HelperFolders => [AppUpdater.Root, Path.Combine(Path.GetTempPath(), "Cage-recovery-" + InstanceKey())];

    // Copies that ended; one that runs is locked by Windows and stays.
    public static void RemoveTemporaryHelpers()
    {
        var folder = HelperFolders[1];
        AppUpdater.RemoveFinishedHelpers(folder);
        try { if (Directory.Exists(folder)) Directory.Delete(folder); }
        catch (Exception error) when (error is IOException or UnauthorizedAccessException) { }
    }

    // The path of a helper that runs, null when there is none.
    public static string? RunningHelper()
    {
        var folders = HelperFolders;
        if (!folders.Any(HasHelper)) return null;
        foreach (var process in Process.GetProcesses())
            using (process)
            {
                if (!process.ProcessName.StartsWith("helper-", StringComparison.OrdinalIgnoreCase)) continue;
                try
                {
                    // By its unique name: the temporary folder has two
                    // spellings when the user's name is long.
                    if (process.MainModule?.FileName is { } path && folders.Any(folder => File.Exists(Path.Combine(folder, Path.GetFileName(path))))) return path;
                }
                catch (Exception error) when (error is Win32Exception or InvalidOperationException or NotSupportedException) { }
            }
        return null;
    }

    private static bool HasHelper(string folder)
    {
        try { return Directory.Exists(folder) && Directory.EnumerateFiles(folder, "helper-*.exe").Any(); }
        catch (Exception error) when (error is IOException or UnauthorizedAccessException) { return true; }
    }

    // A helper before 0.2.3: no window of its own to bring forward.
    public static bool Legacy(string helper)
    {
        try { return !UpdatePolicy.IsNewer(FileVersionInfo.GetVersionInfo(helper).ProductVersion ?? "", "0.2.2"); }
        catch (Exception error) when (error is IOException or FileNotFoundException) { return true; }
    }

    // A rollback copies the previous App beside the installation, then writes
    // its receipt and moves the program folders. A folder left by an earlier
    // rollback is older than this one could be.
    public static bool RollingBack(string target)
    {
        try
        {
            if (File.Exists(target + ".cage-installation.json")) return true;
            var parent = Path.GetDirectoryName(target);
            if (parent == null) return false;
            var recent = DateTime.UtcNow - TimeSpan.FromMinutes(30);
            return Directory.EnumerateDirectories(parent, Path.GetFileName(target) + ".restore-*")
                .Any(path => Directory.GetCreationTimeUtc(path) > recent);
        }
        catch (Exception error) when (error is IOException or UnauthorizedAccessException) { return false; }
    }

    // Shows that an update runs until the App it starts is there (the caller
    // then hands over to it), the helper ended, or a rollback began. False
    // when this start must end at once.
    public static bool Wait(string target, string instanceMutex, TimeSpan timeout)
    {
        var proceed = true;
        var finished = false;
        using var window = new UpdateWindow(InterfaceLanguage.Text("正在更新"), []);
        var deadline = DateTime.UtcNow + timeout;
        var nextHelperCheck = DateTime.UtcNow;
        using var timer = new System.Windows.Forms.Timer { Interval = 250 };
        void Finish(bool next) { proceed = next; finished = true; timer.Stop(); window.Close(); }
        timer.Tick += (_, _) =>
        {
            if (RollingBack(target)) { Finish(false); return; }
            if (Mutex.TryOpenExisting(instanceMutex, out var other)) { other.Dispose(); Finish(true); return; }
            if (DateTime.UtcNow >= deadline) { Finish(true); return; }
            if (DateTime.UtcNow < nextHelperCheck) return;
            nextHelperCheck = DateTime.UtcNow.AddSeconds(1);
            if (RunningHelper() == null) Finish(true);
        };
        // Closing the window ends this start; the update continues.
        window.FormClosing += (_, _) => { if (!finished) { proceed = false; timer.Stop(); } };
        timer.Start();
        Application.Run(window);
        return proceed;
    }
}
