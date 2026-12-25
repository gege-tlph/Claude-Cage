using System.ComponentModel;
using System.Diagnostics;
using System.Runtime.InteropServices;

namespace Cage.Windows;

// The window of a repair (UpdateProgress): it shows that the repair runs,
// and asks when something is in its way. True: try again; false: closed.
internal interface IRecoveryView : IDisposable
{
    // False while it waits for an answer (ShowRequests); true shows again
    // that the repair runs.
    bool Working { set; }
    Task<bool> Ask(string reason, bool retry, bool releases);
}

// What a repair reaches outside the installation folder; tests put their own
// here.
internal sealed record RecoveryHost(Func<IRecoveryView?> Open, Func<bool> BringForward, Action<string> Start, IAppRegistration Registration,
    string InstallationLock = UpdateInstaller.InstallationMutex)
{
    // The copy is a large file that security software reads first. The start
    // that made it shows a window of its own once that takes noticeable time.
    public TimeSpan CopyLimit { get; init; } = TimeSpan.FromSeconds(60);
    public TimeSpan Unnoticed { get; init; } = TimeSpan.FromSeconds(4);
    // Another program works on the installation and shows no window.
    public Action InUse { get; init; } = InstallationRecovery.SayInUse;
    // Asks when no window can be shown.
    public Func<string, bool, bool, bool> Message { get; init; } = InstallationRecovery.AskInMessage;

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
    [DllImport("wtsapi32.dll", CharSet = CharSet.Unicode, SetLastError = true)]
    private static extern bool WTSSendMessageW(IntPtr server, int session, string title, int titleBytes, string message, int messageBytes, uint style, int seconds, out int response, bool wait);

    public static bool TakeRecovered()
    {
        var recovered = Environment.GetEnvironmentVariable(RecoveredVariable) == "1";
        Environment.SetEnvironmentVariable(RecoveredVariable, null);
        return recovered;
    }

    // Shown by Windows itself, for half a minute at most: a dialog of this
    // program would keep Cage.exe in use, and the installer would stop at it.
    public static void SayInUse()
    {
        const string title = "Cage lite";
        const int currentSession = -1;
        const uint information = 0x40;
        var text = InterfaceLanguage.Text("Cage lite 正在安装、更新或卸载，请等它完成或关闭安装程序后再打开。");
        WTSSendMessageW(IntPtr.Zero, currentSession, title, title.Length * sizeof(char), text, text.Length * sizeof(char), information, 30, out _, false);
    }

    // Instead of the App's own start: hands over to the copy, and stays to
    // say so when that fails, since nobody else would.
    public static async Task<int> Begin(string target, string executable, RecoveryHost host)
    {
        IRecoveryView? view = null;
        try
        {
            while (true)
            {
                var handOver = Task.Run(() => HandOver(target, executable, host.CopyLimit));
                if (await Task.WhenAny(handOver, Task.Delay(host.Unnoticed)) != handOver) view ??= host.Open();
                if (await handOver is not { } problem) return 0;
                view ??= host.Open();
                if (!await Ask(view, host, problem)) return 1;
            }
        }
        finally { view?.Dispose(); }
    }

    // Null once a copy has taken over: its window is there, or it found
    // another program at work.
    private static async Task<Settled?> HandOver(string target, string executable, TimeSpan limit)
    {
        // The App deletes copies that ended when it opens, which an
        // installation that cannot be repaired never lets it do.
        AppUpdater.RemoveFinishedHelpers(AppUpdater.Root);
        UpdateWait.RemoveTemporaryHelpers();
        var problems = new List<Settled>();
        foreach (var folder in UpdateWait.HelperFolders)
        {
            if (await StartCopy(folder, target, executable, limit) is not { } problem) return null;
            problems.Add(problem);
            // Another folder is no faster.
            if (problem.Code == TimedOut) break;
        }
        return Foremost(problems);
    }

    // The one to tell of the failures in each folder: room can be made, and
    // it helps in either.
    internal static Settled Foremost(List<Settled> problems) => problems.Find(problem => problem.Outcome == "disk_full") ?? problems[0];

    private const int TimedOut = 1460; // ERROR_TIMEOUT

    // Nothing of a copy that did not take over stays.
    private static async Task<Settled?> StartCopy(string folder, string target, string executable, TimeSpan limit)
    {
        // This name is what starts of the App look for (UpdateWait.RunningHelper).
        var copy = new FileInfo(Path.Combine(folder, "helper-" + Guid.NewGuid() + ".exe"));
        Process? helper = null;
        var taken = false;
        try
        {
            Directory.CreateDirectory(folder);
            File.Copy(executable, copy.FullName);
            copy.Refresh();
            if (copy.IsReadOnly) copy.IsReadOnly = false;
            // Not deleted by another start before it runs.
            using var keep = new FileStream(copy.FullName, FileMode.Open, FileAccess.Read, FileShare.Read);
            var signalName = @"Local\Cage-recovery-" + Guid.NewGuid().ToString("N");
            using var signal = new EventWaitHandle(false, EventResetMode.ManualReset, signalName);
            using var self = Process.GetCurrentProcess();
            var start = new ProcessStartInfo(copy.FullName) { UseShellExecute = false, WorkingDirectory = folder };
            foreach (var argument in new[] { Argument, target, Environment.ProcessId.ToString(), self.StartTime.ToUniversalTime().Ticks.ToString(), signalName }) start.ArgumentList.Add(argument);
            // The copy finds neither a profile relative to this folder nor
            // the mark of the light client, which has one of its own.
            start.Environment["CLAUDE_CAGE_CONFIG"] = Backend.ConfigPath;
            try { helper = Process.Start(start); }
            catch (Win32Exception error) { return new Settled("not_started", folder, error.NativeErrorCode); }
            if (helper == null) return new Settled("not_started", folder);
            // This start has the foreground from the double click.
            AllowSetForegroundWindow(helper.Id);
            var deadline = UpdateTiming.Awake() + limit;
            while (true)
            {
                var late = UpdateTiming.Awake() >= deadline;
                var ended = helper.HasExited;
                if (taken = signal.WaitOne(0)) return null;
                if (ended || late) return new Settled("not_started", folder, ended ? 0 : TimedOut);
                await Task.Delay(50);
            }
        }
        catch (Exception error)
        {
            var problem = Settled.From(error, folder);
            return problem.Outcome == "disk_full" ? problem : problem with { Outcome = "not_copied" };
        }
        finally
        {
            if (!taken) await Discard(helper, copy);
            helper?.Dispose();
        }
    }

    private static async Task Discard(Process? helper, FileInfo copy)
    {
        try
        {
            if (helper is { HasExited: false }) { helper.Kill(true); await helper.WaitForExitAsync().WaitAsync(TimeSpan.FromSeconds(5)); }
        }
        catch (Exception error) when (error is InvalidOperationException or Win32Exception or TimeoutException or AggregateException) { }
        // Security software may still read the program that just ended.
        for (var attempt = 1; attempt <= 10; attempt++)
            try { copy.Delete(); return; }
            catch (Exception error) when (error is IOException or UnauthorizedAccessException) { await Task.Delay(200); }
    }

    // In the copy. signal: tells the start that made it to end, which is what
    // the repair waits for: that program runs from Cage.exe.
    public static async Task<int> Run(string target, string parent, string started, string signal, RecoveryHost host)
    {
        async Task TakeOver()
        {
            try { if (EventWaitHandle.TryOpenExisting(signal, out var taken)) using (taken) taken.Set(); }
            catch (Exception error) when (error is IOException or UnauthorizedAccessException or WaitHandleCannotBeOpenedException) { }
            if (!int.TryParse(parent, out var id) || !long.TryParse(started, out var ticks)) return;
            try
            {
                using var process = Process.GetProcessById(id);
                if (process.StartTime.ToUniversalTime().Ticks == ticks) await process.WaitForExitAsync().WaitAsync(TimeSpan.FromSeconds(30));
            }
            catch (Exception error) when (error is ArgumentException or InvalidOperationException or Win32Exception or TimeoutException) { }
        }
        if (!Path.IsPathFullyQualified(target)) return 2;
        while (true)
        {
            Settled problem;
            try
            {
                if (await Repair(target, host, TakeOver) is { } exit) return exit;
                // Another start is repairing it, whose window comes forward
                // once it is open, or an installer runs.
                await TakeOver();
                var deadline = UpdateTiming.Awake() + AppStart.WindowOpens;
                while (!host.BringForward())
                {
                    if (UpdateTiming.Awake() >= deadline) { host.InUse(); break; }
                    await Task.Delay(100);
                }
                return 0;
            }
            // The start that made this copy has ended or is about to: whatever
            // went wrong is said here.
            catch (Exception error) { problem = Settled.From(error, target); }
            await TakeOver();
            IRecoveryView? view = null;
            try { view = host.Open(); } catch (Exception) { }
            using (view) if (!await Ask(view, host, problem)) return 1;
        }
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

    // A repaired installation that the App could not open from, or whose start
    // would come straight back here, is not repaired.
    internal static Settled Openable(string target, Settled settled) =>
        !settled.Repaired ? settled
        : UpdateRecovery.Missing(target) is { } missing ? new Settled("damaged", missing)
        : UpdateRecovery.Pending(target) ? new Settled("failed", UpdateRecovery.Record(target))
        : settled;

    // Null when another program works on the installation.
    internal static async Task<int?> Repair(string target, RecoveryHost host, Func<Task>? shown = null)
    {
        IRecoveryView? view = null;
        var held = Hold(host.InstallationLock);
        if (held == null) return null;
        try
        {
            view = host.Open();
            if (shown != null) await shown();
            while (true)
            {
                var settled = held == null ? new Settled("installing") : Openable(target, await UpdateInstaller.SettleInterrupted(target));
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
                if (!await Ask(view, host, settled)) return 1;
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
                    if (!await Ask(view, host, new Settled("failed", Path.Combine(target, "Cage.exe"), error.NativeErrorCode))) return 1;
                }
            }
        }
        finally { held?.Dispose(); view?.Dispose(); }
    }

    // Whether to try again. An installer that starts meanwhile takes over:
    // the window closes, since one of the App itself keeps Cage.exe in use,
    // which the installer replaces. One that was in the way is waited for.
    private static async Task<bool> Ask(IRecoveryView? view, RecoveryHost host, Settled problem)
    {
        var waiting = problem.Outcome == "installing";
        using var answered = new CancellationTokenSource();
        var answer = AskUser(view, host, problem);
        var installer = Task.Run(async () =>
        {
            while (!answered.IsCancellationRequested && UpdateInstaller.InstallationInProgress(host.InstallationLock) == waiting) await Task.Delay(250);
        });
        var first = await Task.WhenAny(answer, installer);
        answered.Cancel();
        await installer;
        if (first == answer) return await answer;
        if (waiting && view != null) view.Working = true;
        return waiting;
    }

    private static async Task<bool> AskUser(IRecoveryView? view, RecoveryHost host, Settled problem)
    {
        var (reason, retry, releases) = Explain(problem);
        if (view == null) return await Task.Run(() => host.Message(reason, retry, releases));
        // An App that was installed into another folder opens meanwhile.
        view.Working = false;
        if (!await view.Ask(reason, retry, releases)) return false;
        view.Working = true;
        return true;
    }

    internal static bool AskInMessage(string reason, bool retry, bool releases)
    {
        const uint retryCancel = 0x5, error = 0x10, foreground = 0x10000;
        return MessageBoxW(IntPtr.Zero, InterfaceLanguage.Text("恢复未完成") + "\n\n" + reason + (releases ? "\n" + ReleasesPage : ""), "Cage lite",
            error | foreground | (retry ? retryCancel : 0)) == 4 && retry;
    }

    // What is in the way and what to do about it, whether trying again can
    // help and whether a new installation does.
    internal static (string Reason, bool Retry, bool Releases) Explain(Settled problem) => problem.Outcome switch
    {
        "in_use" => (InterfaceLanguage.Format("{0} 正在被其他程序使用，或没有权限移动。请关闭正在使用它的程序，或重启电脑，然后重试；仍不行时，从发布页下载安装包，安装到另一个文件夹。配置、项目和环境磁盘都会保留。", problem.Path), true, true),
        "not_copied" => (InterfaceLanguage.Format("恢复程序无法复制到 {0}，可能是没有写入权限，或被安全软件拦截。请重启电脑后重试；仍不行时，从发布页下载安装包，安装到另一个文件夹。配置、项目和环境磁盘都会保留。", problem.Path), true, true),
        "not_started" => (InterfaceLanguage.Text("恢复程序没有启动起来，可能被安全软件拦截了。请重启电脑后重试；仍不行时，从发布页下载安装包，安装到另一个文件夹。配置、项目和环境磁盘都会保留。"), true, true),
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
