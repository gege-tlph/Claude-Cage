using System.ComponentModel;
using System.Diagnostics;
using System.Globalization;
using System.Security.Cryptography;
using System.Text.Json;

namespace Cage.Windows;

// The window of an update, as the helper drives it; see UpdateProgress.
// Texts are native keys with {0} for a version, so the window translates.
internal interface IUpdateProgressView : IDisposable
{
    void Step(int index, int? percent = null);
    void Status(string format, string version);
    // The update ended without the new version; the window keeps the result
    // until it is closed. canOpen: the installation may be started.
    void Fail(string format, string version, string? detail, string target, bool canOpen);
    // In front again once the App has handed over and closed its window.
    void Raise();
    Task Closed { get; }
}

internal static class UpdateSteps
{
    public const int Backup = 0, StopEnvironment = 1, Install = 2, StartNew = 3;
}

internal static class UpdateInstaller
{
    [System.Runtime.InteropServices.DllImport("user32.dll", CharSet = System.Runtime.InteropServices.CharSet.Unicode)]
    private static extern int MessageBoxW(IntPtr owner, string text, string title, uint flags);
    internal const string InstallationMutex = @"Global\Cage.Installation";

    // NSIS only probes the installed images once before unpacking. A Cage
    // started after that keeps running from the folder detach renames
    // (upstream #1100). The update helper's own window is brought forward
    // before this (Program.Main); this covers any installer run.
    public static bool InstallationInProgress(string installationMutex = InstallationMutex)
    {
        try
        {
            if (!Mutex.TryOpenExisting(installationMutex, out var mutex)) return false;
            mutex.Dispose(); return true;
        }
        catch (UnauthorizedAccessException) { return true; }
        catch (IOException) { return false; }
    }

    public static void VerifyArchive(string path, string hash, string version, string publisher)
    {
        UpdatePolicy.DownloadPath(path, AppUpdater.Root); UpdatePolicy.PlainPath(path);
        if (new FileInfo(path).Length is <= 0 or > (2L << 30)) throw new IOException("安装包大小无效");
        using var stream = new FileStream(path, FileMode.Open, FileAccess.Read, FileShare.Read);
        var actual = Convert.ToHexString(SHA256.HashData(stream));
        if (hash.Length != 64 || !string.Equals(actual, hash, StringComparison.OrdinalIgnoreCase))
            throw new IOException("安装包下载后发生变化，请重新下载");
        Authenticode.SamePublisher(path, publisher);
        var metadata = FileVersionInfo.GetVersionInfo(path);
        // Installers built before the Cage lite rename name the product "Cage".
        if (metadata.ProductName is not ("Cage lite" or "Cage") || metadata.ProductVersion != version)
            throw new IOException("安装包产品身份或版本不匹配");
    }

    // openProgress gets the versions and the installation folder, and may
    // give no window: the update then runs without one, as before 0.2.3.
    // The step a preparation stopped at, as the App asks for it
    // (ReportPreparationFailure). Only these fixed codes cross the pipe: a
    // file system error can name private paths. AlreadyInstalled carries the
    // installed version after a space, checked as a version first.
    internal const string InvalidInstallation = "INVALID_INSTALLATION";
    internal const string AlreadyInstalled = "ALREADY_INSTALLED";
    internal const string InvalidPackage = "INVALID_PACKAGE";
    internal const string ClientChanged = "CLIENT_CHANGED";
    internal const string BackupFailed = "BACKUP_FAILED";

