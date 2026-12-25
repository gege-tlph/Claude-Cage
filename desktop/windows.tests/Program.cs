using Cage.Windows;

if (args is ["--install-update"])
{
    // A helper whose preparation passed: it installs nothing.
    if (Environment.GetEnvironmentVariable("CAGE_UPDATER_TEST_HELPER") is { } helperAnswer)
    {
        await Console.In.ReadLineAsync();
        Console.WriteLine(helperAnswer);
        await Console.In.ReadLineAsync();
        return;
    }
    Environment.ExitCode = await UpdateInstaller.Run();
    return;
}

// Exercise the process and JSON boundary, including output that must never be displayed.
if (args is ["desktop", "--json", var fixture])
{
    Console.Error.WriteLine("private stderr");
    if (fixture == "failed") { Console.WriteLine("private stdout"); Environment.Exit(23); }
    if (fixture == "empty") Environment.Exit(17);
    if (fixture == "invalid") Console.WriteLine("private stdout");
    if (fixture == "ready") Console.WriteLine("""{"status":"ready","url":"http://localhost:6060/#test"}""");
    if (fixture == "spoof") { Console.WriteLine("""{"message":"private stdout"}"""); Environment.Exit(11); }
    if (fixture == "structured")
    {
        Console.WriteLine("""{"status":"error","message":"Keep this message"}""");
        Environment.Exit(7);
    }
    return;
}

if (args is ["smoke-wait", var smokeRelease])
{
    using var deadline = new CancellationTokenSource(TimeSpan.FromSeconds(10));
    while (!File.Exists(smokeRelease)) await Task.Delay(20, deadline.Token);
    return;
}

if (args is ["app-update", "check" or "download"])
{
    if (AppUpdaterTests.BackendFixture(args[1])) return;
    File.AppendAllText(Path.Combine(Backend.Root, "retry-invocations"), "x");
    Console.WriteLine(System.Text.Json.JsonSerializer.Serialize(new { phase = "failed", message = "limited", retryable = true, retryAt = Environment.GetEnvironmentVariable("CAGE_UPDATE_RETRY_AT") }));
    Environment.Exit(1);
}

// Whether the environment runs, as an update at start asks first.
if (args is ["prepare-update", "--json", "--check"])
{
    File.AppendAllText(Path.Combine(Backend.Root, "environment-asked"), "x");
    Console.WriteLine(Environment.GetEnvironmentVariable("CAGE_UPDATER_TEST_ENVIRONMENT") ?? "{\"status\":\"stopped\"}");
    return;
}

// Whether the environment lets the update go on, once the helper is ready.
if (args is ["prepare-update", "--json"])
{
    Console.WriteLine(Environment.GetEnvironmentVariable("CAGE_UPDATER_TEST_PREPARATION") ?? "{\"status\":\"error\"}");
    return;
}

// The recovery integration tests launch a copy of this executable through the
// same subprocess/JSON boundary used by the shipped updater.
if (args is ["prepare-update", "--json", "--stop"])
{
    File.WriteAllText(Path.Combine(AppContext.BaseDirectory, "controller-invoked"), Environment.ProcessId.ToString());
    File.WriteAllText(Path.Combine(AppContext.BaseDirectory, "profile-invoked"), Environment.GetEnvironmentVariable("CLAUDE_CAGE_CONFIG") ?? "missing");
    if (File.Exists(Path.Combine(AppContext.BaseDirectory, "broken-backend")))
    {
        Console.WriteLine("{\"status\":\"failed\"}"); Environment.Exit(7);
    }
    Console.WriteLine(File.Exists(Path.Combine(AppContext.BaseDirectory, "running-environment"))
        ? "{\"status\":\"stop_required\"}" : "{\"status\":\"prepared\"}");
    return;
}

#if WINDOWS
if (args is ["render-update-window", var renderDirectory])
{
    UpdateWaitTests.Render(renderDirectory);
    return;
}
if (args is ["render-tray-menu", var trayDirectory, ..var trayOptions])
{
    // --scaled: at the primary screen's scale, as the menu shows there.
    if (trayOptions is ["--scaled"]) Application.SetHighDpiMode(HighDpiMode.PerMonitorV2);
    TrayMenuTests.Render(trayDirectory);
    return;
}
// Only what works in folders of its own and opens no window.
if (args is ["--recovery-only"])
{
    AppStartTests.Run();
    await InstallationRecoveryTests.Run();
    return;
}
if (args is ["begin-recovery", var interruptedTarget])
{
    Environment.ExitCode = await InstallationRecovery.Begin(interruptedTarget, Environment.ProcessPath!, InstallationRecoveryTests.CopyHost() with { Open = () => throw new InvalidOperationException("the hand-over asked") });
    return;
}
if (args is [InstallationRecovery.Argument, var recoveredTarget, var recoveryStarter, var recoveryStarted, var recoverySignal])
{
    // A copy that something ends at once, or that never gets to its window.
    var copyMode = Environment.GetEnvironmentVariable(InstallationRecoveryTests.CopyMode);
    if (copyMode == "ends") Environment.Exit(3);
    if (copyMode == "hangs") Thread.Sleep(TimeSpan.FromMinutes(1));
    Environment.ExitCode = await InstallationRecovery.Run(recoveredTarget, recoveryStarter, recoveryStarted, recoverySignal, InstallationRecoveryTests.CopyHost());
    return;
}
// Manual check: the update window through a whole update, as the helper
// drives it, for the App installed in target (CLAUDE_CAGE_CONFIG selects the
// profile whose starts it brings forward).
if (args is ["update-window-demo", var demoScenario, var demoTarget])
{
    await UpdateWaitTests.Demo(demoScenario, demoTarget);
    return;
}
#endif

