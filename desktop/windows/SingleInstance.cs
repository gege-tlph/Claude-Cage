using System.IO.Pipes;
using System.Runtime.InteropServices;
using System.Security.Cryptography;
using System.Text;
using Microsoft.Win32.SafeHandles;

namespace Cage.Windows;

// One desktop window per user and profile. Its mutex and wake pipe are shared
// by the whole logon session, but a session can hold several Win32 desktops
// (an automation sandbox creates its own), and a window on another desktop
// cannot be shown on this one. A start therefore asks an App on the same
// desktop to show its window, and one on another desktop to close its window
// so the start can open one here (#1512, upstream 00381a6d).
internal static class SingleInstance
{
    [DllImport("user32.dll")] private static extern IntPtr GetProcessWindowStation();
    [DllImport("user32.dll")] private static extern IntPtr GetThreadDesktop(int thread);
    [DllImport("kernel32.dll")] private static extern int GetCurrentThreadId();
    [DllImport("user32.dll", CharSet = CharSet.Unicode, SetLastError = true)]
    private static extern bool GetUserObjectInformationW(IntPtr handle, int index, [Out] char[] name, int bytes, out int needed);
    [DllImport("user32.dll")] private static extern bool AllowSetForegroundWindow(int process);
    [DllImport("kernel32.dll", SetLastError = true)]
    private static extern bool GetNamedPipeServerProcessId(SafePipeHandle pipe, out int process);

    private static string ObjectName(IntPtr handle)
    {
        const int UOI_NAME = 2;
        var name = new char[256];
        if (handle == IntPtr.Zero || !GetUserObjectInformationW(handle, UOI_NAME, name, name.Length * sizeof(char), out _)) return "";
        var end = Array.IndexOf(name, '\0');
        return new string(name, 0, end < 0 ? name.Length : end);
    }

    // The window station and desktop the calling thread draws on, such as
    // WinSta0\Default. Empty when Windows does not say: every App then counts
    // as being on the same desktop, as before.
    internal static string CurrentDesktop()
    {
        var station = ObjectName(GetProcessWindowStation());
        var desktop = ObjectName(GetThreadDesktop(GetCurrentThreadId()));
        return station.Length == 0 || desktop.Length == 0 ? "" : station + "\\" + desktop;
    }

    // Named object the running App keeps open to say which desktop its window
    // is on. Object names are case-insensitive, and so is this one.
    internal static string DesktopMarker(string key, string desktop) =>
        @"Local\Cage-" + key + "-" + Convert.ToHexString(SHA256.HashData(Encoding.UTF8.GetBytes(desktop.ToUpperInvariant())))[..16];

    // Whether a start that found another App holding the mutex asks it to
    // close its window. The update helper's start (a confirmation) never does:
    // it only lets the running App confirm the update.
    internal static bool HandOverWanted(bool appOnThisDesktop, Guid? confirmation) => confirmation == null && !appOnThisDesktop;

    internal static bool AppOnThisDesktop(string marker)
    {
        var found = Mutex.TryOpenExisting(marker, out var handle);
        handle?.Dispose();
        return found;
    }

    // Sends the running App what this start wants. Only the process the user
    // just started may bring another to the front, so a wake passes that on.
    internal static void Signal(string key, Guid? confirmation, bool handOver)
    {
        using var client = new NamedPipeClientStream(".", "Cage-" + key, PipeDirection.Out, PipeOptions.CurrentUserOnly);
        client.Connect(3000);
        if (!handOver && GetNamedPipeServerProcessId(client.SafePipeHandle, out var server))
            AllowSetForegroundWindow(server);
        InstanceMessage.Write(client, confirmation, handOver);
    }
}