    public static async Task<int> Run(string? installerDiagnostics = null, Func<string, string, IUpdateProgressView?>? openProgress = null)
    {
        InstallPlan? plan = null;
        string? preparationFailure = InvalidInstallation;
        string? backup = null;
        var installerStarted = false;
        var committed = false;
        var succeeded = false;
        Process? launched = null;
        IUpdateProgressView? progress = null;
        StayAwake? awake = null;
        var previousVersion = "";
        // A failure shown in the window stays until it is closed.
        var keepWindow = false;
        try
        {
            using var inputTimeout = new CancellationTokenSource(TimeSpan.FromMinutes(5));
            var line = await Console.In.ReadLineAsync(inputTimeout.Token);
            if (line == null || line.Length > 16384) return 1;
            plan = JsonSerializer.Deserialize<InstallPlan>(line) ?? throw new IOException("安装计划无效");
            if (!Guid.TryParse(plan.Confirmation, out _) || !Path.IsPathFullyQualified(plan.Target) || plan.Target.Contains('"') ||
                plan.Target.TrimEnd(Path.DirectorySeparatorChar) != plan.Target ||
                string.Equals(Path.GetPathRoot(plan.Target), plan.Target, StringComparison.OrdinalIgnoreCase))
                throw new IOException("安装目标无效");
            UpdatePolicy.PlainPath(plan.Target); UpdatePolicy.PlainPath(AppUpdater.Root);
            // Also release an inherited install-directory lock when this helper
            // is invoked by a launcher that did not choose a safe directory.
            Directory.SetCurrentDirectory(AppUpdater.Root);
            if (File.ReadAllText(Path.Combine(plan.Target, "Cage.install-id")).Trim() != "io.github.lee-xeo.claude-cage")
                throw new IOException("请先使用 Cage lite 安装程序安装应用，再自动更新");
            await HealPendingTransaction(plan.Target);
            var original = Path.Combine(plan.Target, "Cage.exe");
            string targetPublisher;
            if (plan.UnsignedSource)
            {
                if (!string.Equals(plan.Publisher, Authenticode.OfficialPublisherKey, StringComparison.Ordinal))
                    throw new IOException("安装计划发布者不匹配");
                targetPublisher = Authenticode.OfficialPublisherKey;
            }
            else
            {
                var ownPublisher = Authenticode.OwnPublisher();
                if (plan.Publisher != ownPublisher) throw new IOException("安装计划发布者不匹配");
                Authenticode.SamePublisher(original, ownPublisher);
                targetPublisher = ownPublisher;
            }
            previousVersion = FileVersionInfo.GetVersionInfo(original).ProductVersion ?? "";
            if (!UpdatePolicy.IsNewer(plan.Version, previousVersion))
            {
                // The installed version is this one or a later one: not a
                // damaged installation.
                if (UpdatePolicy.IsVersion(plan.Version) && UpdatePolicy.IsVersion(previousVersion))
                    preparationFailure = AlreadyInstalled + " " + previousVersion;
                throw new IOException("更新版本必须高于当前安装版本");
            }
            preparationFailure = InvalidPackage;
            VerifyArchive(plan.Archive, plan.Digest, plan.Version, targetPublisher);
            // Hold the verified file open without write/delete sharing until the
            // installer exits. Another process cannot swap it after verification.
            await using var archiveLock = new FileStream(plan.Archive, FileMode.Open, FileAccess.Read, FileShare.Read);
            VerifyArchive(plan.Archive, plan.Digest, plan.Version, targetPublisher);
            preparationFailure = ClientChanged;
            using var parent = Process.GetProcessById(plan.ParentPid);
            if (parent.StartTime.ToUniversalTime().Ticks != plan.ParentStartTicks ||
                !string.Equals(parent.MainModule?.FileName, original, StringComparison.OrdinalIgnoreCase))
                throw new IOException("更新请求进程身份不匹配");
            preparationFailure = BackupFailed;
            backup = Path.Combine(AppUpdater.Root, "previous-" + plan.Confirmation);
            if (Directory.Exists(backup)) throw new IOException("更新备份目录已存在");
            // From here to the new version's confirmation. Before the commit the
            // App still shows its own state; a start of it meanwhile brings
            // this window forward instead of holding the program folder.
            try { progress = openProgress?.Invoke(previousVersion + "  →  " + plan.Version, plan.Target); }
            catch (Exception error) when (error is IOException or InvalidOperationException or UnauthorizedAccessException) { }
            progress?.Step(UpdateSteps.Backup);
            // Preparation is reversible and completes before the controller stops.
            CopyTree(plan.Target, backup);
            if (plan.UnsignedSource)
            {
                var backupBackend = UpdateRecovery.BackendPath(backup);
                UpdatePolicy.PlainPath(backupBackend);
                if (!File.Exists(backupBackend)) throw new IOException("原应用备份缺少必要组件");
            }
            else
            {
                Authenticode.SamePublisher(UpdateRecovery.BackendPath(backup), targetPublisher);
            }
            progress?.Step(UpdateSteps.StopEnvironment);
            preparationFailure = null;
            Console.WriteLine("READY"); await Console.Out.FlushAsync();
            if (await Console.In.ReadLineAsync(inputTimeout.Token) != "COMMIT") return 1;
            committed = true;
            awake = new StayAwake();
            progress?.Step(UpdateSteps.Install, 0);
            await parent.WaitForExitAsync().WaitAsync(TimeSpan.FromSeconds(45));
            progress?.Raise();
            VerifyArchive(plan.Archive, plan.Digest, plan.Version, targetPublisher);
            // NSIS requires /D= to be the final, unquoted argument; the executable
            // path is passed separately and no command shell is involved.
            // The installer writes its phase there, which the window follows.
            var diagnostics = installerDiagnostics ?? Path.Combine(AppUpdater.Root, "install-" + plan.Confirmation + ".json");
            // The update installer takes the patched folder; it checks every
            // file against its own signed list before installing.
            var stage = plan.Stage == null ? "" : $"/STAGE=\"{UpdatePolicy.StagePath(plan.Stage, plan.Archive)}\" ";
            // A record older than this launch belongs to an earlier setup run.
            var installerLaunched = DateTime.UtcNow;
            Exception? stopped = null;
            using (var installer = Process.Start(new ProcessStartInfo(plan.Archive) {
                UseShellExecute = false, CreateNoWindow = true,
                Arguments = "/S /UPDATE " + stage + $"/DIAGNOSTICS=\"{diagnostics}\" " + "/D=" + plan.Target,
                WorkingDirectory = Path.GetDirectoryName(plan.Archive),
            }) ?? throw new IOException("无法启动 Windows 安装器"))
            {
                installerStarted = true;
                var exited = installer.WaitForExitAsync();
                if (!await UpdateTiming.WaitForInstaller(() => exited.IsCompleted, () => InstallerPhase(diagnostics),
                    phase => progress?.Step(UpdateSteps.Install, InstallPercent(phase)), UpdateTiming.Awake, () => Task.WhenAny(exited, Task.Delay(500))))
                {
                    if (!installer.HasExited) installer.Kill(true);
                    await installer.WaitForExitAsync();
                    stopped = new TimeoutException("Windows 安装程序 10 分钟内没有装完");
                }
                else if (installer.ExitCode != 0)
                {
                    if (plan.Stage != null && PatchRefused(diagnostics, installerLaunched)) AppUpdater.SkipPatch(plan.Version);
                    stopped = InstallerRecordedFailure(diagnostics, installerLaunched)
                        ?? new IOException($"Windows 安装程序没有装完就退出了（退出码 {installer.ExitCode}）");
                }
            }
            // One that ended while it exchanged files leaves them to be put
            // right. With the new version complete the update simply goes on.
            if (stopped != null && !await CompletedAfterStop(plan)) throw stopped;
            progress?.Step(UpdateSteps.Install, 100);
            EnsureInstallationComplete(plan.Target);
            Authenticode.SamePublisher(original, targetPublisher);
            if (FileVersionInfo.GetVersionInfo(original).ProductVersion != plan.Version)
                throw new IOException("安装后版本不匹配");
            progress?.Step(UpdateSteps.StartNew);
            var marker = Path.Combine(AppUpdater.Root, "launch-" + plan.Confirmation + ".json");
            if (File.Exists(marker)) File.Delete(marker);
            var launch = new ProcessStartInfo(original) { UseShellExecute = false, WorkingDirectory = plan.Target };
            launch.Environment["CAGE_UPDATE_CONFIRMATION"] = plan.Confirmation;
            launched = Process.Start(launch) ?? throw new IOException("新版 Cage lite 无法启动");
            async Task<bool> Confirmed()
            {
                try
                {
                    if (!File.Exists(marker) || new FileInfo(marker).Length >= 16384) return false;
                    using var confirmation = JsonDocument.Parse(await File.ReadAllTextAsync(marker));
                    return confirmation.RootElement.Text("version") == plan.Version;
                }
                catch (Exception error) when (error is IOException or JsonException) { return false; }
            }
            var ready = await UpdateTiming.WaitForConfirmation(Confirmed, () => launched.HasExited, UpdateTiming.Awake, () => Task.Delay(500));
            if (!ready) throw new IOException($"{plan.Version} 启动后 2 分钟内没有完成启动确认");
            succeeded = true;
            Result(true, "Cage lite 已更新至 " + plan.Version);
            // The new version's window shows now: this one closes before the
            // backup is deleted below, which takes seconds for a large folder.
            // Meanwhile a start of the App must reach the new version, not
            // bring this window forward.
            progress?.Dispose(); progress = null;
            // The currently executing helper cannot delete itself on Windows.
            // Keep this small signed file; the next successful update may remove it.
            return 0;
        }
        catch (Exception error)
        {
            if (succeeded) return 0;
            if (plan != null) AppUpdater.StopAutoInstall(plan.Version);
            // The App shows a preparation failure at once when it asked for
            // its code; the receipt is for older Apps and for outcomes after
            // COMMIT, so the failure is not shown again at the next start.
            if (!committed && plan?.ReportPreparationFailure == true)
            {
                if (preparationFailure != null)
                {
                    try { Console.WriteLine(preparationFailure); await Console.Out.FlushAsync(); }
                    catch (IOException) { } // The App already closed its end of the pipe.
                }
                return 1;
            }
            var detail = error.Message;
            var next = error is InstallerFailureException recorded ? recorded.Next : "重试更新";
            var recoveryIncomplete = false;
            // Neither version was left whole in the installation folder.
            var damaged = false;
            if (committed && plan != null && backup != null)
            {
                progress?.Status("正在恢复 {0}", previousVersion);
                try
                {
                    // NSIS and this helper both require a newly created named
                    // object and retain its handle for the entire transaction.
                    using var installationLock = new Mutex(false, InstallationMutex, out var ownsInstallation);
                    if (!ownsInstallation) throw new IOException("另一个安装或卸载正在进行，已保留更新备份，请等待完成后恢复。");
                    // An installer that was ended while it exchanged files
                    // leaves either version whole from here on. When it cannot,
                    // the backup still can (PrepareRestore).
                    damaged = (await SettleInterrupted(plan.Target)).Outcome == "damaged";
                    if (!damaged) EnsureInstallationComplete(plan.Target);
                    if (UpdateRecovery.OriginalIntact(plan.Target, backup))
                    {
                        if (!plan.UnsignedSource) Authenticode.SamePublisher(Path.Combine(plan.Target, "Cage.exe"), plan.Publisher);
                        Result(false, UpdateFailure(detail, $"仍在用 {previousVersion}", next));
                        UpdateRecovery.CleanupDirectory(backup); backup = null;
                        // The restored App refuses to start while the lock exists.
                        installationLock.Dispose();
                        keepWindow = Finish(progress, plan.Target, "已保留 {0}", previousVersion, detail);
                        return 1;
                    }
                    if (!installerStarted) throw new IOException("原应用在安装前发生变化，备份已保留，请核对安装目录后重试。");
                    // Stop the exact new controller through its lifecycle API before
                    // restoring files. Never kill other Cage instances by name.
                    if (!plan.UnsignedSource) Authenticode.SamePublisher(UpdateRecovery.BackendPath(backup), plan.Publisher);
                    await UpdateRecovery.PrepareRollback(backup);
                    var appStopped = false;
                    if (launched is { HasExited: false }) { launched.Kill(); await launched.WaitForExitAsync(); appStopped = true; }
                    // A stopped App cannot restart the controller; stop the one it
                    // may have started since the first lifecycle request.
                    if (await UpdateRecovery.StopInstalledApps(plan.Target) || appStopped) await UpdateRecovery.PrepareRollback(backup);
                    await UpdateRecovery.WaitForInstalledProcesses(plan.Target, TimeSpan.FromSeconds(30));
                    if (!await RestoreBackup(plan.Target, backup, plan.Confirmation, damaged))
                    {
                        detail += "。原应用无法恢复，已保留新版，程序备份保留在 " + backup;
                        Result(false, "更新未完成：" + detail);
                        backup = null;
                        installationLock.Dispose();
                        keepWindow = Finish(progress, plan.Target, "已保留 {0}", plan.Version, detail);
                        return 1;
                    }
                    UpdateRecovery.CleanupDirectory(backup); backup = null;
                    Result(false, UpdateFailure(detail, $"已恢复 {previousVersion}", next));
                    installationLock.Dispose();
                    keepWindow = Finish(progress, plan.Target, "已恢复 {0}", previousVersion, detail);
                    return 1;
                }
                catch (Exception recovery)
                {
                    recoveryIncomplete = true;
                    // With the backup beside the installation and a record of
                    // the exchange, the next start of Cage.exe goes on with it.
                    if (UpdateRecovery.Pending(plan.Target) && Directory.Exists(RestoreFolder(plan.Target, plan.Confirmation))) damaged = false;
                    detail += "。自动恢复未完成。" + recovery.Message;
                    if (damaged) detail += "。请从发布页下载安装包，安装到原来的文件夹";
                    if (backup != null) detail += "。程序备份保留在 " + backup;
                }
            }
            // Nothing was moved, or everything was put back: the installation
            // opens. Otherwise Cage.exe, which is there all the time, repairs
            // it when it starts (InstallationRecovery).
            var whole = plan != null && !damaged && !UpdateRecovery.Pending(plan.Target) && UpdateRecovery.Missing(plan.Target) == null;
            var repairs = plan != null && UpdateRecovery.Pending(plan.Target) && File.Exists(Path.Combine(plan.Target, "Cage.exe"));
            Result(false, damaged ? UpdateFailure(error.Message, "安装目录里的程序文件不完整", ReinstallHere)
                : repairs ? UpdateFailure(error.Message, "安装目录还没有恢复完", "重启电脑后打开 Cage lite，会自动恢复")
                : recoveryIncomplete ? "更新未完成：" + detail : UpdateFailure(detail, previousVersion.Length > 0 ? $"仍在用 {previousVersion}" : "", next));
            if (recoveryIncomplete && progress != null && plan != null)
            {
                progress.Fail("恢复未完成", "", detail, plan.Target, repairs || whole);
                keepWindow = true;
            }
            else if (recoveryIncomplete && OperatingSystem.IsWindows()) MessageBoxW(IntPtr.Zero, detail, "Cage lite 更新需要恢复", 0x00010010);
            return 1;
        }
        finally
        {
            awake?.Dispose();
            launched?.Dispose();
            if (succeeded && plan != null && backup != null)
                UpdateRecovery.CleanupAfterSuccess(backup, Path.GetDirectoryName(plan.Archive)!, Path.Combine(AppUpdater.Root, "launch-" + plan.Confirmation + ".json"));
            else if (!committed) UpdateRecovery.CleanupDirectory(backup);
            if (progress != null)
            {
                if (keepWindow) await progress.Closed;
                progress.Dispose();
            }
        }
    }