foreach (var (kind, expected) in new[] { ("failed", "exit=23"), ("empty", "exit=17"), ("spoof", "exit=11"),
    ("invalid", "stdout=invalid-json"), ("blank", "stdout=empty") })
{
    try { await Backend.JsonAt(Environment.ProcessPath!, ["desktop", "--json", kind]); }
    catch (Backend.DesktopFailure error) when (error.Message == expected) { continue; }
    throw new Exception("Missing startup error for " + kind);
}
var structured = await Backend.JsonAt(Environment.ProcessPath!, ["desktop", "--json", "structured"]);
if (structured.Exit != 7 || structured.Data.Text("message") != "Keep this message")
    throw new Exception("Structured startup error lost");
var ready = await Backend.JsonAt(Environment.ProcessPath!, ["desktop", "--json", "ready"]);
if (ready.Exit != 0 || ready.Data.Text("url") != "http://localhost:6060/#test")
    throw new Exception("Valid desktop entry lost");
try
{
    await Backend.JsonAt(Path.Combine(AppContext.BaseDirectory, "private-路径", "missing.exe"), ["desktop", "--json"]);
    throw new Exception("Missing backend unexpectedly started");
}
catch (Backend.DesktopFailure error) when (error.Message.StartsWith("launch=") && int.TryParse(error.Message[7..], out _)) { }
Console.WriteLine("Desktop startup: process exits, malformed output, launch failures, structured errors and ready entry passed.");
await AppUpdaterTests.Run();
InstallerDiagnosticTests.Run();
await UpdateTimingTests.Run();
if (args is ["--app-updater-only"]) return;
TrayStateTests.Run();
WaitingQuestionsTests.Run();

#if WINDOWS
NativeInputTests.Run();
GpuHeadsTests.Run();
HostRefreshTests.Run();
TrayMenuTests.Run();
WaitingQuestionsTests.RunLight();
WorkbenchViewTests.Run();
await SingleInstanceTests.Run();
await UpdateWaitTests.Run();
AppStartTests.Run();
await InstallationRecoveryTests.Run();
// Use an in-memory data object to leave the developer's clipboard intact.
using (var preview = new System.Drawing.Bitmap(2, 2))
{
    var data = new DataObject();
    data.SetImage(preview);
    data.SetText("https://example.com/image");
    if (SharedClipboard.RichText(data) != null) throw new Exception("Image with a URL lost its image priority");
    data.SetData("Biff8", false, new MemoryStream());
    data.SetText("A\tB\r\n1\t2");
    if (SharedClipboard.RichText(data) != "A\tB\r\n1\t2") throw new Exception("Spreadsheet preview took priority over cells without RTF");
    data.SetData(DataFormats.UnicodeText, false, "");
    if (SharedClipboard.RichText(data) != "") throw new Exception("Empty formatted cell fell back to its preview");
    if (!SharedClipboard.IsHostEcho(data, "")) throw new Exception("Empty echo replaced an empty formatted cell");
}
{
    var cells = new DataObject();
    cells.SetData("Biff12", false, new MemoryStream());
    cells.SetText("A\tB\r\n1\t2");
    if (!SharedClipboard.IsHostEcho(cells, "A\tB\n1\t2")) throw new Exception("LF echo replaced the host spreadsheet cells");
    if (SharedClipboard.IsHostEcho(cells, "new guest text")) throw new Exception("New guest text could not replace spreadsheet cells");
}
{
    // Figma: CF_HTML plus UnicodeText. An echo of that text must keep the layers.
    var figma = new DataObject();
    figma.SetData(DataFormats.Html, false, "Version:0.9\r\nStartHTML:0\r\n<html><body><!--StartFragment--><span data-metadata=\"figma\">Layer</span><!--EndFragment--></body></html>");
    figma.SetText("Title\r\nBody");
    if (SharedClipboard.RichText(figma) != null) throw new Exception("HTML changed the read-side rich-text rule");
    if (!SharedClipboard.IsHostEcho(figma, "Title\r\nBody")) throw new Exception("Same-text echo replaced host HTML");
    if (!SharedClipboard.IsHostEcho(figma, "Title\nBody")) throw new Exception("LF echo replaced host HTML");
    if (SharedClipboard.IsHostEcho(figma, "Other text")) throw new Exception("New guest text could not replace host HTML");
    var htmlOnly = new DataObject();
    htmlOnly.SetData(DataFormats.Html, false, "<b>x</b>");
    if (SharedClipboard.IsHostEcho(htmlOnly, "")) throw new Exception("Empty guest text could not clear HTML without text");
    var plain = new DataObject();
    plain.SetText("Title");
    if (SharedClipboard.PreservedText(plain) != null) throw new Exception("Plain text was treated as native host data");
}
using (var picture = new System.Drawing.Bitmap(2, 2))
{
    // Browsers copy an image as PNG/DIB, HTML and its URL; the image keeps priority.
    var browser = new DataObject();
    browser.SetImage(picture);
    browser.SetData("PNG", false, new MemoryStream([0x89, 0x50, 0x4E, 0x47]));
    browser.SetData(DataFormats.Html, false, "<img src=\"https://example.com/image.png\">");
    browser.SetText("https://example.com/image.png");
    if (SharedClipboard.RichText(browser) != null) throw new Exception("Browser image with HTML and a URL lost its image priority");
}
foreach (var (error, cause) in new (Exception, string?)[]
{
    (new System.Runtime.InteropServices.ExternalException("busy", unchecked((int)0x800401D0)), "剪贴板被其他程序占用"),
    (new System.Runtime.InteropServices.ExternalException("bad data", unchecked((int)0x800401D3)), "图片无法读取"),
    (new ArgumentException("Parameter is not valid."), "图片无法读取"),
    (new System.Runtime.InteropServices.ExternalException("A generic error occurred in GDI+."), null),
    (new IOException("图片不能超过 20 MB"), null),
})
{
    if (SharedClipboard.Cause(error) != cause) throw new Exception("Clipboard failure has the wrong cause: " + error.Message);
}
#endif

