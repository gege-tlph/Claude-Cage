#if WINDOWS
using Cage.Windows;

// The screen's refresh rate as the page gets it.
internal static class HostRefreshTests
{
    internal static void Run()
    {
        static void Check(bool condition, string message) { if (!condition) throw new Exception("Host refresh: " + message); }

        // 0 and 1 stand for the hardware's default: no rate.
        Check(HostRefresh.Usable(0) == null && HostRefresh.Usable(1) == null && HostRefresh.Usable(-5) == null, "default rates");
        Check(HostRefresh.Usable(60) == 60 && HostRefresh.Usable(240) == 240 && HostRefresh.Usable(59) == 59, "rates");
        Check(HostRefresh.Usable(100000) == null, "impossible rate");
        Check(HostRefresh.Script(240) == "window.cageHostRefresh = 240; window.dispatchEvent(new Event('cage-host-refresh'));", HostRefresh.Script(240));
        Check(HostRefresh.Script(null) == "window.cageHostRefresh = null; window.dispatchEvent(new Event('cage-host-refresh'));", HostRefresh.Script(null));
        // This computer's screens give a rate or none, never 0 or 1.
        foreach (var screen in Screen.AllScreens)
        {
            var hz = HostRefresh.Read(screen);
            Check(hz is null or > 1, screen.DeviceName + " " + hz);
        }
        Console.WriteLine($"Windows host refresh: {string.Join(", ", Screen.AllScreens.Select(s => s.DeviceName + "=" + HostRefresh.Read(s)))}.");
    }
}
#endif