    // The result is shown in the window, which offers to start the App;
    // without a window the App starts at once, as before. True when the
    // window shows it.
    private static bool Finish(IUpdateProgressView? progress, string target, string format, string version, string detail)
    {
        if (progress != null)
        {
            progress.Fail(format, version, detail, target, true);
            return true;
        }
        Process.Start(new ProcessStartInfo(Path.Combine(target, "Cage.exe")) { UseShellExecute = false, WorkingDirectory = target });
        return false;
    }

    private static string RestoreFolder(string target, string id) => target + ".restore-" + id;

    // Puts the backup in the place of the installed version. False when that
    // version could not be moved out of the way: it is there as installed.
    internal static async Task<bool> RestoreBackup(string target, string backup, string id, bool damaged)
    {
        var restored = RestoreFolder(target, id);
        var failed = target + ".failed-" + id;
        var receipt = UpdateRecovery.Record(target);
        await PrepareRestore(target, backup, restored, failed, damaged);
        // The installation folder and its CageData stay in place, as in NSIS:
        // only the other top-level entries move.
        if (!await Detach(target, backup, failed, receipt))
        {
            // There is no whole version to stay with: the record and the copy
            // stay for the next start of the App, which goes on with them.
            if (damaged) throw new IOException("安装目录里的程序文件正被其他程序使用");
            // Each failed detach put every entry back: the folder holds the
            // new version as installed. Finishing the receipt keeps later
            // installations from stopping at it (customer report, 0.2.2); the
            // previous App stays in the backup.
            await PreserveFiles("complete", "", target, receipt);
            UpdateRecovery.CleanupDirectory(restored);
            return false;
        }
        try
        {
            await PreserveFiles("move", failed, restored, receipt);
            await PreserveFiles("attach", restored, target, receipt);
        }
        catch
        {
            // Back to the installed version, as after a detach that failed.
            await SettleInterrupted(target, back: true);
            throw;
        }
        await UpdateRecovery.StopDetachedCandidate(backup, failed, TimeSpan.FromSeconds(30));
        await PreserveFiles("cleanup", failed, target, receipt);
        EnsureInstallationComplete(target);
        return true;
    }