var assertions = 0;
void Check(bool condition, string message) { assertions++; if (!condition) throw new Exception(message); }
void Reject(Action action, string message)
{
    assertions++;
    try { action(); } catch (InvalidDataException) { return; }
    throw new Exception(message);
}
foreach (var (work, dpi) in new[] {
    (new System.Drawing.Rectangle(0, 0, 3840, 2080), 96),
    (new System.Drawing.Rectangle(0, 0, 3840, 2080), 192),
    (new System.Drawing.Rectangle(0, 0, 1920, 1040), 144),
    (new System.Drawing.Rectangle(0, 0, 1366, 728), 96),
    (new System.Drawing.Rectangle(-1920, 0, 1920, 1040), 96),
    (new System.Drawing.Rectangle(0, 0, 1280, 680), 192),
})
{
    var bounds = WindowLayout.Bounds(work, dpi, null);
    Check(work.Contains(bounds), "initial window extends beyond the monitor work area");
    Check(bounds.Width >= WindowLayout.Minimum(work, dpi).Width, "initial window is below its DPI-aware minimum");
    var restored = WindowLayout.Bounds(work, dpi, new WindowPlacement(5000, 3000, 5000, 4000, 96, false));
    Check(work.Contains(restored), "saved window is inaccessible after a monitor or DPI change");
}
Check(WindowLayout.Bounds(new(0, 0, 3840, 2080), 96, null).Width > 2500, "4K window stayed at a fixed 1280 pixels");
Check(WindowLayout.Bounds(new(0, 0, 1920, 1040), 144, null).Width >= 1700, "1080p@150% initial window opened cramped");
Check(WindowLayout.Bounds(new(0, 0, 3840, 2080), 192, new(100, 100, 1000, 700, 96, false)).Width == 2000,
    "restoring a user size did not account for the new monitor DPI");
Console.WriteLine($"Windows window layout: {assertions} assertions passed.");
assertions = 0;
if (OperatingSystem.IsWindows())
{
    Check(!UpdateInstaller.InstallationInProgress(), "idle installation reported as installing");
    using (new Mutex(false, @"Global\Cage.Installation"))
        Check(UpdateInstaller.InstallationInProgress(), "App could start while an installation was running");
    Check(!UpdateInstaller.InstallationInProgress(), "finished installation still blocked startup");
}
Check(UpdatePolicy.IsWorkbench("http://localhost:4321/", 4321), "expected local origin rejected");
Check(UpdatePolicy.AllowMicrophonePermission("http://localhost:4321/", 4321), "local workbench microphone permission rejected");
foreach (var origin in new[] { "https://localhost:4321/", "http://localhost:4322/", "http://localhost.evil:4321/", "http://user@localhost:4321/", "http://127.0.0.1:4321/", "file:///C:/workbench.html" })
{
    Check(!UpdatePolicy.IsWorkbench(origin, 4321), "foreign native bridge origin accepted: " + origin);
    Check(!UpdatePolicy.AllowMicrophonePermission(origin, 4321), "foreign microphone permission accepted: " + origin);
}
Check(UpdatePolicy.Entry("http://localhost:4321/#token").Port == 4321, "entry URL rejected");
Reject(() => UpdatePolicy.Entry("http://localhost:4321/"), "entry without token accepted");
Check(UpdatePolicy.IsNewer("0.1.0-alpha.10", "0.1.0-alpha.9"), "numeric prerelease ordering");
Check(UpdatePolicy.IsNewer("0.1.0", "0.1.0-alpha.10"), "stable release ordering");
Check(UpdatePolicy.IsNewer("1.0.0-alpha.beta", "1.0.0-alpha.10"), "text prerelease ordering");
Check(!UpdatePolicy.IsNewer("0.1.0-alpha.01", "0.1.0-alpha.0"), "leading zero accepted");
Check(!UpdatePolicy.IsNewer("0.1.0-alpha.1", "0.1.0-alpha.1"), "same version accepted");
Check(!UpdatePolicy.IsNewer("0.1.0-alpha.1", "0.1.0"), "downgrade accepted");
Check(!UpdatePolicy.IsNewer("v0.2.0", "0.1.0"), "noncanonical version accepted");
Check(!UpdatePolicy.IsNewer("0.2.0+metadata", "0.1.0"), "unmatched backend version accepted");
string Organization(string subject) => UpdatePolicy.PublisherOrganization(new System.Security.Cryptography.X509Certificates.X500DistinguishedName(subject));
Check(Organization("C=CN, L=Shanghai, O=Example Publisher, CN=Example Publisher") == Organization("CN=Renewed name, O=Example Publisher, L=Beijing, C=CN"),
    "renewed certificate of the same organization rejected");
Check(Organization("C=CN, O=Example Publisher") != Organization("C=US, O=Example Publisher"), "organization of another country accepted");
Check(Organization("C=CN, O=Example Publisher") != Organization("C=CN, O=Example Publisher Ltd"), "different organization accepted");
foreach (var subject in new[] { "CN=Example Publisher", "C=CN, CN=Example Publisher", "O=Example Publisher", "C=CN, O=First, O=Second" })
    Check(Organization(subject).Length == 0, "incomplete or ambiguous publisher accepted: " + subject);
