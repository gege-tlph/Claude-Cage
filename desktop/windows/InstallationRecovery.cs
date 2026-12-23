using System.ComponentModel;
using System.Diagnostics;
using System.Runtime.InteropServices;

namespace Cage.Windows;

// The window of a repair (UpdateProgress): it shows that the repair runs,
// and asks when something is in its way. True: try again; false: closed.
internal interface IRecoveryView : IDisposable
{
    // False while it waits for an answer (ShowRequests).
    bool Working { set; }
    Task<bool> Ask(string reason, bool retry, bool releases);
}

// What a repair reaches outside the installation folder; tests put their own
// here.
internal sealed record RecoveryHost(Func<IRecoveryView?> Open, Func<bool> BringForward, Action<string> Start, IAppRegistration Registration,
    string InstallationLock = UpdateInstaller.InstallationMutex)
{
    public static RecoveryHost Real(string target)
    {
        var key = UpdateWait.InstanceKey();
        return new(() => UpdateProgress.OpenRecovery(key, target), () => UpdateProgress.BringForward(key, target), InstallationRecovery.StartApp, new AppRegistration());
    }
}

// Repairs an installation or update that was interrupted while it exchanged
// the program files, when its shortcut is opened. Cage.exe is in the
// installation folder at every moment (installation-files.ps1), but the rest
// may not be: nothing here needs resources, its backend included. The repair
// moves this very program, so a copy in the updates folder does it, like the
// update helper, and then opens the App.
internal static class InstallationRecovery
{
    public const string Argument = "--recover-installation";
    internal const string ReleasesPage = "https://github.com/gege-tlph/Claude-Cage/releases";
    // Set for the App that a repair opens: the copy may still be ending.
    private const string RecoveredVariable = "CAGE_INSTALLATION_RECOVERED";

    [DllImport("user32.dll")] private static extern bool AllowSetForegroundWindow(int process);
    [DllImport("user32.dll", CharSet = CharSet.Unicode)] private static extern int MessageBoxW(IntPtr owner, string text, string title, uint flags);

    public static bool TakeRecovered()
    {
        var recovered = Environment.GetEnvironmentVariable(RecoveredVariable) == "1";
        Environment.SetEnvironmentVariable(RecoveredVariable, null);
        return recovered;
    }

    // An update helper that gave up shows its result until it is closed, and
    // its interrupted installation waits meanwhile. One that works holds the
    // installation lock, apart from moments in between.
    public static bool Abandoned(string target, TimeSpan watch, Func<bool>? working = null)
    {
        var clock = Stopwatch.StartNew();
        do
        {
            if (!UpdateRecovery.Pending(target) || (working ?? UpdateInstaller.InstallationInProgress)()) return false;
            Thread.Sleep(100);
        }
        while (clock.Elapsed < watch);
        return true;
    }

    // Instead of the App's own start: hands over to the copy.
    public static async Task<int> Begin(string target, string executable, RecoveryHost host)
    {
        IRecoveryView? view = null;
        try
        {
            while (true)
            {
                Settled problem;
                try { HandOver(target, executable); return 0; }
                catch (Exception error) when (error is IOException or UnauthorizedAccessException or Win32Exception) { problem = Settled.From(error, AppUpdater.Root); }
                view ??= host.Open();
                if (!await Ask(view, problem)) return 1;
            }
        }
        finally { view?.Dispose(); }
    }

    private static void HandOver(string target, string executable)
    {
        Directory.CreateDirectory(AppUpdater.Root);
        // This name is what starts of the App look for (UpdateWait.RunningHelper)
        // and what a later start deletes.
        var copy = new FileInfo(Path.Combine(AppUpdater.Root, "helper-" + Guid.NewGuid() + ".exe"));
        try
        {
            File.Copy(executable, copy.FullName);
            copy.Refresh();
            if (copy.IsReadOnly) copy.IsReadOnly = false;
            using var self = Process.GetCurrentProcess();
            var start = new ProcessStartInfo(copy.FullName) { UseShellExecute = false, WorkingDirectory = AppUpdater.Root };
            foreach (var argument in new[] { Argument, target, Environment.ProcessId.ToString(), self.StartTime.ToUniversalTime().Ticks.ToString() }) start.ArgumentList.Add(argument);
            // A relative profile must not follow the copy's working directory.
            if (Environment.GetEnvironmentVariable("CLAUDE_CAGE_CONFIG") is { Length: > 0 } profile) start.Environment["CLAUDE_CAGE_CONFIG"] = Path.GetFullPath(profile);
            using var helper = Process.Start(start) ?? throw new IOException("无法启动恢复程序");
            // This start has the foreground from the double click.
            AllowSetForegroundWindow(helper.Id);
        }
        catch
        {
            try { copy.Delete(); } catch (Exception error) when (error is IOException or UnauthorizedAccessException) { }
            throw;
        }
    }

    // In the copy, once the program that started it has let go of Cage.exe.
    public static async Task<int> Run(string target, string parent, string started, RecoveryHost host)
    {
        if (!Path.IsPathFullyQualified(target)) return 2;
        if (int.TryParse(parent, out var id) && long.TryParse(started, out var ticks))
            try
            {
                using var process = Process.GetProcessById(id);
                if (process.StartTime.ToUniversalTime().Ticks == ticks) await process.WaitForExitAsync().WaitAsync(TimeSpan.FromSeconds(30));
            }
            catch (Exception error) when (error is ArgumentException or InvalidOperationException or Win32Exception or TimeoutException) { }
        var exit = await Repair(target, host);
        // Another start is repairing it: its window comes forward instead.
        if (exit == null) host.BringForward();
        return exit ?? 0;
    }

