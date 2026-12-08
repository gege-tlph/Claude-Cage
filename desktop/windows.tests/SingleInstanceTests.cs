using System.IO.Pipes;
using Cage.Windows;

// #1512 (upstream 00381a6d): an App whose window is on another Win32 desktop
// cannot show it on this one. A start on this desktop must ask it to hand
// over, still only wake an App on the same desktop, and never turn the update
// helper's confirmation into a hand-over.
internal static class SingleInstanceTests
{
    public static async Task Run()
    {
        void Check(bool condition, string message) { if (!condition) throw new Exception(message); }

        var desktop = SingleInstance.CurrentDesktop();
        var separator = desktop.IndexOf('\\');
        Check(separator > 0 && separator < desktop.Length - 1, "current desktop was not identified: " + desktop);

        var key = Guid.NewGuid().ToString("N")[..24];
        var here = SingleInstance.DesktopMarker(key, desktop);
        var elsewhere = SingleInstance.DesktopMarker(key, @"WinSta0\exebox-1");
        Check(here == SingleInstance.DesktopMarker(key, desktop.ToLowerInvariant()), "desktop names differing only in case got different markers");
        Check(here != elsewhere, "another desktop shares this desktop's marker");
        Check(here != SingleInstance.DesktopMarker(Guid.NewGuid().ToString("N")[..24], desktop), "another profile shares this profile's marker");

        // What a second start decides from the marker the running App holds.
        Check(!SingleInstance.AppOnThisDesktop(here), "marker exists before any App runs");
        using (new Mutex(false, elsewhere))
        {
            Check(SingleInstance.HandOverWanted(SingleInstance.AppOnThisDesktop(here), null), "an App on another desktop was only asked to show its window");
            Check(!SingleInstance.HandOverWanted(SingleInstance.AppOnThisDesktop(here), Guid.NewGuid()), "the update helper's start asked for a hand-over");
        }
        using (new Mutex(false, here))
        {
            Check(!SingleInstance.HandOverWanted(SingleInstance.AppOnThisDesktop(here), null), "an App on this desktop was asked to close its window");
        }

        // Signal reaches the running App's pipe as InstanceMessage reads it.
        foreach (var handOver in new[] { false, true })
        {
            await using var server = new NamedPipeServerStream("Cage-" + key, PipeDirection.In, 1,
                PipeTransmissionMode.Byte, PipeOptions.Asynchronous | PipeOptions.CurrentUserOnly);
            using var deadline = new CancellationTokenSource(TimeSpan.FromSeconds(10));
            var accepted = server.WaitForConnectionAsync(deadline.Token);
            var sending = Task.Run(() => SingleInstance.Signal(key, null, handOver));
            await accepted;
            var message = await InstanceMessage.Read(server, deadline.Token);
            await sending.WaitAsync(TimeSpan.FromSeconds(10));
            Check(message is { } read && read.HandOver == handOver && read.Restore == !handOver, $"signal handOver={handOver} was read as {message}");
        }
    }
}
