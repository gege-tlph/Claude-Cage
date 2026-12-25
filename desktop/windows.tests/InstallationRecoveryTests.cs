using System.Diagnostics;
using System.Security.Cryptography;
using System.Text.Json;
using Cage.Windows;

// Opening the shortcut after an installation or update was interrupted:
// every state the installer can leave is repaired with its own script and
// the App opens. Temporary folders, no window and no registry; the start of
// the App, the lock and its entry in Windows' list of apps are stand-ins.
internal static class InstallationRecoveryTests
{
    // Written by a copy in place of opening the App.
    private static string OpenedFile => Path.Combine(Backend.Root, "opened.txt");
    private static readonly string Lock = @"Local\Cage-recovery-test-" + Environment.ProcessId;
    private static int assertions;

    private static void Check(bool value, string message)
    {
        assertions++;
        if (!value) throw new Exception(message);
    }

    // Stands in for the window. With a folder it can also be brought forward,
    // as the real one (ShowRequests).
    private sealed class View(Func<string, bool, bool, bool> answer, string? target = null) : IRecoveryView
    {
        public readonly List<string> Asked = [];
        public bool Closed;
        public int Shown;
        private ShowRequests? requests;
        public View Opened() { if (target != null) requests ??= new ShowRequests(Key, target, () => Interlocked.Increment(ref Shown)); return this; }
        public bool Working { set { if (requests != null) requests.Working = value; } }
        // Null: the window stays open until something else closes it.
        public Func<string, bool, bool, bool?> Answer { private get; init; } = (reason, retry, releases) => answer(reason, retry, releases);
        private readonly TaskCompletionSource<bool> closed = new(TaskCreationOptions.RunContinuationsAsynchronously);
        public async Task<bool> Ask(string reason, bool retry, bool releases) { Asked.Add(reason); return Answer(reason, retry, releases) ?? await closed.Task; }
        public void Dispose() { Closed = true; requests?.Dispose(); requests = null; closed.TrySetResult(false); }
    }
    private static readonly string Key = "test-" + Environment.ProcessId;

    private sealed class Registration(string? location) : IAppRegistration
    {
        public string? Location => location;
        public string? Version;
        public void SetVersion(string version) => Version = version;
    }

    private static RecoveryHost Host(View? view, Action<string> start, IAppRegistration? registration = null, string? installationLock = null) =>
        new(() => view?.Opened(), () => throw new InvalidOperationException("nothing to bring forward"), start, registration ?? new Registration(null), installationLock ?? Lock)
        { InUse = () => throw new InvalidOperationException("the installation is in use"), Message = (reason, _, _) => throw new InvalidOperationException("a message instead of a window: " + reason) };

    // The new version's Cage.exe is this program, which has a version.
    private static string NewLauncher => Environment.ProcessPath!;
    private static string NewVersion => FileVersionInfo.GetVersionInfo(NewLauncher).ProductVersion!;

    private static void App(string path, bool newer)
    {
        var version = newer ? "new" : "old";
        Directory.CreateDirectory(Path.Combine(path, "resources"));
        if (newer) File.Copy(NewLauncher, Path.Combine(path, "Cage.exe")); else File.WriteAllText(Path.Combine(path, "Cage.exe"), "launcher old");
        File.WriteAllText(Path.Combine(path, "Cage.install-id"), "io.github.lee-xeo.claude-cage");
        File.WriteAllText(Path.Combine(path, "program.txt"), version);
        File.WriteAllText(Path.Combine(path, "resources", "cage.exe"), "backend " + version);
        File.WriteAllText(Path.Combine(path, "Uninstall.exe"), "uninstaller " + version);
        var files = Directory.EnumerateFiles(path, "*", SearchOption.AllDirectories).Select(file => new {
            path = Path.GetRelativePath(path, file).Replace('\\', '/'),
            sha256 = Convert.ToHexString(SHA256.HashData(File.ReadAllBytes(file))).ToLowerInvariant(),
        }).ToArray();
        File.WriteAllText(Path.Combine(path, "Cage.install-files.json"), JsonSerializer.Serialize(new { version = 1, files }));
    }

    private static string Launcher(string target)
    {
        var path = Path.Combine(target, "Cage.exe");
        if (!File.Exists(path)) return "missing";
        var bytes = File.ReadAllBytes(path);
        return bytes.AsSpan().SequenceEqual(File.ReadAllBytes(NewLauncher)) ? "new" : bytes.AsSpan().SequenceEqual("launcher old"u8) ? "old" : "incomplete";
    }

    private static void CheckWhole(string target, string version, string state)
    {
        Check(Launcher(target) == version, $"{state}: Cage.exe is {Launcher(target)}, not {version}");
        foreach (var (file, content) in new[] { ("program.txt", version), (@"resources\cage.exe", "backend " + version), ("Uninstall.exe", "uninstaller " + version), (@"my project\work.txt", "project"), (@"CageData\disk", "vm disk") })
            Check(File.Exists(Path.Combine(target, file)) && File.ReadAllText(Path.Combine(target, file)) == content, $"{state}: {file} is missing or from another version");
        Check(!UpdateRecovery.Pending(target), state + ": the record stayed");
        var left = Directory.GetFileSystemEntries(Path.GetDirectoryName(target)!).Select(Path.GetFileName).Where(name => name != "Cage").ToArray();
        Check(left.Length == 0, $"{state}: left behind {string.Join(", ", left)}");
    }

