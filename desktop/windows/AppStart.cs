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
    // Another program works on the installation, and its window came forward
    // when it has one.
    Done,
    // The same for a smoke test, whose caller needs to know.
    Refused,
}

// What a start sees of other programs and of its installation folder; tests
// put their own here.
internal sealed record StartProbes(Func<bool> BringForward, Func<bool> Locked, Func<string?> Helper, Func<string, bool> Legacy,
    Func<bool> RollingBack, Func<bool> Pending, Func<bool> Damaged, Func<bool> Abandoned)
{
    public static StartProbes Real(string target, string instanceKey) => new(
        () => UpdateProgress.BringForward(instanceKey, target),
        () => UpdateInstaller.InstallationInProgress(),
        UpdateWait.RunningHelper, UpdateWait.Legacy,
        () => UpdateWait.RollingBack(target),
        () => UpdateRecovery.Pending(target),
        () => UpdateRecovery.Missing(target) != null,
        () => InstallationRecovery.Abandoned(target, TimeSpan.FromSeconds(3)));
}

// The first decision of a start, before anything of its folder is used: the
// backend that supplies translations and a dialog would both keep files busy
// that an installer or a rollback is about to move.
internal static class AppStart
{
    public static StartStep Next(StartedBy by, StartProbes see)
    {
        // The update helper's own start carries its token. Any other start
        // during its rollback must not run from the folder that it moves. The
        // copy that made a repair may still be ending.
        var helper = by == StartedBy.User ? see.Helper() : null;
        // Also one without a helper: a repair that could not make its copy
        // asks in a window of the App itself.
        if (by == StartedBy.User && see.BringForward()) return StartStep.Done;
        if (helper != null && see.RollingBack() && !see.Abandoned()) return StartStep.Done;
        // An installer (NSIS, or the update helper restoring) holds it.
        if (see.Locked())
        {
            if (by == StartedBy.SmokeTest) return StartStep.Refused;
            see.BringForward();
            return StartStep.Done;
        }
        if (by is StartedBy.User or StartedBy.Repair && (see.Pending() || see.Damaged())) return StartStep.Repair;
        return helper != null && see.Legacy(helper) ? StartStep.OpenAfterUpdate : StartStep.Open;
    }
}