    // Null when an installer, or another repair, holds the installation. Both
    // hold it by the existence of a named object (Cage.nsi).
    private static Mutex? Hold(string installationLock)
    {
        try
        {
            var installation = new Mutex(false, installationLock, out var created);
            if (created) return installation;
            installation.Dispose();
        }
        // Held by a program that runs as administrator.
        catch (UnauthorizedAccessException) { }
        return null;
    }

    // Null when another program works on the installation.
    internal static async Task<int?> Repair(string target, RecoveryHost host)
    {
        IRecoveryView? view = null;
        var held = Hold(host.InstallationLock);
        if (held == null) return null;
        try
        {
            view = host.Open();
            while (true)
            {
                var settled = held == null ? new Settled("installing") : await UpdateInstaller.SettleInterrupted(target);
                // The App would not open, or come straight back here.
                if (settled.Repaired && UpdateRecovery.Missing(target) is { } missing) settled = new Settled("damaged", missing);
                else if (settled.Repaired && UpdateRecovery.Pending(target)) settled = new Settled("failed", UpdateRecovery.Record(target));
                if (settled.Repaired)
                {
                    // The installed version, as the App shows it at its start.
                    var version = FileVersionInfo.GetVersionInfo(Path.Combine(target, "Cage.exe")).ProductVersion ?? "";
                    if (settled.NewVersion) UpdateInstaller.Result(true, "Cage lite 已更新至 " + version);
                    else if (settled != Settled.None) UpdateInstaller.Result(false, UpdateInstaller.UpdateFailure("更新过程被中断", version.Length > 0 ? "仍在用 " + version : ""));
                    UpdateRecovery.RegisterVersion(target, host.Registration);
                    break;
                }
                // The way out can be the installer, which needs the lock.
                held?.Dispose(); held = null;
                if (!await Ask(view, settled)) return 1;
                held = Hold(host.InstallationLock);
            }
            held?.Dispose(); held = null;
            // The App does not start while the lock exists, and brings the
            // window forward instead while there is one.
            while (true)
            {
                view?.Dispose(); view = null;
                try { host.Start(target); return 0; }
                catch (Win32Exception error)
                {
                    view = host.Open();
                    if (!await Ask(view, Settled.From(error, Path.Combine(target, "Cage.exe")))) return 1;
                }
            }
        }
        finally { held?.Dispose(); view?.Dispose(); }
    }

    private static async Task<bool> Ask(IRecoveryView? view, Settled problem)
    {
        var (reason, retry, releases) = Explain(problem);
        if (view != null)
        {
            // An App that was installed into another folder opens meanwhile.
            view.Working = false;
            if (!await view.Ask(reason, retry, releases)) return false;
            view.Working = true;
            return true;
        }
        const uint retryCancel = 0x5, error = 0x10, foreground = 0x10000;
        return MessageBoxW(IntPtr.Zero, InterfaceLanguage.Text("恢复未完成") + "\n\n" + reason + (releases ? "\n" + ReleasesPage : ""), "Cage lite",
            error | foreground | (retry ? retryCancel : 0)) == 4 && retry;
    }

    // What is in the way and what to do about it, whether trying again can
    // help and whether a new installation does.
    internal static (string Reason, bool Retry, bool Releases) Explain(Settled problem) => problem.Outcome switch
    {
        "in_use" => (InterfaceLanguage.Format("{0} 正在被其他程序使用，或没有权限移动。请关闭正在使用它的程序，或重启电脑，然后重试。文件都已保留。", problem.Path), true, false),
        "installing" => (InterfaceLanguage.Text("Cage lite 正在安装、更新或卸载。请等它完成，或关闭安装程序，然后重试。"), true, false),
        "disk_full" => (InterfaceLanguage.Format("{0} 所在的磁盘已满。请清理空间后重试。文件都已保留。", problem.Path), true, false),
        "damaged" => (InterfaceLanguage.Format("程序文件 {0} 缺失或损坏。请从发布页下载安装包，安装到原来的文件夹。配置、项目和环境磁盘都会保留。", problem.Path), false, true),
        "unreadable" => (InterfaceLanguage.Format("记录安装进度的文件 {0} 已损坏。请从发布页下载安装包，安装到另一个文件夹。配置、项目和环境磁盘都会保留。", problem.Path), false, true),
        "unclear" => (InterfaceLanguage.Format("{0} 里的内容与安装进度对不上。请从发布页下载安装包，安装到另一个文件夹。配置、项目和环境磁盘都会保留。", problem.Path), false, true),
        _ => (InterfaceLanguage.Format("处理 {0} 时出错。请重启电脑后重试；仍不行时，从发布页下载安装包，安装到另一个文件夹。配置、项目和环境磁盘都会保留。", problem.Path), true, true),
    };

    internal static ProcessStartInfo AppStartInfo(string target)
    {
        var start = new ProcessStartInfo(Path.Combine(target, "Cage.exe")) { UseShellExecute = false, WorkingDirectory = target };
        start.Environment[RecoveredVariable] = "1";
        return start;
    }

    internal static void StartApp(string target)
    {
        using var app = Process.Start(AppStartInfo(target));
        if (app != null) AllowSetForegroundWindow(app.Id);
    }
}
