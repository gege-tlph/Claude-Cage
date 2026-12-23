using Cage.Windows;

// The first decision of a start (Program.Main), for every combination of what
// it can find: who started it, a window of an update or a repair, a held
// installation lock, a running helper, a rollback, a record of an interrupted
// installation and a program that is gone. Then what changes while it looks.
internal static class AppStartTests
{
    private static int assertions;

    private static void Check(bool value, string message)
    {
        assertions++;
        if (!value) throw new Exception(message);
    }

    private enum Helper { None, Current, Legacy }

    private static readonly bool[] Either = [false, true];

    // The decision and the seconds it took, by a clock that only its own
    // pauses move.
    private static (StartStep Step, double Seconds, bool Forwarded) Next(StartedBy by, Helper helper, Func<double, bool> window, Func<double, bool> locked, bool rolling, bool pending, bool damaged)
    {
        var tenths = 0;
        var forwarded = false;
        var step = AppStart.Next(by, new StartProbes(() => window(tenths / 10.0) && (forwarded = true), () => locked(tenths / 10.0),
            () => helper == Helper.None ? null : helper.ToString(), name => name == nameof(Helper.Legacy), () => rolling, () => pending, () => damaged,
            () => TimeSpan.FromMilliseconds(tenths * 100), () => { if (++tenths > 600) throw new Exception("a start that never decides"); }));
        return (step, tenths / 10.0, forwarded);
    }

    public static void Run()
    {
        foreach (var by in Enum.GetValues<StartedBy>())
        foreach (var helper in Enum.GetValues<Helper>())
        foreach (var window in Either)
        foreach (var locked in Either)
        foreach (var rolling in Either)
        foreach (var pending in Either)
        foreach (var damaged in Either)
        {
            var (step, seconds, forwarded) = Next(by, helper, _ => window, _ => locked, rolling, pending, damaged);
            var expected = Expected(by, helper, window, locked, rolling, pending, damaged);
            var state = $"{by}, helper {helper}, window {window}, locked {locked}, rolling back {rolling}, pending {pending}, damaged {damaged}";
            Check((step, seconds) == expected, $"{state}: {step} after {seconds} s, not {expected}");
            Check(step != StartStep.Done || !window || forwarded, state + ": the window stayed behind");
        }
        Changes();
        Console.WriteLine($"Windows start of the App: {assertions} assertions passed.");
    }

    private static (StartStep, double) Expected(StartedBy by, Helper helper, bool window, bool locked, bool rolling, bool pending, bool damaged)
    {
        switch (by)
        {
            // Unattended: it only says that the installation is in use.
            case StartedBy.SmokeTest: return (locked ? StartStep.Refused : StartStep.Open, 0);
            // The helper checked the installation before it started this one.
            case StartedBy.Update: return (locked ? StartStep.Done : StartStep.Open, 0);
            // The copy that opened it may still run.
            case StartedBy.Repair: helper = Helper.None; if (!locked) window = false; break;
        }
        if (window) return (StartStep.Done, 0);
        if (locked) return (StartStep.InUse, 1.5);
        // A helper that has something under way but does not work on it.
        var given = helper != Helper.None && (rolling || pending) ? 3 : 0;
        if (pending || damaged) return (StartStep.Repair, given);
        // Helpers before 0.2.3 show no window; only what they do says so.
        return (helper == Helper.Legacy && !rolling ? StartStep.OpenAfterUpdate : StartStep.Open, given);
    }

    private static void Changes()
    {
        void Is(string what, (StartStep, double, bool) found, StartStep step, double seconds) =>
            Check((found.Item1, found.Item2) == (step, seconds), $"{what}: {found.Item1} after {found.Item2} s, not {step} after {seconds} s");
        // The first of two double clicks holds the lock, then its window opens.
        Is("a window that opens after the lock", Next(StartedBy.User, Helper.Current, time => time >= 0.8, _ => true, false, true, false), StartStep.Done, 0.8);
        // Between its steps a helper lets go of the lock for a moment.
        Is("a helper between two steps", Next(StartedBy.User, Helper.Current, _ => false, time => time >= 2.5, true, true, false), StartStep.InUse, 2.5);
        Is("a helper that ends its rollback now", Next(StartedBy.User, Helper.Current, _ => false, time => time < 1, true, false, false), StartStep.Open, 3.9);
        Is("a helper that gives up now", Next(StartedBy.User, Helper.Current, _ => false, time => time < 1, true, true, false), StartStep.Repair, 3.9);
        // An installer that ends now leaves nothing to wait for.
        Is("an installer that ends now", Next(StartedBy.User, Helper.None, _ => false, time => time < 1, false, false, false), StartStep.Open, 1);
        Is("an installer that is ended now", Next(StartedBy.User, Helper.None, _ => false, time => time < 1, false, true, false), StartStep.Repair, 1);
    }
}