    // The previous App beside the installation, then the record of the
    // exchange. Until the record is there nothing needs the copy, and half of
    // one, as on a full disk, would only look like a rollback that runs
    // (UpdateWait.RollingBack).
    internal static async Task PrepareRestore(string target, string backup, string restored, string failed, bool damaged)
    {
        var recording = false;
        try
        {
            CopyTree(backup, restored);
            // Only now, with a whole version at hand, does the record of the
            // interrupted installation go. Without it the damaged folder would
            // open as if nothing had happened. What is the user's and was
            // moved aside is back in the folder after this.
            if (damaged)
            {
                await SettleInterrupted(target, salvage: true);
                EnsureInstallationComplete(target);
            }
            recording = true;
            await PreserveFiles("prepare", target, restored, UpdateRecovery.Record(target), failed);
        }
        catch when (!recording || !UpdateRecovery.Pending(target))
        {
            UpdateRecovery.CleanupDirectory(restored);
            throw;
        }
    }

    // A start of the App since its processes were stopped holds the program
    // folder (customer report, 0.2.2). Stop it and try again; false when
    // the entries still cannot move.
    private static async Task<bool> Detach(string target, string backup, string failed, string receipt)
    {
        for (var attempt = 1; ; attempt++)
        {
            try
            {
                await PreserveFiles("detach", target, failed, receipt);
                return true;
            }
            catch (IOException) when (attempt < 3)
            {
                try
                {
                    if (await UpdateRecovery.StopInstalledApps(target)) await UpdateRecovery.PrepareRollback(backup);
                    await UpdateRecovery.WaitForInstalledProcesses(target, TimeSpan.FromSeconds(30));
                }
                catch (IOException) { return false; }
            }
            catch (IOException) { return false; }
        }
    }

