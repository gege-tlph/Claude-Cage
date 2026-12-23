using System.Runtime.InteropServices;
using System.Security.Cryptography;
using System.Text;

namespace Cage.Windows;

// How a start of the App reaches the window of an update or a repair: instead
// of opening, it brings that window forward. An update, and a repair while it
// works, are there for every start of the profile. A repair that waits for its
// user is there only for starts from the folder it repairs: an App installed
// into another folder meanwhile opens as usual.
internal sealed class ShowRequests : IDisposable
{
    [DllImport("user32.dll")] private static extern bool AllowSetForegroundWindow(int processId);

    // Without a folder the name is the one that Apps since 0.2.3 look for.
    private static string EventName(string instanceKey, string? target) => @"Local\Cage-update-" + instanceKey + (target == null ? "" :
        "-" + Convert.ToHexString(SHA256.HashData(Encoding.UTF8.GetBytes(Path.TrimEndingDirectorySeparator(Path.GetFullPath(target)).ToUpperInvariant())))[..16]);

    // False when there is no such window.
    public static bool BringForward(string instanceKey, string? target = null) =>
        Request(EventName(instanceKey, null)) || target != null && Request(EventName(instanceKey, target));

    private static bool Request(string name)
    {
        try
        {
            if (!EventWaitHandle.TryOpenExisting(name, out var show)) return false;
            using (show)
            {
                AllowSetForegroundWindow(-1);
                show.Set();
            }
            return true;
        }
        catch (Exception error) when (error is IOException or UnauthorizedAccessException or WaitHandleCannotBeOpenedException) { return false; }
    }

    private sealed class Listener : IDisposable
    {
        private readonly EventWaitHandle show;
        private readonly RegisteredWaitHandle wait;

        public Listener(string name, Action restore)
        {
            show = new EventWaitHandle(false, EventResetMode.AutoReset, name);
            wait = ThreadPool.RegisterWaitForSingleObject(show, (_, _) => restore(), null, Timeout.Infinite, false);
        }

        // The object is gone when this returns, not some time after it.
        public void Dispose()
        {
            using var ended = new ManualResetEvent(false);
            if (wait.Unregister(ended)) ended.WaitOne(TimeSpan.FromSeconds(1));
            show.Dispose();
        }
    }

    private readonly string instanceKey;
    private readonly Action restore;
    private readonly Listener? folder;
    private Listener? all;

    public ShowRequests(string instanceKey, string? target, Action restore)
    {
        this.instanceKey = instanceKey; this.restore = restore;
        folder = target == null ? null : new Listener(EventName(instanceKey, target), restore);
        Working = true;
    }

    // Whether starts from every folder are held.
    public bool Working
    {
        set
        {
            if (value) all ??= new Listener(EventName(instanceKey, null), restore);
            else { all?.Dispose(); all = null; }
        }
    }

    public void Dispose()
    {
        Working = false;
        folder?.Dispose();
    }
}
