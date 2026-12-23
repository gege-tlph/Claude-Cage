using System.Diagnostics;
using System.Runtime.InteropServices;

namespace Cage.Windows;

// The update helper's time limits: how long the installer and the start of
// the new version may take. They count only while the computer is awake, and
// setting the clock does not move them.
internal static class UpdateTiming
{
    public static readonly TimeSpan InstallLimit = TimeSpan.FromMinutes(10);
    // Added once when the limit ends while files are being exchanged.
    public static readonly TimeSpan ExchangeGrace = TimeSpan.FromMinutes(5);
    public static readonly TimeSpan ConfirmationLimit = TimeSpan.FromSeconds(120);

    [DllImport("kernel32.dll")] private static extern bool QueryUnbiasedInterruptTime(out ulong time);
    private static readonly Stopwatch Elapsed = Stopwatch.StartNew();

    // Time awake since some moment, unlike Stopwatch, whose counter goes on
    // while Windows sleeps.
    public static TimeSpan Awake() =>
        OperatingSystem.IsWindows() && QueryUnbiasedInterruptTime(out var time) ? TimeSpan.FromTicks((long)time) : Elapsed.Elapsed;

    // The installer's phases (Cage.nsi) from the record of its file
    // transaction on. Ending it there leaves the installation to be repaired.
    internal static bool ExchangingFiles(string? phase) => phase is
        "preparing_file_transaction" or "rechecking_running_application" or "moving_previous_application" or "moving_personal_files" or
        "publishing_application" or "cleaning_previous_application" or "completing_file_transaction" or "completing_cancelled_upgrade" or
        "registering_installation" or "trusting_publisher" or "adding_user_path" or "completed";

    // False when the installer did not end within its time.
    internal static async Task<bool> WaitForInstaller(Func<bool> ended, Func<string?> phase, Action<string?> follow, Func<TimeSpan> clock, Func<Task> pause)
    {
        var limit = clock() + InstallLimit;
        var extended = false;
        while (!ended())
        {
            var current = phase();
            if (clock() >= limit)
            {
                if (extended || !ExchangingFiles(current)) return false;
                limit = clock() + ExchangeGrace; extended = true;
            }
            follow(current);
            await pause();
        }
        return true;
    }

    // Whether the new version confirmed its start before it ended or its time
    // was up. It can have done so since the last look: a computer that wakes
    // up runs both programs again at the same moment.
    internal static async Task<bool> WaitForConfirmation(Func<Task<bool>> confirmed, Func<bool> ended, Func<TimeSpan> clock, Func<Task> pause)
    {
        var limit = clock() + ConfirmationLimit;
        while (clock() < limit && !ended())
        {
            if (await confirmed()) return true;
            await pause();
        }
        return await confirmed();
    }
}

// Keeps Windows from going to sleep by itself while an update exchanges the
// program; closing the lid still does it. Bound to a handle, not to a thread
// as SetThreadExecutionState is: the helper goes on on different threads.
internal sealed class StayAwake : IDisposable
{
    [StructLayout(LayoutKind.Sequential)]
    private struct ReasonContext { public uint Version, Flags; public IntPtr Reason; public uint ResourceId, StringCount; public IntPtr Strings; }
    [DllImport("kernel32.dll", SetLastError = true)] private static extern IntPtr PowerCreateRequest(ref ReasonContext context);
    [DllImport("kernel32.dll")] private static extern bool PowerSetRequest(IntPtr request, int type);
    [DllImport("kernel32.dll")] private static extern bool PowerClearRequest(IntPtr request, int type);
    [DllImport("kernel32.dll")] private static extern bool CloseHandle(IntPtr handle);
    private static readonly int[] Requests = [1, 3]; // SystemRequired, ExecutionRequired
    private IntPtr request;

    public StayAwake()
    {
        if (!OperatingSystem.IsWindows()) return;
        var reason = Marshal.StringToHGlobalUni("Cage lite 更新");
        try
        {
            var context = new ReasonContext { Flags = 1, Reason = reason }; // POWER_REQUEST_CONTEXT_SIMPLE_STRING
            request = PowerCreateRequest(ref context);
        }
        finally { Marshal.FreeHGlobal(reason); }
        if (request == new IntPtr(-1)) request = IntPtr.Zero;
        if (request != IntPtr.Zero) foreach (var type in Requests) PowerSetRequest(request, type);
    }

    internal bool Held => request != IntPtr.Zero;

    public void Dispose()
    {
        if (request == IntPtr.Zero) return;
        foreach (var type in Requests) PowerClearRequest(request, type);
        CloseHandle(request); request = IntPtr.Zero;
    }
}