    // The installer's transaction up to the named point, by its own script.
    private const string Interrupt = """
        param([string]$Helper, [string]$Root, [string]$States, [string]$Restore)
        $ErrorActionPreference = 'Stop'
        Add-Type -Path (Join-Path (Split-Path $Helper -Parent) 'verified-file-deletion.cs')
        foreach ($state in $States -split ',') {
            $target = "$Root\$state\Cage"; $stage = "$Root\$state\nsaC0DE.tmp"; $backup = "$Root\$state\nsaBEEF.tmp"; $record = "$target.cage-installation.json"
            if ($state -eq 'rollback') { $stage = "$target.restore-$Restore"; $backup = "$target.failed-$Restore" }
            $receipt = @{Receipt = $record}
            & $Helper @receipt -Operation prepare -Target $stage -Source $target -Backup $backup -KeepInPlace CageData -Deferred -LegacyTarget:($state -eq 'rollback')
            if ($state -eq 'prepared') { continue }
            if ($state -eq 'exchanged') {
                [IO.Directory]::CreateDirectory($backup) | Out-Null
                [CageVerifiedFile]::Link("$backup\Cage.exe", "$target\Cage.exe"); [CageVerifiedFile]::Replace("$stage\Cage.exe", "$target\Cage.exe")
                continue
            }
            & $Helper @receipt -Operation detach -Target $backup -Source $target
            if ($state -eq 'half-detached') { [IO.Directory]::Move("$backup\resources", "$target\resources") }
            if ($state -in @('detached', 'half-detached', 'rollback')) { continue }
            & $Helper @receipt -Operation move -Target $stage -Source $backup
            if ($state -eq 'half-attached') { [IO.Directory]::Move("$stage\resources", "$target\resources") }
            if ($state -in @('moved', 'half-attached')) { continue }
            & $Helper @receipt -Operation attach -Target $target -Source $stage
            if ($state -eq 'half-cleaned') {
                $text = [IO.File]::ReadAllText($record)
                [IO.File]::WriteAllText($record, $text.Substring(0, $text.LastIndexOf('}')) + ',"phase":"cleaning"}')
                [IO.File]::Delete("$backup\program.txt"); [IO.File]::Delete("$backup\Cage.exe")
            }
        }
        """;

    private static readonly (string State, string Version)[] States =
        [("prepared", "old"), ("exchanged", "old"), ("half-detached", "old"), ("detached", "old"), ("moved", "old"), ("half-attached", "old"),
            ("attached", "new"), ("half-cleaned", "new"), ("rollback", "new")];

    private static async Task MakeStates(string root, params string[] states)
    {
        foreach (var state in states)
        {
            var folder = Path.Combine(root, state);
            // A rollback replaces a version that did not start with the one
            // before it; here that one is the program with a version.
            App(Path.Combine(folder, "Cage"), false);
            Directory.CreateDirectory(Path.Combine(folder, "Cage", "my project"));
            File.WriteAllText(Path.Combine(folder, "Cage", "my project", "work.txt"), "project");
            Directory.CreateDirectory(Path.Combine(folder, "Cage", "CageData"));
            File.WriteAllText(Path.Combine(folder, "Cage", "CageData", "disk"), "vm disk");
            App(Path.Combine(folder, state == "rollback" ? "Cage.restore-" + Restore : "nsaC0DE.tmp"), true);
        }
        var scripts = Directory.CreateDirectory(Path.Combine(root, "scripts")).FullName;
        foreach (var (resource, name) in new[] { ("Cage.InstallationFiles.ps1", "installation-files.ps1"), ("Cage.VerifiedFileDeletion.cs", "verified-file-deletion.cs") })
        {
            await using var from = typeof(UpdateInstaller).Assembly.GetManifestResourceStream(resource)!;
            await using var to = File.Create(Path.Combine(scripts, name));
            await from.CopyToAsync(to);
        }
        var interrupt = Path.Combine(scripts, "interrupt.ps1");
        File.WriteAllText(interrupt, Interrupt);
        var shell = Path.Combine(Environment.SystemDirectory, "WindowsPowerShell", "v1.0", "powershell.exe");
        using var process = Process.Start(Backend.StartInfo(shell, "-NoProfile", "-ExecutionPolicy", "Bypass", "-File", interrupt,
            "-Helper", Path.Combine(scripts, "installation-files.ps1"), "-Root", root, "-States", string.Join(',', states), "-Restore", Restore))!;
        var output = process.StandardOutput.ReadToEndAsync(); var errors = process.StandardError.ReadToEndAsync();
        await process.WaitForExitAsync().WaitAsync(TimeSpan.FromSeconds(60));
        if (process.ExitCode != 0) throw new Exception("the interrupted installations could not be made: " + await output + await errors);
        Directory.Delete(scripts, true);
    }
    private static readonly string Restore = Guid.NewGuid().ToString();

    public static async Task Run()
    {
        // Never the real profile: AppUpdater.Root follows CLAUDE_CAGE_CONFIG.
        var root = Path.Combine(Path.GetTempPath(), "cage-start-recovery-" + Guid.NewGuid().ToString("N"));
        var saved = Environment.GetEnvironmentVariable("CLAUDE_CAGE_CONFIG");
        Directory.CreateDirectory(Path.Combine(root, "profile"));
        Environment.SetEnvironmentVariable("CLAUDE_CAGE_CONFIG", Path.Combine(root, "profile", "config.json"));
        try
        {
            await EveryState(Path.Combine(root, "states"));
            await Obstacles(Path.Combine(root, "obstacles"));
            await WayOut(Path.Combine(root, "way-out"));
            await OneWindow(Path.Combine(root, "one-window"));
            await RestoreFromBackup(Path.Combine(root, "restore"));
            await RollbackCannotStart(Path.Combine(root, "rollback"));
            await AfterTheInstallerStopped(Path.Combine(root, "helper"));
            await HandOver(Path.Combine(root, "handover"));
            await CopyRun(Path.Combine(root, "copy"));
            await CopyFails(Path.Combine(root, "copy-fails"));
            await CopyGoesElsewhere(Path.Combine(root, "elsewhere"));
            await CopyMeetsTheUnforeseen(Path.Combine(root, "unforeseen"));
            Texts();
            await UpdateWaitTests.RunRecovery();
        }
        finally
        {
            if (Directory.Exists(UpdateWait.HelperFolders[1])) Directory.Delete(UpdateWait.HelperFolders[1], true);
            Environment.SetEnvironmentVariable("CLAUDE_CAGE_CONFIG", saved);
            Directory.Delete(root, true);
        }
        Console.WriteLine($"Interrupted installation at the App's start: {assertions} assertions passed.");
    }

