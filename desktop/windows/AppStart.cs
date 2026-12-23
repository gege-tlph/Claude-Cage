namespace Cage.Windows;

// Who made this start of the App: the user, the update helper with the token
// that confirms the new version, a repair of the installation that just
// ended, or a smoke test, which nobody watches.
internal enum StartedBy { User, Update, Repair, SmokeTest }

internal enum StartStep
{
    Open,
    // As Open, once a helper that shows no window of its own is done.
    OpenAfterUpdate,
    // The installation was left halfway, or a program of it is gone: it is
    // repaired first, or the user learns what to do (InstallationRecovery).
    Repair,
    // Another program works on the installation, and its window came forward.
    // For the update helper's own start also without one: the helper reports.
    Done,
    // As Done, without a window to bring forward: the user is told.
    InUse,
    // The same for a smoke test, whose caller needs to know.
    Refused,
}

// What a start sees of other programs and of its installation folder; tests
// put their own here.
internal sealed record StartProbes(Func<bool> BringForward, Func<bool> Locked, Func<string?> Helper, Func<string, bool> Legacy,
    Func<bool> RollingBack, Func<bool> Pending, Func<bool> Damaged, Func<TimeSpan> Clock, Action Pause)
{
    public static StartProbes Real(string target, string instanceKey) => new(
        () => UpdateProgress.BringForward(instanceKey, target),
        () => UpdateInstaller.InstallationInProgress(),
        UpdateWait.RunningHelper, UpdateWait.Legacy,
        () => UpdateWait.RollingBack(target),
        () => UpdateRecovery.Pending(target),
        () => UpdateRecovery.Missing(target) != null,
        UpdateTiming.Awake, () => Thread.Sleep(100));
}

// The first decision of a start, before anything of its folder is used: the
// backend that supplies translations and a dialog would both keep files busy
// that an installer or a rollback is about to move.
internal static class AppStart
{
    // A program that exchanges the files holds the installation lock, apart
    // from moments in between. One that has not held it for this long has
    // given up, even while the window with its result is still open.
    internal static readonly TimeSpan Quiet = TimeSpan.FromSeconds(3);
    // The window of a repair opens just after it takes the lock.
    internal static readonly TimeSpan WindowOpens = TimeSpan.FromSeconds(1.5);

    public static StartStep Next(StartedBy by, StartProbes see)
    {
        if (by == StartedBy.SmokeTest) return see.Locked() ? StartStep.Refused : StartStep.Open;
        // The update helper's own start carries its token; its installation
        // was checked just before.
        if (by == StartedBy.Update)
        {
            if (!see.Locked()) return StartStep.Open;
            see.BringForward();
            return StartStep.Done;
        }
        // The copy that made a repair may still be ending: the App it opens
        // looks neither for it nor for its window.
        var helper = by == StartedBy.User ? see.Helper() : null;
        // Also one without a helper: a repair that could not make its copy
        // asks in a window of the App itself.
        if (by == StartedBy.User && see.BringForward()) return StartStep.Done;
        var began = see.Clock();
        var lastLocked = began;
        while (true)
        {
            var now = see.Clock();
            var locked = see.Locked();
            if (locked) lastLocked = now;
            // Nobody works on the installation.
            else if (helper == null || !(see.RollingBack() || see.Pending()) || now - lastLocked >= Quiet) break;
            if (see.BringForward()) return StartStep.Done;
            if (locked && now - began >= WindowOpens) return StartStep.InUse;
            see.Pause();
        }
        if (see.Pending() || see.Damaged()) return StartStep.Repair;
        // UpdateWait.Wait ends at a rollback; this one has been given up.
        return helper != null && see.Legacy(helper) && !see.RollingBack() ? StartStep.OpenAfterUpdate : StartStep.Open;
    }
}
