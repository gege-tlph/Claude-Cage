using System.Runtime.InteropServices;

namespace Cage.Windows;

// A window's button on the taskbar: its progress, a small icon over it, and
// its light.
internal sealed class TaskbarButton(Form window) : IDisposable
{
    internal enum Progress { None = 0, Indeterminate = 1, Normal = 2, Error = 4, Paused = 8 }

    // The message a window gets once it has a button. It has a new one each
    // time it shows after being hidden, and when Explorer starts again; what
    // was set on the one before is gone with it.
    internal static readonly int Created = (int)RegisterWindowMessage("TaskbarButtonCreated");

    // How long LightOnce lights the button.
    internal const int LightFor = 900;

    private ITaskbarList3? list;
    private System.Windows.Forms.Timer? light;
    internal bool Lit => light != null;

    internal void SetProgress(Progress state, double fraction) => Send(taskbar =>
    {
        taskbar.SetProgressState(window.Handle, (int)state);
        if (state is not (Progress.None or Progress.Indeterminate))
            taskbar.SetProgressValue(window.Handle, (ulong)Math.Round(Math.Clamp(fraction, 0, 1) * 1000), 1000);
    });

    // The icon over the button, null for none, and what it says to a screen
    // reader. The taskbar draws from its own copy.
    internal void SetOverlay(Icon? icon, string text) =>
        Send(taskbar => taskbar.SetOverlayIcon(window.Handle, icon?.Handle ?? IntPtr.Zero, icon == null ? null : text));

    private void Send(Action<ITaskbarList3> action)
    {
        if (!window.IsHandleCreated) return;
        try
        {
            if (list == null)
            {
                list = (ITaskbarList3)new TaskbarList();
                list.HrInit();
            }
            action(list);
        }
        catch (Exception error) when (error is COMException or InvalidCastException or NotSupportedException) { list = null; }
    }

    // The button flashes until the window is activated.
    internal void Flash()
    {
        if (!window.IsHandleCreated) return;
        var info = new FlashInfo { Size = (uint)Marshal.SizeOf<FlashInfo>(), Window = window.Handle, Flags = 3 | 12 }; // FLASHW_ALL | FLASHW_TIMERNOFG
        FlashWindowEx(ref info);
    }

    // The button lights up once and goes back to how it was. Not a flash:
    // Windows 11 answers even a single one with pulses of its own and leaves
    // the button red until the window is activated, also when the flash is
    // stopped. A full progress in the paused colour goes when it is told to.
    internal void LightOnce()
    {
        SetProgress(Progress.Paused, 1);
        light?.Dispose();
        light = new System.Windows.Forms.Timer { Interval = LightFor };
        light.Tick += (_, _) => { light?.Dispose(); light = null; SetProgress(Progress.None, 0); };
        light.Start();
    }

    // Whether the user is in this window: it is the active one, or a dialog of
    // its own is, such as a file dialog or a message.
    internal static bool InFront(Form window)
    {
        if (!window.IsHandleCreated || !window.Visible || window.WindowState == FormWindowState.Minimized) return false;
        var active = GetForegroundWindow();
        return active == window.Handle || active != IntPtr.Zero && GetAncestor(active, 3) == window.Handle; // GA_ROOTOWNER
    }

    public void Dispose() { light?.Dispose(); light = null; }

    [StructLayout(LayoutKind.Sequential)]
    private struct FlashInfo { public uint Size; public IntPtr Window; public uint Flags, Count, Timeout; }
    [DllImport("user32.dll")] private static extern bool FlashWindowEx(ref FlashInfo info);
    [DllImport("user32.dll", CharSet = CharSet.Unicode)] private static extern uint RegisterWindowMessage(string name);
    [DllImport("user32.dll")] private static extern IntPtr GetForegroundWindow();
    [DllImport("user32.dll")] private static extern IntPtr GetAncestor(IntPtr window, uint kind);

    // Every method up to the last one used: COM calls them by their place.
    [ComImport, Guid("ea1afb91-9e28-4b86-90e9-9e9f8a5eefaf"), InterfaceType(ComInterfaceType.InterfaceIsIUnknown)]
    private interface ITaskbarList3
    {
        void HrInit();
        void AddTab(IntPtr window);
        void DeleteTab(IntPtr window);
        void ActivateTab(IntPtr window);
        void SetActiveAlt(IntPtr window);
        void MarkFullscreenWindow(IntPtr window, [MarshalAs(UnmanagedType.Bool)] bool fullscreen);
        void SetProgressValue(IntPtr window, ulong completed, ulong total);
        void SetProgressState(IntPtr window, int state);
        void RegisterTab(IntPtr tab, IntPtr window);
        void UnregisterTab(IntPtr tab);
        void SetTabOrder(IntPtr tab, IntPtr before);
        void SetTabActive(IntPtr tab, IntPtr window, uint reserved);
        void ThumbBarAddButtons(IntPtr window, uint count, IntPtr buttons);
        void ThumbBarUpdateButtons(IntPtr window, uint count, IntPtr buttons);
        void ThumbBarSetImageList(IntPtr window, IntPtr images);
        void SetOverlayIcon(IntPtr window, IntPtr icon, [MarshalAs(UnmanagedType.LPWStr)] string? description);
    }

    [ComImport, Guid("56FDF344-FD6D-11d0-958A-006097C9A090"), ClassInterface(ClassInterfaceType.None)]
    private class TaskbarList { }
}