    private static async Task EveryState(string root)
    {
        await MakeStates(root, States.Select(item => item.State).ToArray());
        foreach (var (state, version) in States)
        {
            var target = Path.Combine(root, state, "Cage");
            // What the shortcut opens, before anything is repaired.
            var launcher = Launcher(target);
            Check(launcher == (state == "prepared" ? "old" : "new"), $"{state}: the shortcut opens a Cage.exe that is {launcher}");
            Check(launcher == "new" || !File.Exists(UpdateRecovery.Record(target)), state + ": the previous version meets a record it cannot repair");
            Check(UpdateRecovery.Pending(target), state + ": the interruption goes unnoticed at the start");
            var opened = new List<string>();
            var registration = new Registration(target + Path.DirectorySeparatorChar);
            var view = new View((_, _, _) => false);
            var exit = await InstallationRecovery.Repair(target, Host(view, folder =>
            {
                Check(view.Closed, state + ": the window was open while the App started");
                Check(!Mutex.TryOpenExisting(Lock, out _), state + ": the App started while the installation was locked");
                opened.Add(folder);
            }, registration));
            Check(exit == 0 && view.Asked.Count == 0 && opened.SequenceEqual([target]), $"{state}: the App did not open: {string.Join(" ", view.Asked)}");
            CheckWhole(target, version, state);
            Check(registration.Version == (version == "new" ? NewVersion : null), $"{state}: registered version {registration.Version}");
            // The App shows it; and it keeps a downloaded update from being
            // installed again without a click.
            using var result = JsonDocument.Parse(File.ReadAllText(Path.Combine(AppUpdater.Root, "last-result.json")));
            var message = result.RootElement.Text("message");
            Check(result.RootElement.GetProperty("success").GetBoolean() == (state is "attached" or "half-cleaned"), state + ": the result says " + message);
            if (state is "attached" or "half-cleaned") Check(message == "Cage lite 已更新至 " + NewVersion, message);
            else Check(message == $"更新失败，原因是更新过程被中断{(version == "new" ? "，仍在用 " + NewVersion : "")}。解决建议：重试更新。", message);
            File.Delete(Path.Combine(AppUpdater.Root, "last-result.json"));
        }
        // Another installation's entry in Windows' list is not this one's.
        var other = new Registration(@"D:\Another Cage");
        UpdateRecovery.RegisterVersion(Path.Combine(root, "attached", "Cage"), other);
        UpdateRecovery.RegisterVersion(Path.Combine(root, "attached", "Cage"), new Registration(null));
        Check(other.Version == null, "the version of another installation was changed");
    }

    private static async Task Obstacles(string root)
    {
        await MakeStates(root, "moved", "detached", "attached", "half-attached");
        // A file held by another program: its folder and what to do are
        // shown, and trying again after it was closed opens the App.
        var target = Path.Combine(root, "moved", "Cage");
        var blocked = Path.Combine(root, "moved", "nsaBEEF.tmp", "resources");
        var opened = 0;
        var held = new FileStream(Path.Combine(blocked, "cage.exe"), FileMode.Open, FileAccess.Read, FileShare.Read);
        var view = new View((_, retry, _) => { held.Dispose(); return retry; });
        try
        {
            Check(await InstallationRecovery.Repair(target, Host(view, _ => opened++)) == 0 && opened == 1, "trying again did not open the App");
            Check(view.Asked.Count == 1 && view.Asked[0].Contains(blocked, StringComparison.OrdinalIgnoreCase), "the folder in use was not named: " + string.Join(" ", view.Asked));
            CheckWhole(target, "old", "a file held at first");
        }
        finally { held.Dispose(); }

        // One held for a moment only, as after a program was ended: no question.
        target = Path.Combine(root, "half-attached", "Cage");
        held = new FileStream(Path.Combine(root, "half-attached", "nsaBEEF.tmp", "resources", "cage.exe"), FileMode.Open, FileAccess.Read, FileShare.Read);
        var letGo = Task.Run(async () => { await Task.Delay(4000); held.Dispose(); });
        view = new View((_, _, _) => false);
        try { Check(await InstallationRecovery.Repair(target, Host(view, _ => opened++)) == 0 && opened == 2 && view.Asked.Count == 0, "a file held for a moment stopped the repair: " + string.Join(" ", view.Asked)); }
        finally { await letGo; }
        CheckWhole(target, "old", "a file held for a moment");
        opened = 1;

        // Closing the window changes nothing for the next start.
        target = Path.Combine(root, "detached", "Cage");
        using (new FileStream(Path.Combine(root, "detached", "nsaBEEF.tmp", "resources", "cage.exe"), FileMode.Open, FileAccess.Read, FileShare.Read))
        {
            view = new View((_, _, _) => false);
            Check(await InstallationRecovery.Repair(target, Host(view, _ => opened++)) == 1 && opened == 1 && view.Closed, "a closed window opened the App");
            // On a real installation each try takes seconds: time ends them too.
            var limit = UpdateInstaller.InUseLimit;
            UpdateInstaller.InUseLimit = TimeSpan.FromSeconds(1);
            try
            {
                var settled = UpdateInstaller.SettleInterrupted(target, attempts: 1000);
                Check(await Task.WhenAny(settled, Task.Delay(TimeSpan.FromSeconds(45))) == settled && settled.Result.Outcome == "in_use", "a file that stays in use is not reported");
            }
            finally { UpdateInstaller.InUseLimit = limit; }
        }
        Check(Launcher(target) == "new" && UpdateRecovery.Pending(target), "the next start would not repair the installation");

        // An installer that runs as administrator holds it out of reach.
        {
            var security = new System.Security.AccessControl.MutexSecurity();
            security.AddAccessRule(new(System.Security.Principal.WindowsIdentity.GetCurrent().User!, System.Security.AccessControl.MutexRights.FullControl, System.Security.AccessControl.AccessControlType.Deny));
            using var administrator = MutexAcl.Create(false, Lock, out _, security);
            Check(await InstallationRecovery.Repair(target, Host(null, _ => opened++)) == null && opened == 1 && UpdateRecovery.Pending(target), "the repair went on beside an administrator's installer");
        }

        // A second double click while one start repairs: it does not.
        using (new Mutex(false, Lock))
        {
            view = new View((_, _, _) => false);
            Check(await InstallationRecovery.Repair(target, Host(view, _ => opened++)) == null && !view.Closed && opened == 1, "two starts repaired the installation");
        }
        Check(await InstallationRecovery.Repair(target, Host(null, _ => opened++)) == 0 && opened == 2, "the repair needs its window");
        CheckWhole(target, "old", "after a closed window");
        // A record that stayed would lead the App it opens straight back here.
        Check(InstallationRecovery.Openable(target, new Settled("previous")).Outcome == "previous" && InstallationRecovery.Openable(target, new Settled("in_use", "x")).Outcome == "in_use", "a repaired installation does not open");
        File.WriteAllText(UpdateRecovery.Record(target), "{}");
        Check(InstallationRecovery.Openable(target, new Settled("previous")) == new Settled("failed", UpdateRecovery.Record(target)), "the App opens with the record still there");
        File.Delete(UpdateRecovery.Record(target));

        // Files are missing and the previous version is gone: only a new
        // installation helps. Its record stays, so that every start says so.
        target = Path.Combine(root, "attached", "Cage");
        File.Delete(Path.Combine(target, "resources", "cage.exe"));
        File.Delete(Path.Combine(root, "attached", "nsaBEEF.tmp", "program.txt"));
        var offered = (Retry: true, Releases: false);
        view = new View((_, retry, releases) => { offered = (retry, releases); return false; });
        for (var start = 1; start <= 2; start++)
        {
            Check(await InstallationRecovery.Repair(target, Host(view, _ => opened++)) == 1 && opened == 2, "a damaged App was opened");
            Check(view.Asked.Count == start && offered == (false, true) && view.Asked[^1].Contains(@"resources", StringComparison.Ordinal), $"start {start} of a damaged App does not lead to a new installation: " + string.Join(" ", view.Asked));
            Check(UpdateRecovery.Pending(target) && File.Exists(Path.Combine(target, "my project", "work.txt")), "a damaged App is taken for a whole one or cost a project");
        }

        // Without a record a program can be missing as well, or the repair
        // leaves no Cage.exe: the window still says what to do instead of an
        // App that cannot open.
        target = Path.Combine(root, "no-record", "Cage");
        App(target, true);
        foreach (var gone in new[] { @"resources\cage.exe", "Cage.exe" })
        {
            File.Delete(Path.Combine(target, gone));
            offered = (true, false);
            Check(await InstallationRecovery.Run(target, "0", "0", "none", Host(view, _ => opened++)) == 1 && opened == 2 && offered == (false, true), $"without {gone} the App was opened");
            Check(view.Asked[^1].Contains(Path.Combine(target, gone), StringComparison.Ordinal), "the missing program is not named: " + view.Asked[^1]);
            File.WriteAllText(Path.Combine(target, @"resources\cage.exe"), "backend");
        }
    }

