using System.Collections.Concurrent;
using System.Reflection;
using System.Security.Cryptography;
using System.Security.Cryptography.X509Certificates;
using System.Text.Json;
using Cage.Windows;

internal static class AppUpdaterTests
{
    public static bool BackendFixture(string operation)
    {
        var phase = Environment.GetEnvironmentVariable("CAGE_UPDATER_TEST_PHASE");
        if (phase == null) return false;
        File.AppendAllText(Path.Combine(Backend.Root, "update-requests"), operation + "\n");
        if (File.Exists(AppUpdater.StartPlanPath)) File.AppendAllText(Path.Combine(Backend.Root, "plan-seen"), operation + "\n");
        // A download that is complete, as a full installer or with a patched
        // folder. Its installer is no signed program, so the App refuses it.
        if (operation == "download" && phase is "downloaded" or "downloaded-patch")
        {
            var job = Directory.CreateDirectory(Path.Combine(AppUpdater.Root, phase == "downloaded" ? "download-resume" : "download-patch")).FullName;
            var installer = Path.Combine(job, "Cage-setup.exe");
            File.WriteAllText(installer, "installer fixture");
            var stage = phase == "downloaded" ? "" : Directory.CreateDirectory(Path.Combine(job, "stage")).FullName;
            Console.WriteLine(JsonSerializer.Serialize(new {
                phase = "downloaded", latestVersion = "99.0.0", archivePath = installer, stagePath = stage,
                sha256 = Convert.ToHexString(SHA256.HashData(File.ReadAllBytes(installer))),
            }));
            return true;
        }
        Console.WriteLine(JsonSerializer.Serialize(new {
            phase = operation == "download" ? "failed" : phase,
            latestVersion = "99.0.0", message = "fixture response", discarded = phase == "discarded",
            retryAt = phase == "failed" ? DateTimeOffset.UtcNow.AddHours(1).ToString("O") : "",
        }));
        if (phase is "failed" or "discarded") Environment.Exit(1);
        return true;
    }

    // What Windows says about a program signed with a certificate it does not
    // trust. The certificate exists only in this test: its key is in memory
    // and no certificate store is touched.
    private static async Task OwnSignature(string root)
    {
        var folder = Directory.CreateDirectory(Path.Combine(root, "signature")).FullName;
        var signed = Path.Combine(folder, "signed.exe");
        File.Copy(Environment.ProcessPath!, signed);
        using var key = RSA.Create(2048);
        var request = new CertificateRequest("CN=Cage lite, O=gege-tlph, C=CN", key, HashAlgorithmName.SHA256, RSASignaturePadding.Pkcs1);
        request.CertificateExtensions.Add(new X509EnhancedKeyUsageExtension([new Oid("1.3.6.1.5.5.7.3.3")], false));
        using var certificate = request.CreateSelfSigned(DateTimeOffset.UtcNow.AddDays(-1), DateTimeOffset.UtcNow.AddDays(1));
        File.WriteAllBytes(signed + ".pfx", certificate.Export(X509ContentType.Pfx, "fixture"));
        using (var sign = new System.Diagnostics.Process { StartInfo = Backend.StartInfo(Path.Combine(Environment.SystemDirectory, "WindowsPowerShell", "v1.0", "powershell.exe"), "-NoProfile", "-NonInteractive", "-Command",
            "$c = [Security.Cryptography.X509Certificates.X509Certificate2]::new($env:SIGN_FILE + '.pfx', 'fixture', 'EphemeralKeySet'); (Set-AuthenticodeSignature -FilePath $env:SIGN_FILE -Certificate $c -HashAlgorithm SHA256).SignerCertificate.Subject") })
        {
            sign.StartInfo.Environment["SIGN_FILE"] = signed;
            // Windows PowerShell started from PowerShell 7 inherits its modules.
            sign.StartInfo.Environment.Remove("PSModulePath");
            sign.Start();
            var output = await sign.StandardOutput.ReadToEndAsync() + await sign.StandardError.ReadToEndAsync();
            await sign.WaitForExitAsync();
            if (!output.Contains("gege-tlph")) throw new Exception("the fixture was not signed: " + output);
        }
        uint Result(string path)
        {
            try { Authenticode.Publisher(path); return 0; }
            catch (IOException error) when (error.Message.IndexOf("0x", StringComparison.Ordinal) is > 0 and var at) { return Convert.ToUInt32(error.Message.Substring(at + 2, 8), 16); }
        }
        var release = Convert.ToHexString(SHA256.HashData(certificate.PublicKey.ExportSubjectPublicKeyInfo()));
        var untrusted = Result(signed);
        if (Authenticode.OwnSignatureFailure(signed, untrusted, release) is not PublisherNotTrustedException) throw new Exception($"a release build with an untrusted certificate (0x{untrusted:X8}) was not recognized");
        // The release's name on another key is not the release.
        if (Authenticode.OwnSignatureFailure(signed, untrusted, Authenticode.OfficialPublisherKey) is PublisherNotTrustedException) throw new Exception("the certificate's name was taken for the release's key");
        var bytes = File.ReadAllBytes(signed); bytes[4096] ^= 1; File.WriteAllBytes(signed, bytes);
        var changed = Result(signed);
        if (Authenticode.OwnSignatureFailure(signed, changed, release) is not SignatureDamagedException) throw new Exception($"a program changed after signing (0x{changed:X8}) was not recognized");
        var unsigned = Result(Environment.ProcessPath!);
        if (Authenticode.OwnSignatureFailure(Environment.ProcessPath!, unsigned, release) is PublisherNotTrustedException or SignatureDamagedException) throw new Exception($"an unsigned program (0x{unsigned:X8}) was taken for a release");
        Directory.Delete(folder, true);
    }

