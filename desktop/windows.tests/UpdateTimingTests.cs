using Cage.Windows;

// The time limits of an update count only while the computer is awake, and
// the installer is not ended while it exchanges files.
internal static class UpdateTimingTests
{
    public static async Task Run()
    {
        var assertions = 0;
        void Check(bool value, string message) { assertions++; if (!value) throw new Exception(message); }

        // Follows an installer that ends after so many minutes, by a clock
        // that moves half a minute with every look.
        async Task<(bool Ended, double Minutes)> Install(double ends, Func<double, string?> phase)
        {
            var minutes = 0.0;
            var ended = await UpdateTiming.WaitForInstaller(() => minutes >= ends, () => phase(minutes), _ => { }, () => TimeSpan.FromMinutes(minutes),
                () => { minutes += 0.5; return Task.CompletedTask; });
            return (ended, minutes);
        }
        Check(await Install(9.5, _ => "unpacking_application") == (true, 9.5), "an installer within its time was ended");
        Check(await Install(60, _ => "unpacking_application") == (false, 10), "an installer that hangs while unpacking was not ended after 10 minutes");
        Check(await Install(60, _ => null) == (false, 10), "an installer without a record was not ended after 10 minutes");
        Check(await Install(12, minutes => minutes < 9 ? "unpacking_application" : "moving_previous_application") == (true, 12), "an installer was ended while it exchanged files");
        Check(await Install(60, _ => "publishing_application") == (false, 15), "an installer that hangs while it exchanges files is never ended");
        foreach (var phase in new[] { "preparing_file_transaction", "rechecking_running_application", "moving_previous_application", "moving_personal_files", "publishing_application",
            "cleaning_previous_application", "completing_file_transaction", "completing_cancelled_upgrade" })
            Check(UpdateTiming.ExchangingFiles(phase), "the installer can be ended in " + phase);
        foreach (var phase in new[] { null, "initializing", "recovering_previous_installation", "checking_destination", "unpacking_application", "copying_patched_application", "installing_webview_runtime" })
            Check(!UpdateTiming.ExchangingFiles(phase), "the installer gets extra time in " + phase);

        // The computer slept: both programs were still, and so was the clock.
        // Only the App's confirmation, written before, is there.
        async Task<bool> Confirm(Func<double, bool> confirmed, Func<double, bool> ended, double step)
        {
            var seconds = 0.0;
            return await UpdateTiming.WaitForConfirmation(() => Task.FromResult(confirmed(seconds)), () => ended(seconds), () => TimeSpan.FromSeconds(seconds),
                () => { seconds += step; return Task.CompletedTask; });
        }
        Check(await Confirm(seconds => seconds >= 100, _ => false, 1), "a confirmation within the time was missed");
        Check(await Confirm(seconds => seconds >= 500, _ => false, 600), "a confirmation that was there when the time ended was not read");
        Check(await Confirm(seconds => seconds >= 5, seconds => seconds >= 5, 5), "a confirmation written before the App handed over was not read");
        Check(!await Confirm(_ => false, _ => false, 1), "an App that never confirmed passed");
        Check(!await Confirm(_ => false, seconds => seconds >= 3, 1), "an App that ended without confirming passed");

        var before = UpdateTiming.Awake();
        await Task.Delay(60);
        var passed = UpdateTiming.Awake() - before;
        Check(passed >= TimeSpan.FromMilliseconds(40) && passed < TimeSpan.FromSeconds(30), "the clock of an update does not run: " + passed);
        using (var awake = new StayAwake())
        {
            Check(awake.Held == OperatingSystem.IsWindows(), "Windows was not asked to stay awake");
            awake.Dispose();
            Check(!awake.Held, "the request to stay awake was kept");
        }
        Console.WriteLine($"Update time limits: {assertions} assertions passed.");
    }
}