    private static string PowerShell => Path.Combine(Environment.GetFolderPath(Environment.SpecialFolder.System), "WindowsPowerShell", "v1.0", "powershell.exe");

    // installation-files.ps1, which the installer and recovery both run, needs
    // .NET calls and Add-Type. A WDAC or AppLocker policy that locks PowerShell
    // to ConstrainedLanguage stops it before it runs (upstream 0f11df9a, #1266).
    // Checked before the environment stops.
    internal static async Task RequireFullLanguagePowerShell(string version, CancellationToken cancellation)
    {
        using var process = new Process { StartInfo = Backend.StartInfo(PowerShell, "-NoProfile", "-NonInteractive", "-Command", "$ExecutionContext.SessionState.LanguageMode") };
        if (!process.Start()) throw new IOException(UpdateFailure("Windows PowerShell 无法启动", $"仍在用 {version}"));
        using var abort = cancellation.Register(() => { try { if (!process.HasExited) process.Kill(); } catch (InvalidOperationException) { } });
        var errors = Backend.Drain(process.StandardError, cancellation);
        var mode = await Backend.ReadLimited(process.StandardOutput, 4096, cancellation);
        await process.WaitForExitAsync(cancellation);
        await errors;
        if (process.ExitCode == 0 && mode.Trim() != "FullLanguage")
            throw new IOException(UpdateFailure("Windows PowerShell 被 WDAC 或 AppLocker 策略限制为受限语言模式（ConstrainedLanguage）", $"仍在用 {version}", "请设备管理员调整策略后重试更新"));
    }

    // An earlier rollback that moved nothing left its receipt: archive it,
    // as the installer does, before refusing a receipt that still needs one.
    public static async Task HealPendingTransaction(string target)
    {
        if (!UpdateRecovery.Pending(target)) return;
        var receipt = UpdateRecovery.Record(target);
        if (File.Exists(receipt))
        {
            try { await PreserveFiles("heal", "", target, receipt); }
            catch (IOException) { }
        }
        // An installer rollback that finished but kept its receipt (#1208,
        // upstream 1789a9ed): the helper verifies the old program against it
        // and archives it; anything else keeps the receipt.
        if (File.Exists(receipt))
        {
            try { await PreserveFiles("recover-rollback", "", target, receipt); }
            catch (IOException) { }
        }
        if ((await SettleInterrupted(target)).Outcome == "damaged")
            throw new IOException(UpdateFailure("安装目录里的程序文件不完整", "", ReinstallHere));
        UpdateRecovery.EnsureNoPendingTransaction(target);
    }

    // Completes or undoes an installation that was interrupted while it
    // exchanged files (installation-files.ps1, settle). A program that was
    // just ended, or security software, can hold a file for some seconds.
    // The caller holds the installation mutex. salvage: it installs a whole
    // version right after this. When neither version is whole, the user's files
    // go back into the folder and the record goes; otherwise both stay for the
    // installer, and the outcome is "damaged" in either case.
    internal static TimeSpan InUseLimit = TimeSpan.FromSeconds(10);
    internal static async Task<Settled> SettleInterrupted(string target, bool back = false, bool salvage = false, int attempts = 5)
    {
        // Each try verifies every program file again, which takes seconds: a
        // file that stays in use is reported after two of them at most.
        var watch = Stopwatch.StartNew();
        for (var attempt = 1; ; attempt++)
        {
            var settled = await Settle(target, back, salvage);
            if (settled.Outcome != "in_use" || attempt >= attempts || watch.Elapsed >= InUseLimit) return settled;
            await Task.Delay(1000);
        }
    }

    private static async Task<Settled> Settle(string target, bool back, bool salvage)
    {
        if (!UpdateRecovery.Pending(target)) return Settled.None;
        string[] report = [];
        try
        {
            var arguments = new List<string> { "-Target", target };
            if (back) { arguments.Add("-Direction"); arguments.Add("back"); }
            if (salvage) arguments.Add("-Salvage");
            await RunInstallationFiles("settle", UpdateRecovery.Record(target), arguments, lines => report = lines);
            return Settled.Read(report) ?? Settled.None;
        }
        catch (Exception error) when (error is IOException or UnauthorizedAccessException or Win32Exception or OperationCanceledException)
        {
            return Settled.Read(report) is { Repaired: false } cause ? cause : Settled.From(error, target);
        }
    }

    // The installer ended before its last step. True when settling what it
    // left completed the version this update installs.
    internal static async Task<bool> CompletedAfterStop(InstallPlan plan, string installationMutex = InstallationMutex)
    {
        if (!UpdateRecovery.Pending(plan.Target)) return false;
        using var installationLock = new Mutex(false, installationMutex, out var ownsInstallation);
        if (!ownsInstallation || !(await SettleInterrupted(plan.Target)).NewVersion) return false;
        if (FileVersionInfo.GetVersionInfo(Path.Combine(plan.Target, "Cage.exe")).ProductVersion != plan.Version) return false;
        if (OperatingSystem.IsWindows()) UpdateRecovery.RegisterVersion(plan.Target, new AppRegistration());
        return true;
    }