var root = Path.GetFullPath(Path.Combine(Path.GetTempPath(), "cage-update-policy-tests"));
var good = Path.Combine(root, "download-abc", "Cage-setup.exe");
Check(UpdatePolicy.DownloadPath(good, root) == good, "private download rejected");
foreach (var path in new[] { Path.Combine(root + "-other", "download-abc", "Cage-setup.exe"), Path.Combine(root, "verified-abc", "Cage-setup.exe"), Path.Combine(root, "download-abc", "nested", "Cage-setup.exe"), Path.Combine(root, "download-abc", "Cage.exe") })
    Reject(() => UpdatePolicy.DownloadPath(path, root), "untrusted download path accepted: " + path);
// The patched folder of an update is "stage" beside its installer, nowhere else.
var stagePath = Path.Combine(root, "download-abc", "stage");
Directory.CreateDirectory(stagePath);
try
{
    Check(UpdatePolicy.StagePath(stagePath, good) == stagePath, "patched folder beside the installer rejected");
    foreach (var path in new[] { Path.Combine(root, "download-abc", "other"), Path.Combine(root, "stage"), Path.Combine(root, "download-abc", "stage", "nested"), Path.Combine(root, "download-abc", "missing", "..", "stage2") })
        Reject(() => UpdatePolicy.StagePath(path, good), "untrusted patched folder accepted: " + path);
}
finally { Directory.Delete(root, true); }
Console.WriteLine($"Windows update/bridge policy: {assertions} assertions passed.");