    // The window sends the user to the installer: while it is open the
    // installer can take the lock and the App opens from another folder, but
    // a start from this folder still leads to the window.
    private static async Task WayOut(string root)
    {
        await MakeStates(root, "attached", "moved", "detached", "half-attached", "half-detached");
        string Folder(string state) => Path.Combine(root, state, "Cage");
        File.Delete(Path.Combine(Folder("attached"), "resources", "cage.exe"));
        File.Delete(Path.Combine(root, "attached", "nsaBEEF.tmp", "program.txt"));
        File.WriteAllText(UpdateRecovery.Record(Folder("moved")), "");
        var record = UpdateRecovery.Record(Folder("detached"));
        File.WriteAllText(record, File.ReadAllText(record).Replace("nsaBEEF.tmp", @"..\\nsaBEEF.tmp"));
        using var held = new FileStream(Path.Combine(root, "half-attached", "nsaBEEF.tmp", "resources", "cage.exe"), FileMode.Open, FileAccess.Read, FileShare.Read);
        var other = Path.Combine(root, "elsewhere", "Cage");
        foreach (var state in new[] { "attached", "moved", "detached", "half-attached" })
        {
            var target = Folder(state);
            var asked = 0;
            View? view = null;
            view = new View((_, retry, _) =>
            {
                asked++;
                using (var installer = new Mutex(false, Lock, out var taken)) Check(taken, state + ": the window blocks the installer that it asks for");
                Check(!ShowRequests.BringForward(Key) && !ShowRequests.BringForward(Key, other), state + ": the App in another folder does not open");
                var before = Volatile.Read(ref view!.Shown);
                Check(ShowRequests.BringForward(Key, target.ToUpperInvariant() + @"\"), state + ": a start from this folder does not lead to the window");
                Check(SpinWait.SpinUntil(() => Volatile.Read(ref view!.Shown) > before, 5000), state + ": the window did not come forward");
                return retry && asked == 1;
            }, target);
            var host = Host(view, _ => throw new Exception(state + ": a damaged App was opened"));
            host = host with { Open = () =>
            {
                var opened = view.Opened();
                Check(ShowRequests.BringForward(Key), state + ": a start from any folder does not lead to the repair while it works");
                Check(Mutex.TryOpenExisting(Lock, out var working), state + ": the repair works without the lock");
                working!.Dispose();
                return opened;
            } };
            Check(await InstallationRecovery.Repair(target, host) == 1 && asked == (state == "half-attached" ? 2 : 1), $"{state}: asked {asked} times: {string.Join(" ", view.Asked)}");
            Check(!ShowRequests.BringForward(Key, target) && !Mutex.TryOpenExisting(Lock, out _), state + ": something of the closed window stayed");
        }
        held.Dispose();

        // Trying again while an installer runs changes nothing and says so;
        // after it ended the repair goes on, with or without a click.
        foreach (var click in new[] { true, false })
        {
            var state = click ? "half-attached" : "half-detached";
            var target = Folder(state);
            using var blocked = new FileStream(Path.Combine(root, state, "nsaBEEF.tmp", click ? @"resources\cage.exe" : "program.txt"), FileMode.Open, FileAccess.Read, FileShare.Read);
            Mutex? installer = null;
            var opened = 0;
            var view = new View((_, _, _) => false, target) { Answer = (reason, retry, releases) =>
            {
                if (installer == null) { installer = new Mutex(false, Lock); blocked.Dispose(); return true; }
                Check((reason, retry, releases) == InstallationRecovery.Explain(new Settled("installing")), "a running installer is not named: " + reason);
                Check(UpdateRecovery.Pending(target), "the repair went on beside an installer");
                if (click) { installer.Dispose(); return true; }
                _ = Task.Delay(1000).ContinueWith(_ => installer.Dispose());
                return null;
            } };
            Check(await InstallationRecovery.Repair(target, Host(view, _ => opened++)) == 0 && opened == 1 && view.Asked.Count == 2, "the repair did not go on after the installer: " + string.Join(" ", view.Asked));
            CheckWhole(target, "old", "after an installer that ran meanwhile");
        }
    }

    // The installer was ended, and neither the new nor the previous version is
    // whole any more. The update helper still has its own copy of the previous
    // one and puts it in place, with the user's files.
    private static async Task RestoreFromBackup(string root)
    {
        await MakeStates(root, "half-attached", "half-detached", "moved");
        var backup = Path.Combine(root, "previous");
        App(backup, false);
        string Damage(string state)
        {
            var folder = Path.Combine(root, state);
            foreach (var part in new[] { "nsaBEEF.tmp", "nsaC0DE.tmp" }) File.Delete(Path.Combine(folder, part, "program.txt"));
            return Path.Combine(folder, "Cage");
        }
        var id = Guid.NewGuid().ToString();
        var target = Damage("half-attached");
        Check((await UpdateInstaller.SettleInterrupted(target)).Outcome == "damaged" && UpdateRecovery.Pending(target), "the fixture has a whole version");
        Check(!UpdateRecovery.OriginalIntact(target, backup), "a damaged installation counts as the previous version");
        // Another update does not start on it, and does not promise a repair.
        var refused = "";
        try { await UpdateInstaller.HealPendingTransaction(target); } catch (IOException error) { refused = error.Message; }
        Check(refused == "更新失败，原因是安装目录里的程序文件不完整。解决建议：从发布页下载安装包，安装到原来的文件夹（配置、项目和环境磁盘会保留）。", "an update of a damaged installation says: " + refused);
        Check(await UpdateInstaller.RestoreBackup(target, backup, id, damaged: true), "the backup was not put in place");
        CheckWhole(target, "old", "restored from the helper's backup");

        // The copy cannot be made: what is there stays as it is, and the next
        // start still leads to a new installation.
        target = Damage("half-detached");
        using (new FileStream(Path.Combine(backup, "resources", "cage.exe"), FileMode.Open, FileAccess.Read, FileShare.None))
        {
            var stopped = false;
            try { await UpdateInstaller.RestoreBackup(target, backup, id, damaged: true); } catch (IOException) { stopped = true; }
            Check(stopped && !Directory.Exists(target + ".restore-" + id), "a copy that failed stayed beside a damaged installation");
        }
        var view = new View((_, _, _) => false);
        Check(UpdateRecovery.Pending(target) && await InstallationRecovery.Repair(target, Host(view, _ => throw new Exception("a damaged App was opened"))) == 1 && view.Asked.Count == 1, "a damaged installation opens as if nothing had happened");

        // The damaged version cannot be moved away: the next start goes on
        // with the copy.
        target = Damage("moved");
        Directory.CreateDirectory(Path.Combine(target, "held"));
        File.WriteAllText(Path.Combine(target, "held", "note.txt"), "note");
        using (new FileStream(Path.Combine(target, "held", "note.txt"), FileMode.Open, FileAccess.Read, FileShare.Read))
        {
            var stopped = false;
            try { await UpdateInstaller.RestoreBackup(target, backup, id, damaged: true); } catch (IOException) { stopped = true; }
            Check(stopped && UpdateRecovery.Pending(target) && Directory.Exists(target + ".restore-" + id), "the copy of the previous version was given up");
        }
        var opened = 0;
        Check(await InstallationRecovery.Repair(target, Host(null, _ => opened++)) == 0 && opened == 1, "the next start did not go on with the copy");
        CheckWhole(target, "old", "restored at the next start");
        Check(File.ReadAllText(Path.Combine(target, "held", "note.txt")) == "note", "a file in use was lost");
    }

    // The update helper gave up before it moved anything: it leaves no half
    // of a copy, which starts of the App take for a rollback that runs.
    private static async Task RollbackCannotStart(string root)
    {
        var target = Path.Combine(root, "Cage"); var backup = Path.Combine(root, "previous");
        App(target, true); App(backup, false);
        var restored = target + ".restore-" + Restore; var failed = target + ".failed-" + Restore;
        using (new FileStream(Path.Combine(backup, "resources", "cage.exe"), FileMode.Open, FileAccess.Read, FileShare.None))
        {
            var stopped = false;
            try { await UpdateInstaller.PrepareRestore(target, backup, restored, failed, false); } catch (IOException) { stopped = true; }
            Check(stopped && !Directory.Exists(restored) && !UpdateRecovery.Pending(target) && !UpdateWait.RollingBack(target), "a copy that failed stayed beside the installation");
            Check(Launcher(target) == "new" && UpdateRecovery.Missing(target) == null, "a copy that failed changed the installation");
        }
        await UpdateInstaller.PrepareRestore(target, backup, restored, failed, false);
        Check(Launcher(restored) == "old" && UpdateRecovery.Pending(target) && UpdateWait.RollingBack(target), "the rollback was not prepared");
    }

    // A window of the App itself, which could not make its copy, is open:
    // opening the shortcut again leads to it rather than to another one, and
    // it gives way to an installer, which replaces the Cage.exe it runs from.
    private static async Task OneWindow(string root)
    {
        await MakeStates(root, "detached");
        var target = Path.Combine(root, "detached", "Cage");
        // An empty temporary folder is deleted and made again.
        Libraries(UpdateWait.HelperFolders[1]);
        using (new Closed(UpdateWait.HelperFolders[0]))
        using (new Closed(UpdateWait.HelperFolders[1]))
        {
            var windows = 0;
            var view = new View((_, _, _) => false, target) { Answer = (_, _, _) => null };
            var host = Host(null, _ => { }) with { Open = () => { windows++; return view.Opened(); } };
            var start = InstallationRecovery.Begin(target, NewLauncher, host);
            Check(SpinWait.SpinUntil(() => view.Asked.Count == 1, 20000), "a copy that went nowhere was not reported");
            var probes = StartProbes.Real(target, Key) with { Locked = () => UpdateInstaller.InstallationInProgress(Lock) };
            for (var click = 1; click <= 3; click++)
                Check(AppStart.Next(StartedBy.User, probes) == StartStep.Done && SpinWait.SpinUntil(() => Volatile.Read(ref view.Shown) >= click, 5000), $"double click {click} did not lead to the open window");
            Check(windows == 1 && !start.IsCompleted, $"{windows} windows after three more double clicks");
            Check(AppStart.Next(StartedBy.User, StartProbes.Real(Path.Combine(root, "elsewhere", "Cage"), Key) with { Locked = probes.Locked, Damaged = () => false }) == StartStep.Open, "the App in another folder does not open");
            using (new Mutex(false, Lock)) Check(await start.WaitAsync(TimeSpan.FromSeconds(5)) == 1 && view.Closed, "the window did not give way to an installer");
            Check(AppStart.Next(StartedBy.User, probes) == StartStep.Repair, "the next double click does not repair");
        }

        // Without a window it asks in a message, which gives way as well.
        using var asked = new ManualResetEventSlim();
        using var done = new ManualResetEventSlim();
        using var held = new FileStream(Path.Combine(root, "detached", "nsaBEEF.tmp", "resources", "cage.exe"), FileMode.Open, FileAccess.Read, FileShare.Read);
        var repair = InstallationRecovery.Repair(target, Host(null, _ => { }) with { Message = (_, _, _) => { asked.Set(); done.Wait(TimeSpan.FromSeconds(30)); return true; } });
        Check(await Task.Run(() => asked.Wait(TimeSpan.FromSeconds(30))), "nothing was asked without a window");
        using (new Mutex(false, Lock)) Check(await repair.WaitAsync(TimeSpan.FromSeconds(5)) == 1, "the message did not give way to an installer");
        done.Set();
    }

    // The update helper itself, when its installer was ended or failed.
    private static async Task AfterTheInstallerStopped(string root)
    {
        await MakeStates(root, "attached", "moved");
        InstallPlan Plan(string state, string version) => new("unused", "unused", version, "unused", Path.Combine(root, state, "Cage"), 1, 2, Guid.NewGuid().ToString());
        Check(await UpdateInstaller.CompletedAfterStop(Plan("attached", NewVersion), Lock), "a new version that was all in place was not taken");
        CheckWhole(Path.Combine(root, "attached", "Cage"), "new", "the installer ended while it cleaned up");
        Check(!await UpdateInstaller.CompletedAfterStop(Plan("attached", NewVersion), Lock), "a failed installer that left nothing counts as done");
        Check(!await UpdateInstaller.CompletedAfterStop(Plan("moved", NewVersion), Lock), "the previous version counts as the new one");
        CheckWhole(Path.Combine(root, "moved", "Cage"), "old", "the installer ended while it moved files");
    }

    // Two double clicks on an interrupted installation, with the real copy in
    // the updates folder, which runs the App's own InstallationRecovery.Run.
    private static async Task HandOver(string root)
    {
        await MakeStates(root, "detached");
        var target = Path.Combine(root, "detached", "Cage");
        Libraries(AppUpdater.Root);
        var starts = new[] { "begin-recovery", "begin-recovery" }.Select(command => Process.Start(Backend.StartInfo(NewLauncher, command, target))!).ToArray();
        foreach (var start in starts)
            using (start)
            {
                await start.WaitForExitAsync().WaitAsync(TimeSpan.FromSeconds(20));
                Check(start.ExitCode == 0, "the start did not hand over: " + await start.StandardError.ReadToEndAsync());
            }
        var opened = OpenedFile;
        var clock = Stopwatch.StartNew();
        while ((!File.Exists(opened) || UpdateWait.RunningHelper() != null) && clock.Elapsed < TimeSpan.FromSeconds(60)) await Task.Delay(100);
        Check(File.Exists(opened) && File.ReadAllText(opened) == target, "the copy did not repair the installation and open the App");
        Check(UpdateWait.RunningHelper() == null, "a copy keeps running after the repair");
        CheckWhole(target, "old", "repaired by the copy");
    }

    // The test program needs its libraries beside the copy; the released
    // single-file App does not.
    private static void Libraries(string folder)
    {
        Directory.CreateDirectory(folder);
        foreach (var file in Directory.EnumerateFiles(AppContext.BaseDirectory))
            if (!file.EndsWith(".exe", StringComparison.OrdinalIgnoreCase)) File.Copy(file, Path.Combine(folder, Path.GetFileName(file)), true);
    }

    private static string[] Copies() => UpdateWait.HelperFolders.Where(Directory.Exists).SelectMany(folder => Directory.GetFiles(folder, "helper-*.exe")).ToArray();

    // Stands in for a folder that security software or its permissions keep
    // new files out of.
    private sealed class Closed : IDisposable
    {
        private static readonly System.Security.AccessControl.FileSystemAccessRule Rule = new(System.Security.Principal.WindowsIdentity.GetCurrent().User!,
            System.Security.AccessControl.FileSystemRights.CreateFiles, System.Security.AccessControl.AccessControlType.Deny);
        private readonly DirectoryInfo folder;
        public Closed(string path)
        {
            folder = Directory.CreateDirectory(path);
            var access = folder.GetAccessControl();
            access.AddAccessRule(Rule);
            folder.SetAccessControl(access);
        }
        public void Dispose()
        {
            var access = folder.GetAccessControl();
            access.RemoveAccessRuleSpecific(Rule);
            folder.SetAccessControl(access);
        }
    }

    // The copy cannot go into the updates folder: it goes among the temporary
    // files, where starts of the App find it too. Where neither takes it, the
    // user learns which folder it is and how to go on without it.
    private static async Task CopyGoesElsewhere(string root)
    {
        await MakeStates(root, "detached");
        var target = Path.Combine(root, "detached", "Cage");
        var temporary = UpdateWait.HelperFolders[1];
        Libraries(temporary);
        File.Delete(OpenedFile);
        using (new Closed(AppUpdater.Root))
        {
            using (new Closed(temporary))
            {
                var expected = InstallationRecovery.Explain(new Settled("not_copied", AppUpdater.Root));
                var view = new View((reason, retry, releases) => { Check((reason, retry, releases) == expected && retry && releases, "a copy that went nowhere: " + reason); return false; });
                Check(await InstallationRecovery.Begin(target, NewLauncher, Host(view, _ => { })) == 1 && view.Asked.Count == 1, "a copy that went nowhere was not reported");
            }
            using var start = Process.Start(Backend.StartInfo(NewLauncher, "begin-recovery", target))!;
            var found = false;
            var clock = Stopwatch.StartNew();
            while (!found && clock.Elapsed < TimeSpan.FromSeconds(30)) found = UpdateWait.RunningHelper() is { } running && Path.GetFileName(Path.GetDirectoryName(running)) == Path.GetFileName(temporary);
            Check(found, "a copy among the temporary files is not found by starts of the App");
            await start.WaitForExitAsync().WaitAsync(TimeSpan.FromSeconds(30));
            Check(start.ExitCode == 0, "the start did not hand over to a copy among the temporary files: " + await start.StandardError.ReadToEndAsync());
            while (UpdateWait.RunningHelper() != null && clock.Elapsed < TimeSpan.FromSeconds(60)) await Task.Delay(100);
            CheckWhole(target, "old", "repaired by a copy among the temporary files");
            Check(File.Exists(OpenedFile) && File.ReadAllText(OpenedFile) == target, "a copy among the temporary files did not open the App");
        }
        // The App that opens deletes it.
        foreach (var file in Directory.GetFiles(temporary)) if (!file.EndsWith(".exe", StringComparison.OrdinalIgnoreCase)) File.Delete(file);
        Check(Copies().Length > 0, "no copy was used");
        for (var attempt = 0; Directory.Exists(temporary) && attempt < 20; attempt++) { UpdateWait.RemoveTemporaryHelpers(); await Task.Delay(100); }
        Check(!Directory.Exists(temporary), "a copy that ended stays among the temporary files");
    }

    public const string CopyMode = "CAGE_RECOVERY_TEST";

    // A copy that ends, or shows nothing for too long: the start that made it
    // says so, and leaves no copies behind however often it is tried.
    private static async Task CopyFails(string root)
    {
        await MakeStates(root, "detached");
        var target = Path.Combine(root, "detached", "Cage");
        foreach (var folder in UpdateWait.HelperFolders) Libraries(folder);
        foreach (var left in Copies()) File.Delete(left);
        File.Delete(OpenedFile);
        Check(InstallationRecovery.Foremost([new("not_copied", "a", 5), new("disk_full", "b", 112)]).Path == "b" && InstallationRecovery.Foremost([new("not_copied", "a", 5), new("not_started", "b")]).Path == "a", "the wrong failure is told");
        // From an earlier double click whose copy ended with its window.
        File.WriteAllText(Path.Combine(AppUpdater.Root, "helper-" + Guid.NewGuid() + ".exe"), "ended");
        var expected = InstallationRecovery.Explain(new Settled("not_started"));
        try
        {
            foreach (var mode in new[] { "ends", "hangs" })
            {
                Environment.SetEnvironmentVariable(CopyMode, mode);
                var asked = 0; var opened = 0;
                var clock = Stopwatch.StartNew();
                var shown = TimeSpan.Zero;
                var view = new View((reason, retry, releases) =>
                {
                    Check(mode != "hangs" || clock.Elapsed - shown > TimeSpan.FromSeconds(1), "nothing showed while the copy took its time");
                    Check((reason, retry, releases) == expected, $"a copy that {mode}: {reason}");
                    Check(retry && releases, $"a copy that {mode} leaves no way on");
                    Check(Copies().Length == 0 && UpdateWait.RunningHelper() == null, $"a copy that {mode} stayed: {string.Join(", ", Copies())}");
                    return ++asked < 3;
                }, target);
                var host = Host(null, _ => { }) with { Open = () => { opened++; shown = clock.Elapsed; return view.Opened(); }, CopyLimit = TimeSpan.FromSeconds(mode == "hangs" ? 2 : 30), Unnoticed = TimeSpan.FromSeconds(mode == "hangs" ? 0.5 : 20) };
                Check(await InstallationRecovery.Begin(target, NewLauncher, host).WaitAsync(TimeSpan.FromSeconds(50)) == 1 && asked == 3 && opened == 1, $"a copy that {mode} was reported {asked} times in {opened} windows");
                Check(UpdateRecovery.Pending(target) && !File.Exists(OpenedFile), $"a copy that {mode} changed the installation");
            }
            // Whatever ended it is gone when the user tries again.
            Environment.SetEnvironmentVariable(CopyMode, "ends");
            var again = new View((_, _, _) => { Environment.SetEnvironmentVariable(CopyMode, null); return true; });
            // The copy waits for the start that made it, this program here.
            var start = InstallationRecovery.Begin(target, NewLauncher, Host(again, _ => { }));
            Check(await start.WaitAsync(TimeSpan.FromSeconds(30)) == 0 && again.Asked.Count == 1 && again.Closed, "trying again did not hand over");
            Check(UpdateWait.RunningHelper() != null && UpdateRecovery.Pending(target), "the copy did not wait for the start that made it");
        }
        finally
        {
            Environment.SetEnvironmentVariable(CopyMode, null);
            foreach (var process in Process.GetProcesses())
                using (process) if (process.ProcessName.StartsWith("helper-", StringComparison.Ordinal) && Copies().Any(copy => Path.GetFileNameWithoutExtension(copy) == process.ProcessName)) { process.Kill(); process.WaitForExit(); }
        }
    }

    // Anything unforeseen after the copy took over, while it repairs, asks in
    // the same window and can be tried again; without a window, in a message.
    private sealed class Broken(int times) : IAppRegistration
    {
        private int left = times;
        public string? Location => left-- > 0 ? throw new InvalidOperationException("unforeseen") : null;
        public void SetVersion(string version) { }
    }

    private static async Task CopyMeetsTheUnforeseen(string root)
    {
        await MakeStates(root, "detached", "attached");
        foreach (var (state, version) in new[] { ("detached", "old"), ("attached", "new") })
        {
            var target = Path.Combine(root, state, "Cage");
            var opened = 0;
            var view = new View((_, _, _) => true);
            var broken = new Registration(null) as IAppRegistration;
            // The old version here has no version number to register.
            if (state == "attached") broken = new Broken(2);
            var host = Host(view, _ => { if (state == "detached" && opened++ == 0) throw new InvalidOperationException("unforeseen"); if (state == "attached") opened++; }, broken);
            var windows = 0;
            if (state == "attached") host = host with { Open = () => windows++ == 1 ? throw new InvalidOperationException("no window") : view, Message = (reason, retry, _) => { view.Asked.Add(reason); return retry; } };
            Check(await InstallationRecovery.Run(target, "0", "0", "none", host) == 0, state + ": the copy ended without a word");
            Check(opened == (state == "detached" ? 2 : 1) && view.Asked.Count == (state == "detached" ? 1 : 2) && view.Asked[0] == InstallationRecovery.Explain(new Settled("failed", target)).Reason, $"{state}: opened {opened} times after {string.Join(" ", view.Asked)}");
            CheckWhole(target, version, state + " after something unforeseen");
        }
    }

    // What a copy started by these tests finds in place of windows, the App
    // and the registry.
    public static RecoveryHost CopyHost() => new(() => null, () => true, folder => File.WriteAllText(OpenedFile, folder),
        new Registration(null), @"Local\Cage-recovery-test-copy-" + UpdateWait.InstanceKey()) { InUse = () => throw new InvalidOperationException("in use"), Message = (reason, _, _) => throw new InvalidOperationException(reason) };

    // The copy's own run, in this process, after a start that takes a while
    // to end: the installation is not touched before that.
    private static async Task CopyRun(string root)
    {
        await MakeStates(root, "detached");
        var target = Path.Combine(root, "detached", "Cage");
        var release = Path.Combine(root, "release");
        using var starter = Process.Start(Backend.StartInfo(NewLauncher, "smoke-wait", release))!;
        var opened = 0; var forward = 0;
        var signalName = @"Local\Cage-recovery-test-signal-" + Environment.ProcessId;
        using var signal = new EventWaitHandle(false, EventResetMode.ManualReset, signalName);
        var view = new View((_, _, _) => false);
        var host = Host(null, _ => opened++) with
        {
            Open = () => { Check(!signal.WaitOne(0), "the starter was told to end before there is a window"); return view; },
            BringForward = () => { forward++; return true; },
        };
        var run = InstallationRecovery.Run(target, starter.Id.ToString(), starter.StartTime.ToUniversalTime().Ticks.ToString(), signalName, host);
        await Task.Delay(1500);
        Check(signal.WaitOne(0), "the starter was not told that the copy has taken over");
        Check(!run.IsCompleted && UpdateRecovery.Pending(target) && Launcher(target) == "new", "the copy repaired while its starter still ran from the installation");
        File.WriteAllText(release, "");
        Check(await run.WaitAsync(TimeSpan.FromSeconds(30)) == 0 && opened == 1 && forward == 0, "the copy did not repair after its starter ended");
        CheckWhole(target, "old", "after its starter ended");
        // Another program repairs: its window comes forward, nothing opens.
        signal.Reset();
        using (new Mutex(false, Lock)) Check(await InstallationRecovery.Run(target, "0", "0", signalName, host) == 0 && opened == 1 && forward == 1, "a second copy did not bring the first one's window forward");
        Check(signal.WaitOne(0), "the start that made a second copy was left waiting");
        // Its window can open a moment later; an installer has none that a
        // start could bring forward, and the user is told.
        foreach (var opens in new[] { true, false })
        {
            var looks = 0; var told = 0;
            using (new Mutex(false, Lock)) Check(await InstallationRecovery.Run(target, "0", "0", "none", host with { BringForward = () => ++looks > 5 && opens, InUse = () => told++ }) == 0, "a copy beside another program failed");
            Check(looks > 5 && told == (opens ? 0 : 1) && opened == 1, $"beside {(opens ? "a repair" : "an installer")} the user was told {told} times after {looks} looks");
        }
        // The App that it opens knows that it was repaired, once.
        var start = InstallationRecovery.AppStartInfo(target);
        Check(start.FileName == Path.Combine(target, "Cage.exe") && !InstallationRecovery.TakeRecovered(), "the repaired App is not the one that opens");
        foreach (var (name, value) in start.Environment)
            if (Environment.GetEnvironmentVariable(name) != value) Environment.SetEnvironmentVariable(name, value);
        Check(InstallationRecovery.TakeRecovered() && !InstallationRecovery.TakeRecovered(), "the App that a repair opens does not know it");
    }

    // Every text in both languages, without a backend to ask.
    private static void Texts()
    {
        var preference = Path.Combine(Backend.Root, "interface-language.json");
        try
        {
            foreach (var (language, title) in new[] { ("zh-CN", "恢复未完成"), ("en", "Recovery Incomplete") })
            {
                File.WriteAllText(preference, JsonSerializer.Serialize(new { language }));
                InterfaceLanguage.UseBuiltIn();
                Check(InterfaceLanguage.Text("恢复未完成") == title, language + " is not built in");
                Check(InterfaceLanguage.Text("正在恢复上次中断的更新").Any(char.IsAsciiLetter) == (language == "en"), "the repair's window is not in " + language);
                Check(InterfaceLanguage.Text("Cage lite 正在安装、更新或卸载，请等它完成或关闭安装程序后再打开。").Any(character => character is >= '\u4e00' and <= '\u9fff') == (language == "zh-CN"), "a running installer is not named in " + language);
                foreach (var cause in new[] { "not_started", "not_copied", "installing", "in_use", "disk_full", "damaged", "unreadable", "unclear", "failed" })
                {
                    var (reason, retry, releases) = InstallationRecovery.Explain(new Settled(cause, @"D:\Cage\resources", 5));
                    Check((cause is "installing" or "not_started" || reason.Contains(@"D:\Cage\resources", StringComparison.Ordinal)) && (retry || releases), cause + " leaves the user without the place or a way on");
                    // Cleared away by the user, or the way that always works.
                    Check(releases == (cause is not ("installing" or "disk_full")), cause + " leads to the wrong way out");
                    if (releases) Check(reason.Contains(language == "en" ? "install into" : "安装到", StringComparison.Ordinal) && reason.Contains(language == "en" ? "Configuration, projects and environment disks are kept" : "配置、项目和环境磁盘都会保留", StringComparison.Ordinal), cause + " does not say what to do or what is kept: " + reason);
                    Check(reason.Any(character => character is >= '\u4e00' and <= '\u9fff') == (language == "zh-CN"), $"{cause} in {language}: {reason}");
                    foreach (var word in new[] { ".json", "回执", "事务", "transaction" }) Check(!reason.Contains(word, StringComparison.OrdinalIgnoreCase), $"{cause} speaks of the record: {reason}");
                }
            }
            File.WriteAllText(preference, "{");
            InterfaceLanguage.UseBuiltIn();
        }
        finally { File.Delete(preference); }
    }
}
