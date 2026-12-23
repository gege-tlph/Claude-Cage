using Cage.Windows;

// The first decision of a start (Program.Main), for every combination of what
// it can find: who started it, a window of an update or a repair, a held
// installation lock, a running helper, a rollback, a record of an interrupted
// installation and a program that is gone.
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

    public static void Run()
    {
        foreach (var by in Enum.GetValues<StartedBy>())
        foreach (var helper in Enum.GetValues<Helper>())
        foreach (var window in Either)
        foreach (var locked in Either)
        foreach (var rolling in Either)
        foreach (var pending in Either)
        foreach (var damaged in Either)
        foreach (var abandoned in Either)
        {
            var forwarded = false;
            var step = AppStart.Next(by, new StartProbes(() => window && (forwarded = true), () => locked,
                () => helper == Helper.None ? null : helper.ToString(), name => name == nameof(Helper.Legacy), () => rolling, () => pending, () => damaged, () => abandoned));
            var expected = Expected(by, helper, window, locked, rolling, pending || damaged, abandoned);
            var state = $"{by}, helper {helper}, window {window}, locked {locked}, rolling back {rolling}, pending {pending}, damaged {damaged}, abandoned {abandoned}";
            Check(step == expected, $"{state}: {step}, not {expected}");
            Check(step != StartStep.Done || !window || forwarded, state + ": the window stayed behind");
        }
        Console.WriteLine($"Windows start of the App: {assertions} assertions passed.");
    }

    private static StartStep Expected(StartedBy by, Helper helper, bool window, bool locked, bool rolling, bool repair, bool abandoned) => (by, locked) switch
    {
        // Unattended: it only says that the installation is in use.
        (StartedBy.SmokeTest, true) => StartStep.Refused,
        (StartedBy.SmokeTest, false) => StartStep.Open,
        // The helper checked the installation before it started this one.
        (StartedBy.Update, false) => StartStep.Open,
        (_, true) => StartStep.Done,
        (StartedBy.Repair, false) => repair ? StartStep.Repair : StartStep.Open,
        _ when helper != Helper.None && (window || rolling && !abandoned) => StartStep.Done,
        _ when repair => StartStep.Repair,
        _ => helper == Helper.Legacy ? StartStep.OpenAfterUpdate : StartStep.Open,
    };
}