    // An update downloaded before this start. Its installer checks out here
    // unless a case says otherwise; whether it is signed is tested in Run.
    private static async Task KeptDownload(string root)
    {
        void Check(bool value, string message) { if (!value) throw new Exception(message); }
        const string stopped = "{\"status\":\"stopped\"}", running = "{\"status\":\"running\"}", unknown = "{\"status\":\"error\"}";
        var job = Path.Combine(AppUpdater.Root, "download-patch");
        var archive = Path.Combine(job, "Cage-setup.exe");
        var stage = Path.Combine(job, "stage");
        var tried = Path.Combine(AppUpdater.Root, "auto-install.txt");
        var skipped = Path.Combine(AppUpdater.Root, "patch-skip.txt");
        var requests = Path.Combine(root, "update-requests");
        var planSeen = Path.Combine(root, "plan-seen");
        var phases = new ConcurrentQueue<string>();
        int verified = 0, quits = 0, reconnected = 0;
        string refused = "";
        void Kept(string environment)
        {
            Environment.SetEnvironmentVariable("CAGE_UPDATER_TEST_ENVIRONMENT", environment);
            foreach (var file in new[] { tried, skipped, planSeen }) File.Delete(file);
            File.WriteAllText(requests, "");
            phases.Clear(); verified = quits = reconnected = 0; refused = "";
            if (Directory.Exists(job)) Directory.Delete(job, true);
            Directory.CreateDirectory(Path.Combine(stage, "resources"));
            File.WriteAllText(archive, "installer fixture"); File.WriteAllText(Path.Combine(job, "Cage-patch.zip"), "patch fixture");
            File.WriteAllText(Path.Combine(stage, "Cage.exe"), "program"); File.WriteAllText(Path.Combine(stage, "resources", "cage.exe"), "backend");
            File.WriteAllText(Path.Combine(stage, "Cage.install-files.json"), JsonSerializer.Serialize(new {
                version = 1, files = new[] { new { path = "Cage.exe", size = 7 }, new { path = "resources/cage.exe", size = 7 } },
            }));
            File.WriteAllText(AppUpdater.StartPlanPath, JsonSerializer.Serialize(new {
                Archive = archive, Digest = Convert.ToHexString(SHA256.HashData(File.ReadAllBytes(archive))), Version = "99.0.0",
                Publisher = Authenticode.OfficialPublisherKey, UnsignedSource = true, Stage = stage,
            }));
        }
        // An unsigned program updating to the release: the helper's own copy,
        // this test program, then needs no signature.
        AppUpdater Start() => new(s => phases.Enqueue(s.GetValueOrDefault("phase") as string ?? ""), () => quits++, () => reconnected++,
            () => throw new IOException("unsigned fixture"), null, () => true)
        {
            VerifyArchive = (_, _, _, _) => { Interlocked.Increment(ref verified); if (refused.Length > 0) throw new IOException(refused); },
        };
        var busy = typeof(AppUpdater).GetField("cancellation", BindingFlags.Instance | BindingFlags.NonPublic)!;
        async Task<Dictionary<string, object?>> Settled(AppUpdater updater)
        {
            using var deadline = new CancellationTokenSource(TimeSpan.FromSeconds(60));
            while (busy.GetValue(updater) != null) await Task.Delay(10, deadline.Token);
            return updater.Handle("status");
        }

        // The environment runs: the start goes on, and the update is offered
        // from what is here. The page, which checks an idle updater, finds it
        // at work at once.
        Environment.SetEnvironmentVariable("CAGE_UPDATER_TEST_PHASE", "available");
        Kept(running);
        using (var updater = Start())
        {
            Check(!await updater.InstallAtStart(), "an update was installed while the environment ran");
            Check(phases.TryPeek(out var first) && first == "verifying", "the page of a start with a running environment finds the updater idle");
            updater.Handle("check"); updater.Handle("install");
            var state = await Settled(updater);
            Check(state["phase"] as string == "ready" && state["latestVersion"] as string == "99.0.0" && verified == 1, $"a kept download beside a running environment: {state["phase"]}, verified {verified} times");
            updater.Handle("check"); updater.Handle("install");
            Check(updater.Handle("status")["phase"] as string == "ready" && File.ReadAllText(requests) == "", "a downloaded update was asked for again: " + File.ReadAllText(requests));
            Check(File.Exists(AppUpdater.StartPlanPath) && File.Exists(Path.Combine(stage, "Cage.exe")) && !File.Exists(tried), "the later start lost its update or its attempt");
            Check(!phases.Contains("installing") && !Directory.EnumerateFiles(AppUpdater.Root, "helper-*.exe").Any(), "an update was prepared while the environment ran");
        }
        // It does not check out: as at any start, but this was no attempt.
        Kept(running); refused = "fixture refusal";
        using (var updater = Start())
        {
            Check(!await updater.InstallAtStart(), "a refused update was installed");
            var state = await Settled(updater);
            Check(state["phase"] as string == "failed" && (state["message"] as string)?.StartsWith("更新失败，原因是更新安装包没有通过校验，仍在用 ") == true, "a refused update beside a running environment ended as " + state["phase"]);
            Check(!File.Exists(AppUpdater.StartPlanPath) && !Directory.Exists(job) && File.Exists(skipped) && !File.Exists(tried), "what a refused update beside a running environment left");
        }
        // A folder that is not whole is never installed or offered. Both
        // downloads stay: the next check builds it again from them.
        foreach (var environment in new[] { stopped, running })
            foreach (var (name, damage) in new (string, Action)[] {
                ("folder", () => Directory.Delete(stage, true)),
                ("file", () => File.Delete(Path.Combine(stage, "resources", "cage.exe"))),
                ("rest of a file", () => File.WriteAllText(Path.Combine(stage, "Cage.exe"), "prog")),
                ("file list", () => File.Delete(Path.Combine(stage, "Cage.install-files.json"))),
                ("rest of the file list", () => File.WriteAllText(Path.Combine(stage, "Cage.install-files.json"), "{\"version\":1,\"files\":[")),
            })
            {
                Kept(environment); damage();
                using var updater = Start();
                Check(!await updater.InstallAtStart(), $"an update without its {name} was installed");
                var state = await Settled(updater);
                Check(state["phase"] as string == "idle" && verified == 0 && !phases.Contains("ready"), $"an update without its {name} ended as {state["phase"]}");
                Check(!File.Exists(AppUpdater.StartPlanPath) && File.Exists(archive) && File.Exists(Path.Combine(job, "Cage-patch.zip")) && !File.Exists(tried) && !File.Exists(skipped), $"what an update without its {name} left");
            }
        // A download replaces what the plan names; a check does not.
        foreach (var operation in new[] { "check", "install" })
        {
            Kept(stopped);
            using var updater = Start();
            updater.Handle(operation);
            await Settled(updater);
            Check(File.Exists(planSeen) == (operation == "check") && File.Exists(AppUpdater.StartPlanPath) == (operation == "check"), $"the plan of the earlier download during and after \"{operation}\"");
        }
        Environment.SetEnvironmentVariable("CAGE_UPDATER_TEST_PHASE", null);
        // Its one attempt was made: only a click installs this version, also
        // when the plan was written before that attempt.
        Kept(stopped); File.WriteAllText(tried, "99.0.0");
        using (var updater = Start())
            Check(!await updater.InstallAtStart() && verified == 0 && phases.IsEmpty && !File.Exists(AppUpdater.StartPlanPath), "a version that was tried once was installed by itself again: " + string.Join(",", phases));

        if (OperatingSystem.IsWindows())
        {
            // The test apphost needs its files beside the helper's copy.
            foreach (var file in Directory.EnumerateFiles(AppContext.BaseDirectory)) File.Copy(file, Path.Combine(AppUpdater.Root, Path.GetFileName(file)), true);
            Environment.SetEnvironmentVariable("CAGE_UPDATER_TEST_HELPER", "READY");
            // Only the preparation learns that the environment runs: that was
            // no attempt, and the later start makes it.
            Kept(unknown);
            Environment.SetEnvironmentVariable("CAGE_UPDATER_TEST_PREPARATION", "{\"status\":\"stop_required\"}");
            using (var updater = Start())
            {
                Check(!await updater.InstallAtStart() && quits == 0, "an update was installed while the environment ran");
                var state = await Settled(updater);
                Check(phases.Contains("installing") && state["phase"] as string == "ready", $"an update whose preparation found the environment running ended as {state["phase"]}: {state["message"]}");
                Check(!File.Exists(tried) && File.Exists(AppUpdater.StartPlanPath), "the environment running used up the one attempt");
            }
            // The same after a click, then the click that installs it: from
            // what is here, with nothing asked for.
            Kept(running);
            using (var updater = Start())
            {
                await updater.InstallAtStart(); await Settled(updater);
                updater.Handle("complete");
                var state = await Settled(updater);
                Check(state["phase"] as string == "failed" && (state["message"] as string)?.Contains("环境仍在运行") == true && reconnected == 1, $"a click while the environment ran ended as {state["phase"]}: {state["message"]}");
                Check(!File.Exists(tried) && File.Exists(AppUpdater.StartPlanPath), "the environment running counted as a failed installation");
                Environment.SetEnvironmentVariable("CAGE_UPDATER_TEST_PREPARATION", "{\"status\":\"prepared\"}");
                Check(updater.Handle("install")["phase"] as string == "ready", "the update is no longer offered");
                updater.Handle("complete");
                state = await Settled(updater);
                Check(quits == 1 && state["phase"] as string == "installing" && File.ReadAllText(requests) == "", $"a downloaded update could not be installed: {state["phase"]}: {state["message"]}");
            }
            Environment.SetEnvironmentVariable("CAGE_UPDATER_TEST_HELPER", null);
            Environment.SetEnvironmentVariable("CAGE_UPDATER_TEST_PREPARATION", null);
            // The helper is let go and ends by itself.
            var helper = Directory.EnumerateFiles(AppUpdater.Root, "helper-*.exe").Single();
            for (var wait = 0; File.Exists(helper); wait++)
                try { File.Delete(helper); }
                catch (UnauthorizedAccessException) when (wait < 200) { await Task.Delay(50); }
        }
        foreach (var file in new[] { AppUpdater.StartPlanPath, tried, skipped }) File.Delete(file);
        Directory.Delete(job, true);
        Environment.SetEnvironmentVariable("CAGE_UPDATER_TEST_ENVIRONMENT", null);
    }