var integration = Path.Combine(OperatingSystem.IsMacOS() ? "/private/tmp" : Path.GetTempPath(), "cage-recovery-" + Guid.NewGuid());
Directory.CreateDirectory(integration);
var savedProfile = Environment.GetEnvironmentVariable("CLAUDE_CAGE_CONFIG");
try
{
    var selectedProfile = Path.Combine(integration, "selected profile", "config.json");
    Environment.SetEnvironmentVariable("CLAUDE_CAGE_CONFIG", Path.GetRelativePath(Environment.CurrentDirectory, selectedProfile));
    var backup = Path.Combine(integration, "old application");
    var candidate = Path.Combine(integration, "new application");
    void InstallFixture(string app, bool broken)
    {
        var resources = Path.Combine(app, "resources"); Directory.CreateDirectory(resources);
        foreach (var file in Directory.EnumerateFiles(AppContext.BaseDirectory))
            File.Copy(file, Path.Combine(resources, Path.GetFileName(file)));
        var controller = Path.Combine(resources, "cage.exe");
        File.Copy(Environment.ProcessPath!, controller, true);
        if (!OperatingSystem.IsWindows()) File.SetUnixFileMode(controller, File.GetUnixFileMode(Environment.ProcessPath!));
        if (broken) File.WriteAllText(Path.Combine(resources, "broken-backend"), "cannot start");
    }
    InstallFixture(backup, false); InstallFixture(candidate, true);
    // A damaged installation must fail before READY without stopping the running app.
    Directory.CreateDirectory(AppUpdater.Root);
    var lastResult = Path.Combine(AppUpdater.Root, "last-result.json");
    var missingMarker = new InstallPlan("unused", "unused", "99.0.0", "unused", candidate, 1, 2, Guid.NewGuid().ToString());
    using var preparation = new AppUpdater(_ => {}, () => {}, () => {});
    void CheckPreparationError(string? response, string expected)
    {
        try { preparation.RequireReady(response); }
        catch (IOException error) when (error.Message.Contains(expected) && !error.Message.Contains(candidate)) { return; }
        throw new Exception("update continued without READY");
    }
    preparation.RequireReady("READY");
    CheckPreparationError(candidate, "准备失败");
    // An installed version as new as the update's is its own answer, not a
    // damaged installation; a code with no valid version stays generic.
    CheckPreparationError(UpdateInstaller.AlreadyInstalled + " 0.4.0", "原因是已安装 0.4.0，不需要这次更新。解决建议：重新启动 Cage lite。");
    CheckPreparationError(UpdateInstaller.AlreadyInstalled + " ..\\x", "准备失败");
    CheckPreparationError(UpdateInstaller.AlreadyInstalled, "准备失败");
    foreach (var report in new[] { false, true })
    {
        var plan = System.Text.Json.JsonSerializer.SerializeToNode(missingMarker)!;
        if (report) plan["ReportPreparationFailure"] = true;
        else plan.AsObject().Remove("ReportPreparationFailure");
        var start = Backend.StartInfo(Environment.ProcessPath!, "--install-update");
        start.RedirectStandardInput = true;
        using var helper = System.Diagnostics.Process.Start(start)!;
        await helper.StandardInput.WriteLineAsync(plan.ToJsonString());
        helper.StandardInput.Close();
        await helper.WaitForExitAsync().WaitAsync(TimeSpan.FromSeconds(10));
        var response = await helper.StandardOutput.ReadLineAsync();
        Check(helper.ExitCode == 1, "broken installation reached commit");
        CheckPreparationError(response, report ? "完整安装包" : "准备失败");
        Check(File.Exists(lastResult) == !report, "preparation failure was lost or reported twice");
        File.Delete(lastResult);
    }
    if (OperatingSystem.IsWindows())
    {
        // The installed Cage.exe (this test program, version 1.0.0) is
        // already as new as the update: the helper names that version.
        var installed = Path.Combine(integration, "installed application");
        Directory.CreateDirectory(installed);
        File.WriteAllText(Path.Combine(installed, "Cage.install-id"), "io.github.lee-xeo.claude-cage");
        File.Copy(Environment.ProcessPath!, Path.Combine(installed, "Cage.exe"));
        var installedVersion = System.Diagnostics.FileVersionInfo.GetVersionInfo(Path.Combine(installed, "Cage.exe")).ProductVersion ?? "";
        foreach (var offered in new[] { installedVersion, "0.9.0" })
        {
            var plan = new InstallPlan("unused", "unused", offered, Authenticode.OfficialPublisherKey, installed, 1, 2, Guid.NewGuid().ToString(), UnsignedSource: true, ReportPreparationFailure: true);
            var start = Backend.StartInfo(Environment.ProcessPath!, "--install-update");
            start.RedirectStandardInput = true;
            using var helper = System.Diagnostics.Process.Start(start)!;
            await helper.StandardInput.WriteLineAsync(System.Text.Json.JsonSerializer.Serialize(plan));
            helper.StandardInput.Close();
            await helper.WaitForExitAsync().WaitAsync(TimeSpan.FromSeconds(10));
            var response = await helper.StandardOutput.ReadLineAsync();
            Check(helper.ExitCode == 1 && response == UpdateInstaller.AlreadyInstalled + " " + installedVersion, $"installed {installedVersion}, offered {offered}: {response}");
            CheckPreparationError(response, $"原因是已安装 {installedVersion}，不需要这次更新");
        }
    }
    if (OperatingSystem.IsWindows())
    {
        // The test apphost needs its DLLs beside the copied helper; the
        // released single-file build does not. The helper copy is made
        // read-only once its preparation failed, so it cannot be deleted.
        foreach (var file in Directory.EnumerateFiles(AppContext.BaseDirectory))
            File.Copy(file, Path.Combine(AppUpdater.Root, Path.GetFileName(file)), true);
        string? held = null;
        using var retry = new AppUpdater(_ => {}, () => throw new Exception("unexpected quit"), () => {
            held = Directory.EnumerateFiles(AppUpdater.Root, "helper-*.exe").Single();
            File.SetAttributes(held, FileAttributes.ReadOnly);
        });
        var plan = missingMarker with { Publisher = Authenticode.OfficialPublisherKey, UnsignedSource = true };
        var preparedField = typeof(AppUpdater).GetField("prepared", System.Reflection.BindingFlags.NonPublic | System.Reflection.BindingFlags.Instance)!;
        var runningField = typeof(AppUpdater).GetField("cancellation", System.Reflection.BindingFlags.NonPublic | System.Reflection.BindingFlags.Instance)!;
        preparedField.SetValue(retry, plan);
        try
        {
            retry.Handle("complete");
            using var installDeadline = new CancellationTokenSource(TimeSpan.FromSeconds(60));
            while (runningField.GetValue(retry) != null) await Task.Delay(50, installDeadline.Token);
            Check(held != null, "expected helper preparation failure");
            Check(retry.Handle("install")["phase"] as string == "ready", "helper cleanup blocked retry");
        }
        finally
        {
            if (held != null && File.Exists(held)) { File.SetAttributes(held, FileAttributes.Normal); File.Delete(held); }
        }
    }
    var snapshotSource = Path.Combine(integration, "snapshot source");
    var snapshotTarget = Path.Combine(integration, "snapshot target");
    Directory.CreateDirectory(Path.Combine(snapshotSource, "my-project"));
    File.WriteAllText(Path.Combine(snapshotSource, "program.txt"), "program");
    File.WriteAllText(Path.Combine(snapshotSource, "my-project", "work.txt"), "personal data");
    File.WriteAllText(Path.Combine(snapshotSource, "Cage.install-files.json"), System.Text.Json.JsonSerializer.Serialize(new {
        version = 1, files = new[] { new { path = "program.txt", sha256 = new string('a', 64) } },
    }));
    var copyTree = typeof(UpdateInstaller).GetMethod("CopyTree", System.Reflection.BindingFlags.NonPublic | System.Reflection.BindingFlags.Static)!;
    copyTree.Invoke(null, [snapshotSource, snapshotTarget]);
    Check(File.ReadAllText(Path.Combine(snapshotTarget, "program.txt")) == "program", "update snapshot missed a declared program file");
    Check(!Directory.Exists(Path.Combine(snapshotTarget, "my-project")), "update snapshot copied live user data into the program rollback snapshot");
    Check(File.ReadAllText(Path.Combine(snapshotSource, "my-project", "work.txt")) == "personal data", "snapshot changed personal data");
    var nestedSnapshot = Path.Combine(snapshotSource, "updates", "backup");
    var rejectedNestedSnapshot = false;
    try { copyTree.Invoke(null, [snapshotSource, nestedSnapshot]); }
    catch (System.Reflection.TargetInvocationException error) when (error.InnerException is InvalidDataException) { rejectedNestedSnapshot = true; }
    Check(rejectedNestedSnapshot, "snapshot recursively copied its own output");
    Check(!Directory.Exists(nestedSnapshot), "overlapping snapshot destination was created before validation");
    var intactApp = Path.Combine(integration, "intact application");
    var intactBackup = Path.Combine(integration, "intact backup");
    foreach (var directory in new[] { intactApp, intactBackup })
    {
        Directory.CreateDirectory(Path.Combine(directory, "resources"));
        File.WriteAllText(Path.Combine(directory, "Cage.exe"), "original launcher");
        File.WriteAllText(Path.Combine(directory, "Cage.install-id"), "io.github.lee-xeo.claude-cage");
        File.WriteAllText(Path.Combine(directory, "resources", "cage.exe"), "original backend");
    }
    Directory.CreateDirectory(Path.Combine(intactApp, "my-project"));
    File.WriteAllText(Path.Combine(intactApp, "my-project", "work.txt"), "latest personal data");
    Check(UpdateRecovery.OriginalIntact(intactApp, intactBackup), "unchanged original was sent through replacement rollback");
    File.WriteAllText(Path.Combine(intactApp, "resources", "cage.exe"), "modified backend");
    Check(!UpdateRecovery.OriginalIntact(intactApp, intactBackup), "same launcher hid a changed backend");
    File.Copy(Path.Combine(intactBackup, "resources", "cage.exe"), Path.Combine(intactApp, "resources", "cage.exe"), true);
    File.WriteAllText(intactApp + ".cage-installation.json", "unresolved transaction");
    Check(!UpdateRecovery.OriginalIntact(intactApp, intactBackup), "unfinished personal-file transfer was treated as intact");
    File.Delete(intactApp + ".cage-installation.json");
    File.Delete(Path.Combine(intactApp, "Cage.exe"));
    Check(!UpdateRecovery.OriginalIntact(intactApp, intactBackup), "missing launcher was treated as intact");
    Check(File.ReadAllText(Path.Combine(intactApp, "my-project", "work.txt")) == "latest personal data", "recovery classification changed personal data");
    var ensureComplete = typeof(UpdateInstaller).GetMethod("EnsureInstallationComplete", System.Reflection.BindingFlags.NonPublic | System.Reflection.BindingFlags.Static)!;
    ensureComplete.Invoke(null, [snapshotSource]);
    var recoveryReceipt = snapshotSource + ".cage-installation.json";
    File.WriteAllText(recoveryReceipt, System.Text.Json.JsonSerializer.Serialize(new { stagePath = candidate, backupPath = backup }));
    string? pendingRecovery = null;
    try { ensureComplete.Invoke(null, [snapshotSource]); }
    catch (System.Reflection.TargetInvocationException error) when (error.InnerException is IOException) { pendingRecovery = error.InnerException.Message; }
    Check(pendingRecovery != null, "updater accepted a partially restored installation");
    Check(pendingRecovery!.Contains(candidate) && pendingRecovery.Contains(backup), "recovery error omitted the preserved directories");
    Check(!pendingRecovery.Contains(".json"), "recovery error sends the user to the transaction record");
    Check(File.Exists(recoveryReceipt), "recovery validation removed the persistent receipt");
    string? pendingUpdate = null;
    try { UpdateRecovery.EnsureNoPendingTransaction(snapshotSource); }
    catch (IOException error) { pendingUpdate = error.Message; }
    Check(pendingUpdate != null && !pendingUpdate.Contains(".json"), "update started an installer that a pending receipt blocks");
    Check(File.Exists(recoveryReceipt), "pending transaction check removed the persistent receipt");
    File.Delete(recoveryReceipt);
    UpdateRecovery.EnsureNoPendingTransaction(snapshotSource);
    var rejectedMissingInstallation = false;
    try { ensureComplete.Invoke(null, [Path.Combine(integration, "missing installation")]); }
    catch (System.Reflection.TargetInvocationException error) when (error.InnerException is IOException) { rejectedMissingInstallation = true; }
    Check(rejectedMissingInstallation, "updater accepted a missing installation and could restore a program-only snapshot");
    if (!OperatingSystem.IsWindows())
    {
        File.Delete(Path.Combine(snapshotSource, "Cage.install-files.json"));
        Directory.CreateSymbolicLink(Path.Combine(snapshotSource, "external-link"), Path.Combine(snapshotSource, "my-project"));
        var legacySnapshot = Path.Combine(integration, "legacy snapshot");
        copyTree.Invoke(null, [snapshotSource, legacySnapshot]);
        Check(File.ReadAllText(Path.Combine(legacySnapshot, "my-project", "work.txt")) == "personal data", "legacy snapshot missed a regular file");
        Check(!Directory.Exists(Path.Combine(legacySnapshot, "external-link")), "legacy snapshot followed a user link");
    }
    await UpdateRecovery.PrepareRollback(backup);
    Check(File.Exists(Path.Combine(backup, "resources", "controller-invoked")), "recovery did not execute the old backend");
    Check(!File.Exists(Path.Combine(candidate, "resources", "controller-invoked")), "recovery executed the broken candidate backend");
    Check(File.ReadAllText(Path.Combine(backup, "resources", "profile-invoked")) == selectedProfile, "recovery child switched away from the original relative profile");
    File.WriteAllText(Path.Combine(backup, "resources", "running-environment"), "still running");
    var rejected = false;
    try { await UpdateRecovery.PrepareRollback(backup); } catch (IOException) { rejected = true; }
    Check(rejected, "recovery continued without a prepared response from the old backend");
    if (OperatingSystem.IsWindows())
    {
        // The candidate App was started outside the helper and left a
        // controller child running from the installation.
        var running = Path.Combine(integration, "running application");
        InstallFixture(running, false);
        foreach (var file in Directory.EnumerateFiles(AppContext.BaseDirectory))
            File.Copy(file, Path.Combine(running, Path.GetFileName(file)));
        File.Copy(Environment.ProcessPath!, Path.Combine(running, "Cage.exe"), true);
        var runningRelease = Path.Combine(integration, "running release");
        using var runningApp = System.Diagnostics.Process.Start(Backend.StartInfo(Path.Combine(running, "Cage.exe"), "smoke-wait", runningRelease))!;
        using var runningChild = System.Diagnostics.Process.Start(Backend.StartInfo(Path.Combine(running, "resources", "cage.exe"), "smoke-wait", runningRelease))!;
        try
        {
            Check(!await UpdateRecovery.StopInstalledApps(backup), "rollback stopped an App of another installation");
            Check(!runningApp.HasExited, "another installation's App exited");
            Check(await UpdateRecovery.StopInstalledApps(running), "rollback left the candidate App running");
            Check(runningApp.HasExited && !runningChild.HasExited, "rollback stopped more than the exact candidate launcher");
            var blocked = false;
            try { await UpdateRecovery.WaitForInstalledProcesses(running, TimeSpan.FromMilliseconds(500)); }
            catch (IOException error) when (error.Message.Contains("cage.exe")) { blocked = true; }
            Check(blocked, "rollback continued while a candidate process still ran from the installation");
            File.WriteAllText(runningRelease, "release");
            await UpdateRecovery.WaitForInstalledProcesses(running, TimeSpan.FromSeconds(10));
            Check(runningChild.HasExited, "rollback continued before the candidate process exited");
        }
        finally
        {
            File.WriteAllText(runningRelease, "release");
            foreach (var process in new[] { runningApp, runningChild })
                if (!process.WaitForExit(5000)) { process.Kill(); process.WaitForExit(); }
        }

        // A candidate started after that check runs from the failed folder
        // once detach has moved its program folders.
        var detached = Path.Combine(integration, "detached application");
        Directory.Move(running, detached);
        var detachedRelease = Path.Combine(integration, "detached release");
        var controllerInvoked = Path.Combine(backup, "resources", "controller-invoked");
        using var detachedApp = System.Diagnostics.Process.Start(Backend.StartInfo(Path.Combine(detached, "Cage.exe"), "smoke-wait", detachedRelease))!;
        using var detachedChild = System.Diagnostics.Process.Start(Backend.StartInfo(Path.Combine(detached, "resources", "cage.exe"), "smoke-wait", detachedRelease))!;
        try
        {
            File.Delete(controllerInvoked);
            await UpdateRecovery.StopDetachedCandidate(backup, detached, TimeSpan.FromMilliseconds(500));
            Check(detachedApp.HasExited, "cleanup started while the candidate App ran from the failed folder");
            Check(File.Exists(controllerInvoked), "rollback did not stop a controller the detached App may have restarted");
            Check(!detachedChild.HasExited, "fixture did not keep a candidate process running past the wait");
            File.WriteAllText(detachedRelease, "release");
            await UpdateRecovery.StopDetachedCandidate(backup, detached, TimeSpan.FromSeconds(10));
            Check(detachedChild.HasExited, "cleanup started before the detached candidate process exited");
            File.Delete(controllerInvoked);
            await UpdateRecovery.StopDetachedCandidate(backup, detached, TimeSpan.FromSeconds(10));
            Check(!File.Exists(controllerInvoked), "rollback stopped the environment again with no candidate running");
        }
        finally
        {
            File.WriteAllText(detachedRelease, "release");
            foreach (var process in new[] { detachedApp, detachedChild })
                if (!process.WaitForExit(5000)) { process.Kill(); process.WaitForExit(); }
        }
    }

    var garbage = Path.Combine(integration, "locked backup"); Directory.CreateDirectory(garbage);
    var lockedFile = Path.Combine(garbage, "old.dll"); File.WriteAllText(lockedFile, "old version");
    var download = Path.Combine(integration, "download"); Directory.CreateDirectory(download);
    var marker = Path.Combine(integration, "ack.json"); File.WriteAllText(marker, "confirmed");
    var liveApp = Path.Combine(candidate, "Cage.exe"); File.WriteAllText(liveApp, "healthy new application");
    FileStream? locked = null;
    if (OperatingSystem.IsWindows()) locked = new FileStream(lockedFile, FileMode.Open, FileAccess.Read, FileShare.Read);
    else File.SetUnixFileMode(garbage, UnixFileMode.UserRead | UnixFileMode.UserExecute);
    try
    {
        UpdateRecovery.CleanupAfterSuccess(garbage, download, marker);
        Check(File.ReadAllText(liveApp) == "healthy new application", "cleanup changed the confirmed new application");
        Check(File.Exists(lockedFile), "fixture did not cause the intended cleanup failure");
        Check(!Directory.Exists(download) && !File.Exists(marker), "one cleanup failure prevented independent cleanup");
    }
    finally
    {
        locked?.Dispose();
        if (!OperatingSystem.IsWindows()) File.SetUnixFileMode(garbage, UnixFileMode.UserRead | UnixFileMode.UserWrite | UnixFileMode.UserExecute);
    }
    Console.WriteLine($"Windows snapshot/recovery integration: {assertions - 22} assertions passed; actual child process and filesystem failures exercised.");

    // Exercise the production updater's streamed state and process-exit path.
    var nativeResources = Path.Combine(AppContext.BaseDirectory, "resources");
    if (Directory.Exists(nativeResources)) throw new IOException("retry fixture requires an unused test resources directory");
    Directory.CreateDirectory(nativeResources);
    var savedRetry = Environment.GetEnvironmentVariable("CAGE_UPDATE_RETRY_AT");
    try
    {
        foreach (var file in Directory.EnumerateFiles(AppContext.BaseDirectory)) File.Copy(file, Path.Combine(nativeResources, Path.GetFileName(file)));
        var executable = Path.Combine(nativeResources, "cage.exe");
        File.Copy(Environment.ProcessPath!, executable, true);
        if (!OperatingSystem.IsWindows()) File.SetUnixFileMode(executable, File.GetUnixFileMode(Environment.ProcessPath!));
        async Task CheckSmokeShutdown(string release, bool throughJunction)
        {
            using var owned = System.Diagnostics.Process.Start(Backend.StartInfo(executable, "smoke-wait", release))!;
            var record = Path.Combine(Backend.Root, "control.json");
            Directory.CreateDirectory(Backend.Root);
            var controllers = new List<System.Diagnostics.Process>();
            try
            {
                File.WriteAllText(record, System.Text.Json.JsonSerializer.Serialize(new { pid = Environment.ProcessId }));
                var foreignRejected = false;
                try { Backend.CaptureSmokeControllers(); } catch (IOException) { foreignRejected = true; }
                Check(foreignRejected, "smoke captured a controller outside its application executable");
                File.WriteAllText(record, System.Text.Json.JsonSerializer.Serialize(new { pid = owned.Id }));
                controllers = Backend.CaptureSmokeControllers();
                Check(controllers.Count == 1 && !controllers[0].HasExited, "smoke did not pin its live controller");
                if (throughJunction)
                    Check(!string.Equals(Backend.ProcessImage(controllers[0].SafeHandle), Backend.Executable, StringComparison.OrdinalIgnoreCase),
                        "junction fixture did not make the kernel report a different image path");
                var exit = controllers[0].WaitForExitAsync();
                Check(!exit.IsCompleted, "smoke considered a still-running controller stopped");
                File.WriteAllText(release, "release owned child");
                await exit.WaitAsync(TimeSpan.FromSeconds(5));
                Check(controllers[0].HasExited, "smoke did not observe actual controller exit");
            }
            finally
            {
                File.WriteAllText(release, "release owned child");
                if (!owned.WaitForExit(5000)) { owned.Kill(); owned.WaitForExit(); }
                foreach (var controller in controllers) controller.Dispose();
                File.Delete(record);
            }
        }
        await CheckSmokeShutdown(Path.Combine(integration, "smoke-release"), throughJunction: false);
        Console.WriteLine("Windows smoke shutdown: actual controller handle pinned, foreign executable rejected, process exit observed.");
        if (OperatingSystem.IsWindows())
        {
            // A package smoke test can run the app through an NTFS directory
            // junction. The controller's kernel image path then resolves the
            // junction while Backend.Executable keeps the junction spelling.
            var junctionTarget = nativeResources + "-junction-target";
            Directory.Move(nativeResources, junctionTarget);
            try
            {
                var other = Path.Combine(integration, "other-backend", "cage.exe");
                Directory.CreateDirectory(Path.GetDirectoryName(other)!);
                File.Copy(Path.Combine(junctionTarget, "cage.exe"), other);
                var mklink = new System.Diagnostics.ProcessStartInfo(Path.Combine(Environment.SystemDirectory, "cmd.exe")) {
                    UseShellExecute = false, CreateNoWindow = true, RedirectStandardOutput = true, RedirectStandardError = true,
                    WorkingDirectory = AppContext.BaseDirectory,
                };
                foreach (var argument in new[] { "/d", "/c", "mklink", "/J", "resources", "resources-junction-target" }) mklink.ArgumentList.Add(argument);
                using (var link = System.Diagnostics.Process.Start(mklink)!)
                {
                    var errors = link.StandardError.ReadToEndAsync();
                    var output = await link.StandardOutput.ReadToEndAsync();
                    await link.WaitForExitAsync();
                    if (link.ExitCode != 0 || !File.GetAttributes(nativeResources).HasFlag(FileAttributes.ReparsePoint))
                        throw new IOException("fixture could not create a directory junction: " + output + await errors);
                }
                Check(!Backend.SameFile(other, executable), "smoke accepted a different file with the same name and contents");
                await CheckSmokeShutdown(Path.Combine(integration, "junction-smoke-release"), throughJunction: true);
            }
            finally
            {
                // Non-recursive deletion removes only the junction itself.
                if (Directory.Exists(nativeResources)) Directory.Delete(nativeResources);
                Directory.Move(junctionTarget, nativeResources);
            }
            Console.WriteLine("Windows smoke shutdown through NTFS junction: same executable accepted by file identity, foreign executable rejected.");
        }
        var retryAt = DateTimeOffset.UtcNow.AddHours(1).ToString("yyyy-MM-dd'T'HH:mm:ss'Z'");
        Directory.CreateDirectory(Backend.Root);
        Environment.SetEnvironmentVariable("CAGE_UPDATE_RETRY_AT", retryAt);
        var completion = new TaskCompletionSource(TaskCreationOptions.RunContinuationsAsynchronously);
        var failures = 0;
        using var updater = new AppUpdater(state => { if (state.GetValueOrDefault("phase") as string == "failed" && Interlocked.Increment(ref failures) == 1) completion.TrySetResult(); }, () => throw new Exception("unexpected installation"), () => {}, () => "fixture-publisher");
        updater.Handle("check");
        await completion.Task.WaitAsync(TimeSpan.FromSeconds(5));
        // Shown once, after the downloader has exited.
        await Task.Delay(300);
        Check(Volatile.Read(ref failures) == 1, "a failed check was shown " + Volatile.Read(ref failures) + " times");
        Check(updater.Handle("status").GetValueOrDefault("retryAt") as string == retryAt, "process-exit path lost retry deadline");
        updater.Handle("check"); updater.Handle("install");
        await Task.Delay(100);
        Check(File.ReadAllText(Path.Combine(Backend.Root, "retry-invocations")) == "x", "native check/install bypassed server cooldown");
        Console.WriteLine("Windows updater protocol: real subprocess preserved deadline; early check/install blocked.");
    }
    finally
    {
        Environment.SetEnvironmentVariable("CAGE_UPDATE_RETRY_AT", savedRetry);
        Directory.Delete(nativeResources, true);
    }
}
finally {
    Environment.SetEnvironmentVariable("CLAUDE_CAGE_CONFIG", savedProfile);
    Directory.Delete(integration, true);
}