    // For an installation folder that neither version is whole in.
    private const string ReinstallHere = "从发布页下载安装包，安装到原来的文件夹（配置、项目和环境磁盘会保留）";

    // A failed update in the three-part wording the interface splits back
    // (ui/src/failure-text.mjs; notes/failure-text-audit-2026-11-28.md U2–U4):
    // 「更新失败，原因是{reason}，{仍在用 / 已恢复 版本}。解决建议：重试更新。」
    internal static string UpdateFailure(string reason, string state, string next = "重试更新")
    {
        reason = reason.Trim().TrimEnd('。', '；');
        // A space between Chinese and a Latin word or a number.
        var gap = reason.Length > 0 && char.IsAsciiLetterOrDigit(reason[0]) ? " " : "";
        return "更新失败，原因是" + gap + reason + (state.Length > 0 ? "，" + state : "") + "。解决建议：" + next + "。";
    }

    private static string? InstallerPhase(string diagnostics)
    {
        try
        {
            if (!File.Exists(diagnostics) || new FileInfo(diagnostics).Length > 4096) return null;
            using var stream = new FileStream(diagnostics, FileMode.Open, FileAccess.Read, FileShare.ReadWrite | FileShare.Delete);
            using var document = JsonDocument.Parse(stream);
            return document.RootElement.Text("phase") is { Length: > 0 } phase ? phase : null;
        }
        catch (Exception error) when (error is IOException or UnauthorizedAccessException or JsonException) { return null; }
    }

    // The update installer stopped at taking in the patched folder or checking
    // it against its own list. Any other failure, such as a new version that
    // does not start, says nothing about the patch: it is used again.
    internal static bool PatchRefused(string diagnostics, DateTime notBeforeUtc)
    {
        try
        {
            // As InstallerRecordedFailure: no record of an earlier run.
            if (File.GetLastWriteTimeUtc(diagnostics) < notBeforeUtc.AddSeconds(-2)) return false;
        }
        catch (Exception error) when (error is IOException or UnauthorizedAccessException) { return false; }
        return InstallerPhase(diagnostics) is "copying_patched_application" or "verifying_patched_application";
    }

    // The installer's phases (Cage.nsi InstallPhase) in their order; unpacking
    // the payload takes most of the time. The update installer copies and
    // checks the patched folder instead.
    internal static int? InstallPercent(string? phase) => phase switch
    {
        null or "initializing" or "acquiring_installation_lock" or "checking_powershell_language" or "healing_transaction_record" or "recovering_previous_installation" => 2,
        "checking_destination" => 5,
        "unpacking_application" or "copying_patched_application" or "writing_uninstaller" => 10,
        "verifying_patched_application" => 30,
        "detecting_webview_runtime" => 45,
        "installing_webview_runtime" => 50,
        "closing_reopened_application" => 58,
        "preparing_file_transaction" => 60,
        "moving_previous_application" => 70,
        "moving_personal_files" => 75,
        "publishing_application" => 80,
        "cleaning_previous_application" or "completing_file_transaction" => 88,
        "registering_installation" => 94,
        "trusting_publisher" or "adding_user_path" => 97,
        "completed" => 100,
        _ => null,
    };

    // The images Cage.nsi's ProbeApplicationStopped/CheckStopped probe before
    // replacing an installation, relative to the installation folder.
    internal static readonly string[] ProbedApplicationFiles =
        ["Cage.exe", @"resources\cage.exe", @"resources\mihomo.exe", @"resources\runtime\qemu\qemu-system-x86_64.exe", @"resources\runtime\python\python.exe"];

    // The installer's record of why it stopped, when it names a cause the
    // update can report in place of its exit code. Null for any other record.
    //
    // At checking_destination or rechecking_running_application NSIS probes
    // those images with an exclusive open:
    // - application_file_in_use: another program holds one; the record names it
    //   in busyFile (upstream #1690). The probe cannot tell which process holds
    //   it, so none is named.
    // - application_file_not_writable/<image>:<Win32 error>: the open failed for
    //   another reason, such as permissions, the read-only attribute or security
    //   software (#488).
    // At checking_installer_integrity, before it changes anything:
    // - installer_low_integrity/<RID>: it runs below Medium integrity (8192),
    //   where nothing in the user's folders can be written (#488).
    // A cancelled upgrade that could not be completed appends /complete:<exit>.
    // Only a known relative image is echoed back.
    internal static InstallerFailureException? InstallerRecordedFailure(string path, DateTime notBeforeUtc)
    {
        try
        {
            var record = new FileInfo(path);
            if (!record.Exists || record.Length is 0 or > 16384 || (record.Attributes & FileAttributes.ReparsePoint) != 0) return null;
            // FAT and some network volumes keep two-second write times.
            if (record.LastWriteTimeUtc < notBeforeUtc.AddSeconds(-2)) return null;
            using var document = JsonDocument.Parse(File.ReadAllText(path));
            var root = document.RootElement;
            if (root.ValueKind != JsonValueKind.Object) return null;
            var helperExit = root.Text("helperExit");
            if (helperExit == "application_file_in_use" || helperExit.StartsWith("application_file_in_use/", StringComparison.Ordinal))
                return new InstallerFileInUseException(ProbedApplicationFile(root.Text("busyFile")));
            const string notWritable = "application_file_not_writable/";
            if (helperExit.StartsWith(notWritable, StringComparison.Ordinal))
            {
                var probe = helperExit[notWritable.Length..].Split('/')[0];
                var colon = probe.LastIndexOf(':');
                if (colon < 0 || !Number(probe[(colon + 1)..], out var code)) return null;
                return InstallerFailureException.FileNotWritable(ProbedApplicationFile(probe[..colon]), code);
            }
            const string lowIntegrity = "installer_low_integrity/";
            if (helperExit.StartsWith(lowIntegrity, StringComparison.Ordinal) && Number(helperExit[lowIntegrity.Length..], out var level))
                return InstallerFailureException.LowIntegrity(level);
            return null;
        }
        catch (Exception error) when (error is IOException or UnauthorizedAccessException or JsonException) { return null; }
    }