    public static async Task Run()
    {
        var root = Path.Combine(OperatingSystem.IsMacOS() ? "/private/tmp" : Path.GetTempPath(), "cage-updater-test-" + Guid.NewGuid());
        var resources = Path.Combine(AppContext.BaseDirectory, "resources");
        if (Directory.Exists(resources)) throw new IOException("updater fixture requires an unused resources directory");
        var savedProfile = Environment.GetEnvironmentVariable("CLAUDE_CAGE_CONFIG");
        var savedPhase = Environment.GetEnvironmentVariable("CAGE_UPDATER_TEST_PHASE");
        Directory.CreateDirectory(root);
        Directory.CreateDirectory(resources);
        try
        {
            Environment.SetEnvironmentVariable("CLAUDE_CAGE_CONFIG", Path.Combine(root, "config.json"));
            foreach (var file in Directory.EnumerateFiles(AppContext.BaseDirectory))
                File.Copy(file, Path.Combine(resources, Path.GetFileName(file)));
            File.Copy(Environment.ProcessPath!, Backend.Executable, true);
            if (!OperatingSystem.IsWindows()) File.SetUnixFileMode(Backend.Executable, File.GetUnixFileMode(Environment.ProcessPath!));
            // The copy that installed the last update is removed at a later
            // start; one still running (locked) and other files stay.
            Directory.CreateDirectory(AppUpdater.Root);
            var finishedHelper = Path.Combine(AppUpdater.Root, "helper-" + Guid.NewGuid() + ".exe");
            var runningHelper = Path.Combine(AppUpdater.Root, "helper-" + Guid.NewGuid() + ".exe");
            var unrelated = Path.Combine(AppUpdater.Root, "keep.txt");
            foreach (var file in new[] { finishedHelper, runningHelper, unrelated }) File.WriteAllText(file, "fixture");
            using (var running = new FileStream(runningHelper, FileMode.Open, FileAccess.Read, FileShare.Read))
            using (new AppUpdater(_ => { }, () => { }, () => { }, () => "fixture-publisher"))
            {
                if (File.Exists(finishedHelper)) throw new Exception("finished update helper was left behind");
                if (OperatingSystem.IsWindows() && !File.Exists(runningHelper)) throw new Exception("a running update helper was deleted");
                if (!File.Exists(unrelated)) throw new Exception("an unrelated update file was deleted");
            }
            File.Delete(runningHelper); File.Delete(unrelated);
            // The backup of an update that was cut off goes after a week, but
            // not while a helper runs or an installation is unfinished.
            var target = Path.Combine(root, "installed");
            var backup = Path.Combine(AppUpdater.Root, "previous-" + Guid.NewGuid());
            var other = Path.Combine(AppUpdater.Root, "previous-kept");
            Directory.CreateDirectory(Path.Combine(backup, "resources")); File.WriteAllText(Path.Combine(backup, "resources", "cage.exe"), "fixture");
            Directory.CreateDirectory(other);
            var week = DateTime.UtcNow.AddDays(7);
            foreach (var (blocker, now, kept) in new (string?, DateTime, bool)[] {
                (null, week.AddMinutes(-10), true), (null, DateTime.UtcNow.AddDays(-30), true),
                (target + ".cage-installation.json", week.AddMinutes(10), true), (target + ".cage-installation.json.prepared", week.AddMinutes(10), true),
                (Path.Combine(AppUpdater.Root, "helper-" + Guid.NewGuid() + ".exe"), week.AddMinutes(10), true),
                (null, week.AddMinutes(10), false),
            })
            {
                if (blocker != null) File.WriteAllText(blocker, "fixture");
                AppUpdater.RemoveOldBackups(target, now);
                if (Directory.Exists(backup) != kept || !Directory.Exists(other)) throw new Exception($"backup kept={Directory.Exists(backup)} at {now:O} beside {Path.GetFileName(blocker)}");
                if (blocker != null) File.Delete(blocker);
            }
            Directory.Delete(other);
            var requests = Path.Combine(root, "update-requests");
            var phases = new ConcurrentQueue<string>();
            void Check(bool value, string message) { if (!value) throw new Exception(message); }
            async Task<Dictionary<string, object?>> Exercise(string operation, string backendPhase, Func<string>? publisher, string expectedOperation, Func<bool>? canUpgradeUnsigned = null, bool invalidPackage = false)
            {
                phases.Clear();
                File.WriteAllText(requests, "");
                Environment.SetEnvironmentVariable("CAGE_UPDATER_TEST_PHASE", backendPhase);
                using var updater = new AppUpdater(s => phases.Enqueue(s.GetValueOrDefault("phase") as string ?? ""),
                    () => throw new Exception("unexpected installation"), () => throw new Exception("unexpected restart"), publisher, null, canUpgradeUnsigned);
                if (invalidPackage)
                {
                    var archive = Path.Combine(AppUpdater.Root, "download-test", "Cage-setup.exe");
                    Directory.CreateDirectory(Path.GetDirectoryName(archive)!);
                    File.WriteAllText(archive, "damaged");
                    var plan = new InstallPlan(archive, "unused", "99.0.0", "fixture-publisher", root, 1, 2, Guid.NewGuid().ToString());
                    typeof(AppUpdater).GetField("prepared", BindingFlags.Instance | BindingFlags.NonPublic)!.SetValue(updater, plan);
                    try { updater.RequireReady("INVALID_PACKAGE"); }
                    catch (IOException error) when (error.Message.Contains("重新下载")) { }
                    Check(!File.Exists(archive), "rejected installer not discarded");
                }
                updater.Handle(operation);
                if (invalidPackage) Check(!phases.Contains("ready"), "retry offered a rejected installer again");
                // Wait for both terminal state publication and subprocess cleanup.
                var running = typeof(AppUpdater).GetField("cancellation", BindingFlags.Instance | BindingFlags.NonPublic)!;
                using var deadline = new CancellationTokenSource(TimeSpan.FromSeconds(15));
                while (running.GetValue(updater) != null) await Task.Delay(10, deadline.Token);
                var state = updater.Handle("status");
                Check(File.ReadAllText(requests) == expectedOperation + "\n", "unexpected backend operation");
                if (backendPhase == "failed")
                {
                    Check(!string.IsNullOrEmpty(state.GetValueOrDefault("retryAt") as string), "retry deadline lost");
                    updater.Handle("check"); updater.Handle("install");
                    await Task.Delay(100);
                    Check(File.ReadAllText(requests) == expectedOperation + "\n", "cooldown bypassed");
                }
                return state;
            }

            // On Windows exercise the real WinVerifyTrust path with this unsigned executable.
            // Without Cage.install-id in AppContext.BaseDirectory, default unsigned upgrade is disabled.
            Func<string>? unsigned = OperatingSystem.IsWindows() ? null : () => throw new IOException("unsigned fixture");
            foreach (var operation in new[] { "check", "install" })
            {
                var state = await Exercise(operation, "available", unsigned, "check");
                Check(state["phase"] as string == "manual", "unsigned build did not offer manual update");
                Check(state["latestVersion"] as string == "99.0.0", "manual update lost release version");
                Check(state.GetValueOrDefault("officialUpgrade") as bool? != true, "manual update must not advertise officialUpgrade");
                Check(!phases.Contains("available") && !phases.Contains("downloading"), "unsigned build exposed automatic installation");
                Check((state["message"] as string)?.Contains("从发布页下载安装包") == true, "manual update omitted release guidance");
            }
            var untrusted = await Exercise("install", "available", () => throw new CryptographicException("untrusted"), "check");
            Check(untrusted["phase"] as string == "manual", "unverifiable signer allowed a download");
            // A release build whose certificate this computer does not trust
            // refuses every downloaded installer: it is no unsigned build.
            foreach (var (failure, reason) in new (Func<string>, string)[] {
                (() => throw new PublisherNotTrustedException("0x800B0109"), "没有信任 Cage lite 的发布者证书"),
                (() => throw new SignatureDamagedException("0x80096010"), "签名已损坏"),
            })
            {
                var refusedOwn = await Exercise("install", "available", failure, "check", () => true);
                Check(refusedOwn["phase"] as string == "manual" && (refusedOwn["message"] as string)?.Contains(reason) == true, "own signature refused: " + refusedOwn["phase"] + " " + refusedOwn["message"]);
                Check(refusedOwn.GetValueOrDefault("officialUpgrade") as bool? != true, "a release build was offered the official release");
            }
            if (OperatingSystem.IsWindows()) await OwnSignature(root);
            var current = await Exercise("check", "current", unsigned, "check");
            Check(current["phase"] as string == "current", "current build showed a spurious manual update");
            var unsignedUpgradeCheck = await Exercise("check", "available", unsigned, "check", () => true);
            Check(unsignedUpgradeCheck["phase"] as string == "available", "eligible unsigned build did not offer official upgrade");
            Check(unsignedUpgradeCheck.GetValueOrDefault("officialUpgrade") as bool? == true, "eligible unsigned build did not mark officialUpgrade");
            await Exercise("install", "available", unsigned, "download", () => true);
            var unsignedUpgradeCurrent = await Exercise("check", "current", unsigned, "check", () => true);
            Check(unsignedUpgradeCurrent.GetValueOrDefault("officialUpgrade") as bool? != true, "current phase must clear officialUpgrade");
            var signed = await Exercise("check", "available", () => "fixture-publisher", "check", () => true);
            Check(signed["phase"] as string == "available", "trusted publisher lost automatic update option");
            Check(signed.GetValueOrDefault("officialUpgrade") as bool? != true, "signed build must not mark officialUpgrade");
            await Exercise("install", "available", () => "fixture-publisher", "download", () => true);
            await Exercise("install", "available", () => "fixture-publisher", "download", invalidPackage: true);
            // An update installer that does not check out: the next attempt
            // uses the full installer. A refused full installer skips nothing.
            var skipped = Path.Combine(AppUpdater.Root, "patch-skip.txt");
            foreach (var (downloaded, job, skip) in new[] { ("downloaded", "download-resume", false), ("downloaded-patch", "download-patch", true) })
            {
                File.Delete(skipped);
                var refused = await Exercise("install", downloaded, () => "fixture-publisher", "download");
                Check(refused["phase"] as string == "failed", "an installer that is not signed was accepted");
                Check(phases.Contains("verifying"), "the update failed before its installer was checked: " + refused["message"]);
                Check(!Directory.Exists(Path.Combine(AppUpdater.Root, job)), "a refused download was kept");
                Check(File.Exists(skipped) == skip && (!skip || File.ReadAllText(skipped) == "99.0.0"), "patch-skip.txt after a refused " + job);
                // The page fetches a full installer that did not check out
                // again only on a click; without the patch it is a new try.
                var offered = await Exercise("check", "available", () => "fixture-publisher", "check");
                Check(offered.GetValueOrDefault("downloadRefused") as bool? == !skip, "a refused " + job + " is offered as " + offered.GetValueOrDefault("downloadRefused"));
                File.Delete(Path.Combine(AppUpdater.Root, "download-refused.txt"));
            }
            // A refused installer that cannot be deleted: the failure is shown
            // and the next update runs.
            if (OperatingSystem.IsWindows())
            {
                Environment.SetEnvironmentVariable("CAGE_UPDATER_TEST_PHASE", "downloaded");
                var held = Path.Combine(AppUpdater.Root, "download-resume", "Cage-setup.exe");
                var running = typeof(AppUpdater).GetField("cancellation", BindingFlags.Instance | BindingFlags.NonPublic)!;
                using var updater = new AppUpdater(s => { if (s["phase"] as string == "verifying") File.SetAttributes(held, FileAttributes.ReadOnly); }, () => { }, () => { }, () => "fixture-publisher");
                foreach (var attempt in new[] { "first", "second" })
                {
                    if (File.Exists(held)) File.SetAttributes(held, FileAttributes.Normal);
                    File.WriteAllText(requests, "");
                    updater.Handle("install");
                    using var deadline = new CancellationTokenSource(TimeSpan.FromSeconds(15));
                    while (running.GetValue(updater) != null) await Task.Delay(10, deadline.Token);
                    Check(File.Exists(held) && updater.Handle("status")["phase"] as string == "failed" && File.ReadAllText(requests) == "download\n", $"the {attempt} download that could not be deleted ended as {updater.Handle("status")["phase"]}");
                }
                File.SetAttributes(held, FileAttributes.Normal); Directory.Delete(Path.GetDirectoryName(held)!, true);
            }
            // The downloader discarded an installer with another digest.
            var discarded = await Exercise("install", "discarded", () => "fixture-publisher", "download");
            Check(discarded["phase"] as string == "failed", "a discarded download passed");
            Check((await Exercise("check", "available", () => "fixture-publisher", "check"))["downloadRefused"] as bool? == true, "a discarded installer is downloaded again at every start");
            File.Delete(Path.Combine(AppUpdater.Root, "download-refused.txt"));
            // Install at start: only a download this App verified is kept for
            // the next start, which checks its archive again before anything
            // else; a plan that does not hold goes, and the state stays idle.
            var startPlan = AppUpdater.StartPlanPath;
            Check(!File.Exists(startPlan), "a refused download was kept for the next start");
            // A version is installed by itself once: each case starts anew.
            var tried = Path.Combine(AppUpdater.Root, "auto-install.txt");
            Dictionary<string, object?> started = [];
            async Task<bool> AtStart(string? plan, Func<string>? publisher = null, bool refused = false)
            {
                phases.Clear(); File.Delete(tried);
                if (plan != null) File.WriteAllText(startPlan, plan);
                using var updater = new AppUpdater(s => phases.Enqueue(s.GetValueOrDefault("phase") as string ?? ""),
                    () => throw new Exception("unexpected installation"), () => throw new Exception("unexpected restart"), publisher ?? (() => "fixture-publisher"), null, () => false);
                var installed = await updater.InstallAtStart();
                started = updater.Handle("status");
                Check(phases.Contains("failed") == refused && started["phase"] as string == (refused ? "failed" : "idle"), "an update at start ended as " + started["phase"]);
                Check(File.Exists(tried) == refused && (!refused || File.ReadAllText(tried) == "99.0.0"), "auto-install.txt after a start that ended as " + started["phase"]);
                return installed;
            }
            string Plan(string version, string publisher = "fixture-publisher")
            {
                var archive = Path.Combine(AppUpdater.Root, "download-resume", "Cage-setup.exe");
                Directory.CreateDirectory(Path.GetDirectoryName(archive)!);
                File.WriteAllText(archive, "installer fixture");
                var digest = Convert.ToHexString(SHA256.HashData(File.ReadAllBytes(archive)));
                return JsonSerializer.Serialize(new { Archive = archive, Digest = digest, Version = version, Publisher = publisher, UnsignedSource = false, Stage = (string?)null });
            }
            var startJob = Path.Combine(AppUpdater.Root, "download-resume");
            Check(!await AtStart(null) && phases.IsEmpty, "a start without a kept download did something");
            Check(!await AtStart(Plan("0.0.1")) && !File.Exists(startPlan) && phases.IsEmpty, "a kept download of an older version was not dropped");
            Check(!await AtStart("{not json") && !File.Exists(startPlan), "a damaged plan was kept");
            Directory.Delete(startJob, true);
            Check(!await AtStart(JsonSerializer.Serialize(new { Archive = Path.Combine(startJob, "Cage-setup.exe"), Digest = "00", Version = "99.0.0", Publisher = "fixture-publisher", UnsignedSource = false, Stage = (string?)null })) &&
                !File.Exists(startPlan) && phases.IsEmpty, "a plan whose download is gone was kept");
            Check(!await AtStart(Plan("99.0.0", "another-publisher")) && !File.Exists(startPlan) && !Directory.Exists(startJob), "a download for another publisher was kept");
            Check(!await AtStart(Plan("99.0.0"), refused: true) && phases.Contains("verifying") && !File.Exists(startPlan) && !Directory.Exists(startJob), "a kept installer that is not signed was not refused at start");
            Check((started["message"] as string)?.StartsWith("更新失败，原因是更新安装包没有通过校验，仍在用 ") == true && started["latestVersion"] as string == "99.0.0", "the page cannot say why the update was not installed at start: " + started["message"]);
            Check(!await AtStart(JsonSerializer.Serialize(new { Archive = Path.Combine(AppUpdater.Root, "elsewhere", "Cage-setup.exe"), Digest = "00", Version = "99.0.0", Publisher = "fixture-publisher", UnsignedSource = false, Stage = (string?)null })) &&
                !File.Exists(startPlan), "a plan outside the download folders was kept");
            // A start made by the update helper leaves it; after a failed
            // update it is not tried again by itself.
            Environment.SetEnvironmentVariable("CAGE_UPDATE_CONFIRMATION", Guid.NewGuid().ToString());
            try { Check(!await AtStart(Plan("99.0.0")) && File.Exists(startPlan) && phases.IsEmpty, "the update helper's start touched the kept download"); }
            finally { Environment.SetEnvironmentVariable("CAGE_UPDATE_CONFIRMATION", null); }
            // A quit asked for before the new version confirmed its update
            // waits for the confirmation, but not for one that will not come.
            Environment.SetEnvironmentVariable("CAGE_UPDATE_CONFIRMATION", Guid.NewGuid().ToString());
            try
            {
                using var starting = new AppUpdater(_ => { }, () => { }, () => { }, () => "fixture-publisher");
                var quit = starting.ConfirmationSettled(() => false, TimeSpan.FromSeconds(30), default);
                await Task.Delay(300);
                Check(!quit.IsCompleted, "a quit did not wait for the update's confirmation");
                bool Hides(bool quitting = false, bool completingUpdate = false, bool atStart = false, bool pageShown = false, bool forced = false) => starting.ClosesToTray(quitting, completingUpdate, atStart, pageShown, forced);
                Check(Hides(atStart: true) && Hides(completingUpdate: true) && Hides(pageShown: true), "closing the window ended an update's first start, its completion or a shown workbench");
                // A start that failed waits for nothing; a quit and Windows
                // closing the App always end it.
                Check(!Hides() && !Hides(quitting: true, completingUpdate: true, atStart: true, pageShown: true) && !Hides(forced: true, completingUpdate: true, atStart: true, pageShown: true), "closing the window kept an App that has to end");
                await starting.ConfirmationSettled(() => true, TimeSpan.FromSeconds(30), default).WaitAsync(TimeSpan.FromSeconds(5));
                await starting.ConfirmationSettled(() => false, TimeSpan.FromMilliseconds(200), default).WaitAsync(TimeSpan.FromSeconds(5));
                Check(starting.ConfirmationSettling, "the update was confirmed without its page");
                starting.MarkReady();
                await quit.WaitAsync(TimeSpan.FromSeconds(10));
                Check(!starting.ConfirmationSettling, "a quit went on before the update helper could read the confirmation");
                Check(!Hides(atStart: true), "a start with nothing left to confirm hid its window");
            }
            finally { Environment.SetEnvironmentVariable("CAGE_UPDATE_CONFIRMATION", null); }
            File.WriteAllText(Path.Combine(AppUpdater.Root, "last-result.json"), JsonSerializer.Serialize(new { success = false, message = "fixture failure" }));
            phases.Clear();
            using (var afterFailure = new AppUpdater(s => phases.Enqueue(s.GetValueOrDefault("phase") as string ?? ""), () => throw new Exception("unexpected installation"), () => throw new Exception("unexpected restart"), () => "fixture-publisher"))
                Check(!await afterFailure.InstallAtStart() && !File.Exists(startPlan) && !phases.Contains("verifying") && Directory.Exists(startJob), "a download was installed again by itself after a failed update");
            Directory.Delete(startJob, true);
            await KeptDownload(root);
            // An unknown state of the environment is left to the preparation.
            Directory.CreateDirectory(startJob);
            foreach (var answer in new[] { "{\"status\":\"error\",\"message\":\"unknown\"}", "no answer" })
            {
                Environment.SetEnvironmentVariable("CAGE_UPDATER_TEST_ENVIRONMENT", answer);
                File.Delete(tried); phases.Clear();
                File.WriteAllText(startPlan, Plan("99.0.0"));
                using var updater = new AppUpdater(s => phases.Enqueue(s.GetValueOrDefault("phase") as string ?? ""), () => throw new Exception("unexpected installation"), () => throw new Exception("unexpected restart"), () => "fixture-publisher");
                Check(!await updater.InstallAtStart() && phases.Contains("verifying") && !File.Exists(startPlan) && File.Exists(tried) && !Directory.Exists(startJob),
                    $"an update at start with the environment's answer {answer}: " + string.Join(",", phases));
            }
            Environment.SetEnvironmentVariable("CAGE_UPDATER_TEST_ENVIRONMENT", null);
            // Every start whose page downloads the update again ends with the
            // plan for the next one (Run). A version that failed once, at any
            // step, waits for a click from then on; a newer one does not.
            InstallPlan Prepared(string version) => new(Path.Combine(startJob, "Cage-setup.exe"), "00", version, "fixture-publisher", root, 1, 2, Guid.NewGuid().ToString());
            async Task<string> Starts(string version, int count)
            {
                var attempts = "";
                for (var start = 0; start < count; start++)
                {
                    AppUpdater.KeepForStart(Prepared(version));
                    Directory.CreateDirectory(startJob); File.WriteAllText(Path.Combine(startJob, "Cage-setup.exe"), "installer fixture");
                    phases.Clear();
                    using var updater = new AppUpdater(s => phases.Enqueue(s.GetValueOrDefault("phase") as string ?? ""), () => throw new Exception("unexpected installation"), () => throw new Exception("unexpected restart"), () => "fixture-publisher");
                    Check(!await updater.InstallAtStart(), "a refused installer was installed");
                    attempts += phases.Contains("verifying") ? "x" : "-";
                }
                return attempts;
            }
            File.Delete(tried);
            var attempted = string.Join(" ", await Starts("99.0.0", 4), await Starts("99.0.1", 3), await Starts("99.0.0", 2));
            Check(attempted == "x--- x-- --", "starts that installed a failing version, a newer one, then the first: " + attempted);
            // The helper writes a failure down as well, whoever started it.
            File.Delete(tried);
            using (var helper = new System.Diagnostics.Process { StartInfo = Backend.StartInfo(Environment.ProcessPath!, "--install-update") })
            {
                helper.StartInfo.RedirectStandardInput = true;
                helper.Start();
                File.Delete(skipped);
                await helper.StandardInput.WriteLineAsync(JsonSerializer.Serialize(Prepared("99.0.0") with { ReportPreparationFailure = true, Stage = Path.Combine(startJob, "stage") }));
                helper.StandardInput.Close();
                using var limit = new CancellationTokenSource(TimeSpan.FromSeconds(30));
                await helper.WaitForExitAsync(limit.Token);
                Check(helper.ExitCode == 1 && File.Exists(tried) && File.ReadAllText(tried) == "99.0.0", "the update helper did not record its failure");
                Check(!File.Exists(skipped), "a failure that says nothing about the patch gave it up");
            }
            Check(await Starts("99.0.0", 1) == "-", "a version that failed after a click was installed by itself");
            // A preparation that fails says why, and the download stays for a
            // click. This plan's publisher cannot be the one it names.
            if (OperatingSystem.IsWindows())
                foreach (var atStart in new[] { true, false })
                {
                    File.Delete(tried); phases.Clear();
                    var reconnected = 0;
                    using var updater = new AppUpdater(s => phases.Enqueue(s.GetValueOrDefault("phase") as string ?? ""), () => throw new Exception("unexpected installation"), () => reconnected++, () => "fixture-publisher");
                    typeof(AppUpdater).GetField("prepared", BindingFlags.Instance | BindingFlags.NonPublic)!.SetValue(updater, Prepared("99.0.0") with { UnsignedSource = true });
                    var installing = (Task<bool>)typeof(AppUpdater).GetMethod("Install", BindingFlags.Instance | BindingFlags.NonPublic)!.Invoke(updater, [atStart])!;
                    Check(!await installing, "a preparation that failed installed something");
                    var state = updater.Handle("status");
                    Check(state["phase"] as string == "failed" && state["message"] as string == "安装计划发布者不匹配", $"a failed preparation ended as {state["phase"]}: {state["message"]}");
                    Check(reconnected == (atStart ? 0 : 1), "the workbench was reconnected at the wrong time");
                    Check(File.Exists(tried) || atStart, "a failed installation can be repeated by the next start");
                    Check(updater.Handle("install")["phase"] as string == "ready", "the download is no longer offered");
                }
            File.Delete(tried);
            Directory.Delete(startJob, true);
            var failed = await Exercise("check", "failed", unsigned, "check");
            Check(failed["phase"] as string == "failed", "network failure was hidden as manual update");
            Check(phases.Count(phase => phase == "failed") == 1, "a failed update was shown " + phases.Count(phase => phase == "failed") + " times");
            Console.WriteLine("Windows updater eligibility: unsigned/untrusted manual fallback, eligible official upgrade, trusted download and cooldown passed.");
        }
        finally
        {
            Environment.SetEnvironmentVariable("CLAUDE_CAGE_CONFIG", savedProfile);
            Environment.SetEnvironmentVariable("CAGE_UPDATER_TEST_PHASE", savedPhase);
            Directory.Delete(resources, true);
            Directory.Delete(root, true);
        }
    }
}