    private static string? ProbedApplicationFile(string name) =>
        Array.Find(ProbedApplicationFiles, file => string.Equals(file, name, StringComparison.Ordinal));

    private static bool Number(string text, out uint value) =>
        uint.TryParse(text, NumberStyles.None, CultureInfo.InvariantCulture, out value);

    internal static void Result(bool success, string message)
    {
        try
        {
            Directory.CreateDirectory(AppUpdater.Root); UpdatePolicy.PlainPath(AppUpdater.Root);
            File.WriteAllText(Path.Combine(AppUpdater.Root, "last-result.json"), JsonSerializer.Serialize(new { success, message }));
        }
        catch (IOException) { }
        catch (UnauthorizedAccessException) { }
    }

    private static void EnsureInstallationComplete(string target)
    {
        var receipt = UpdateRecovery.Record(target);
        if (!UpdateRecovery.Pending(target) && Directory.Exists(target)) return;
        var message = "安装目录或个人文件仍需恢复，已停止自动启动。再次打开 Cage lite 会继续恢复";
        if (File.Exists(receipt) && new FileInfo(receipt).Length <= 16 * 1024 * 1024)
        {
            try
            {
                using var document = JsonDocument.Parse(File.ReadAllText(receipt));
                foreach (var name in new[] { "stagePath", "backupPath" })
                    if (document.RootElement.Text(name) is { Length: > 0 } path) message += "。保留目录 " + path;
            }
            catch (Exception error) when (error is IOException or JsonException or InvalidOperationException) { }
        }
        throw new IOException(message);
    }

    private static Task PreserveFiles(string operation, string source, string target, string receipt, string? backupPath = null)
    {
        var arguments = new List<string> { "-Source", source, "-Target", target, "-LegacyTarget", "-KeepInPlace", "CageData" };
        if (backupPath != null) { arguments.Add("-Backup"); arguments.Add(backupPath); }
        // The record blocks nothing before something has moved.
        if (operation == "prepare") arguments.Add("-Deferred");
        return RunInstallationFiles(operation, receipt, arguments);
    }

    private static async Task ExtractInstallationFiles(string directory)
    {
        Directory.CreateDirectory(directory);
        await using (var resource = typeof(UpdateInstaller).Assembly.GetManifestResourceStream("Cage.InstallationFiles.ps1")
            ?? throw new IOException("缺少安装文件保留组件"))
        await using (var output = File.Create(Path.Combine(directory, "installation-files.ps1"))) { await resource.CopyToAsync(output); }
        await using (var resource = typeof(UpdateInstaller).Assembly.GetManifestResourceStream("Cage.VerifiedFileDeletion.cs")
            ?? throw new IOException("缺少安装文件校验组件"))
        await using (var output = File.Create(Path.Combine(directory, "verified-file-deletion.cs"))) { await resource.CopyToAsync(output); }
    }

    // Runs one operation of the installer's own script. report gets the lines
    // it leaves about its outcome, also when it fails.
    private static async Task RunInstallationFiles(string operation, string receipt, IEnumerable<string> parameters, Action<string[]>? report = null)
    {
        var name = ".helper-" + Guid.NewGuid().ToString("N");
        var directory = receipt + name;
        try
        {
            // The disk of the installation can be full; repairing it takes
            // none of its space.
            try { await ExtractInstallationFiles(directory); }
            catch (IOException) when (operation == "settle")
            {
                UpdateRecovery.CleanupDirectory(directory);
                directory = Path.Combine(Path.GetTempPath(), "cage" + name);
                await ExtractInstallationFiles(directory);
            }
            var script = Path.Combine(directory, "installation-files.ps1");
            using var deadline = new CancellationTokenSource(TimeSpan.FromMinutes(10));
            var arguments = new List<string> { "-NoProfile", "-ExecutionPolicy", "Bypass", "-File", script, "-Operation", operation, "-Receipt", receipt };
            arguments.AddRange(parameters);
            // Which step and kind of entry stopped it, never a path or name.
            var diagnostic = Path.Combine(directory, "diagnostic.json");
            arguments.Add("-Diagnostics"); arguments.Add(diagnostic);
            var outcome = Path.Combine(directory, "outcome.txt");
            if (report != null) { arguments.Add("-ReportFile"); arguments.Add(outcome); }
            using var process = new Process { StartInfo = Backend.StartInfo(PowerShell, arguments.ToArray()) };
            if (!process.Start()) throw new IOException("无法启动安装文件保留组件");
            using var abort = deadline.Token.Register(() => { try { if (!process.HasExited) process.Kill(); } catch (InvalidOperationException) { } });
            var outputText = Backend.ReadLimited(process.StandardOutput, 65536, deadline.Token);
            var errorText = Backend.ReadLimited(process.StandardError, 65536, deadline.Token);
            await process.WaitForExitAsync(deadline.Token);
            await outputText;
            var error = await errorText;
            if (report != null && File.Exists(outcome)) report(File.ReadAllLines(outcome, System.Text.Encoding.Unicode));
            if (process.ExitCode != 0)
            {
                var reason = "";
                try { if (File.Exists(diagnostic) && new FileInfo(diagnostic).Length <= 8192) reason = " " + File.ReadAllText(diagnostic).Trim(); }
                catch (Exception readError) when (readError is IOException or UnauthorizedAccessException) { }
                throw new IOException("安装文件保留未完成：" + error.Trim() + reason);
            }
        }
        finally
        {
            UpdateRecovery.CleanupDirectory(directory);
        }
    }

    private static void CopyTree(string source, string target)
    {
        source = Path.GetFullPath(source).TrimEnd(Path.DirectorySeparatorChar);
        target = Path.GetFullPath(target).TrimEnd(Path.DirectorySeparatorChar);
        var comparison = OperatingSystem.IsWindows() ? StringComparison.OrdinalIgnoreCase : StringComparison.Ordinal;
        if (string.Equals(source, target, comparison) || target.StartsWith(source + Path.DirectorySeparatorChar, comparison))
            throw new InvalidDataException("更新备份目录位于程序目录内，无法安全备份。请使用完整安装包手动更新。");
        UpdatePolicy.PlainPath(source); UpdatePolicy.PlainPath(target); Directory.CreateDirectory(target);
        HashSet<string>? owned = null;
        var manifest = Path.Combine(source, "Cage.install-files.json");
        if (File.Exists(manifest) && (File.GetAttributes(manifest) & FileAttributes.ReparsePoint) == 0)
        {
            try
            {
                using var document = JsonDocument.Parse(File.ReadAllText(manifest));
                if (document.RootElement.GetProperty("version").GetInt32() == 1)
                {
                    var paths = new HashSet<string>(StringComparer.OrdinalIgnoreCase);
                    foreach (var entry in document.RootElement.GetProperty("files").EnumerateArray())
                    {
                        var path = entry.GetProperty("path").GetString();
                        var digest = entry.GetProperty("sha256").GetString();
                        if (string.IsNullOrEmpty(path) || path.StartsWith('/') || path.Contains('\\') || path.Contains(':') ||
                            path.Split('/').Any(part => part is "." or "..") || digest?.Length != 64 || !digest.All(char.IsAsciiHexDigit))
                            throw new JsonException("Invalid installation file record");
                        paths.Add(path);
                    }
                    if (paths.Count > 0) { paths.Add("Cage.install-files.json"); owned = paths; }
                }
            }
            catch (Exception error) when (error is IOException or JsonException or InvalidOperationException or KeyNotFoundException or FormatException) { }
        }
        long size = 0; var count = 0;
        var pending = new Queue<string>(); pending.Enqueue(source);
        while (pending.TryDequeue(out var directory))
        foreach (var entry in Directory.EnumerateFileSystemEntries(directory))
        {
            var attributes = File.GetAttributes(entry);
            if (++count > 100000) throw new IOException("安装目录文件过多，无法安全备份");
            // User links remain in the installed tree. NSIS and rollback move
            // them with their user subtree, preserving link identity and targets.
            if ((attributes & FileAttributes.ReparsePoint) != 0) continue;
            var relative = Path.GetRelativePath(source, entry);
            var key = relative.Replace(Path.DirectorySeparatorChar, '/');
            if (owned != null && !owned.Contains(key) && !owned.Any(path => path.StartsWith(key + "/", StringComparison.OrdinalIgnoreCase))) continue;
            var destination = Path.Combine(target, relative);
            if ((attributes & FileAttributes.Directory) != 0) { Directory.CreateDirectory(destination); pending.Enqueue(entry); }
            else
            {
                size += new FileInfo(entry).Length;
                if (size > (4L << 30)) throw new IOException("安装目录超过允许的备份大小");
                File.Copy(entry, destination, false);
            }
        }
    }
}

// A cause the installer recorded (InstallerRecordedFailure): the reason and
// the next step of the three-part failure (UpdateFailure). The installer's own
// suggestion, worded for an update.
internal class InstallerFailureException(string reason, string next) : IOException(reason)
{
    public string Next { get; } = next;

    // An image could not be opened for writing; file is null when it is not a
    // known one.
    public static InstallerFailureException FileNotWritable(string? file, uint code) => file == null
        ? new InstallerFailureException($"Windows 安装程序无法写入安装目录中的程序文件（错误码 {code}）",
            "检查安装目录中程序文件的属性和权限，以及安全软件的拦截记录，再重试更新")
        : new InstallerFailureException($"Windows 安装程序无法写入安装目录中的 {file}（错误码 {code}）",
            "检查这个文件的属性和权限，以及安全软件的拦截记录，再重试更新");

    // The update installer may install only the prepared update, so the
    // installer's own suggestion goes to the full installer.
    public static InstallerFailureException LowIntegrity(uint level) => new InstallerFailureException(
        $"Windows 安装程序以低完整性级别运行（{level}）",
        "从发布页下载完整安装包，复制到桌面，在资源管理器里双击复制出来的那份");
}

// The installer found one of the application's images still open (upstream
// #1690): which one, when it is a known image, and what to do about it.
internal sealed class InstallerFileInUseException(string? file) : InstallerFailureException(
    file == null ? "安装目录中的程序文件仍被占用" : $"安装目录中的 {file} 仍被占用",
    file == null
        ? "停止环境后重试更新；环境已停止时，关闭正在使用安装目录文件的其他程序后重试"
        : "停止环境后重试更新；环境已停止时，关闭正在使用此文件的其他程序后重试");
